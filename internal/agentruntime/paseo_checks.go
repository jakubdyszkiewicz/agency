package agentruntime

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"awf/internal/verification"
	"awf/internal/workflow"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
)

// RunChecks executes each check in a fresh terminal on the registered daemon.
// Terminal output combines stdout and stderr and is limited by Paseo's scrollback.
// Each daemon operation is bounded by paseoTimeout and each check by its own
// timeout, so the run as a whole is bounded only by ctx.
func (Paseo) RunChecks(ctx context.Context, hostID, workspaceID, agentID string, checks []workflow.Check) (string, []verification.CheckResult, error) {
	if hostID == "" || workspaceID == "" || agentID == "" {
		return "", nil, errors.New("verification requires a claimed ticket with a registered worker workspace")
	}
	c, err := dialPaseo(ctx)
	if err != nil {
		return "", nil, err
	}
	defer c.Close()
	if c.ServerID() != hostID {
		return "", nil, errors.New("worker workspace is on another Paseo host")
	}
	root, err := checkWorkspace(ctx, c, workspaceID, agentID)
	if err != nil {
		return "", nil, err
	}
	var results []verification.CheckResult
	for _, check := range checks {
		r := runTerminalCheck(ctx, c, workspaceID, root, check)
		results = append(results, r)
		if r.Status != "passed" {
			return root, results, fmt.Errorf("check %q %s: %s", r.Name, r.Status, r.Error)
		}
	}
	return root, results, nil
}

// checkWorkspace returns the directory of the registered worker workspace once
// the saved agent still owns it.
func checkWorkspace(ctx context.Context, c *paseo.Client, workspaceID, agentID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, paseoTimeout)
	defer cancel()
	workspaces, err := listWorkspaces(ctx, c, paseo.WorkspaceFilter{})
	if err != nil {
		return "", err
	}
	w, _ := findWorkspace(workspaces, workspaceID)
	if !filepath.IsAbs(w.Directory) {
		return "", errors.New("registered worker workspace is unavailable")
	}
	agent, err := c.FetchAgent(ctx, agentID)
	if err != nil && !errors.Is(err, paseo.ErrNotFound) {
		return "", err
	}
	if agent == nil || agent.ArchivedAt != nil || filepath.Clean(agent.Cwd) != filepath.Clean(w.Directory) {
		return "", errors.New("the saved agent no longer matches its registered workspace")
	}
	return w.Directory, nil
}

// errCheckTimeout marks a check stopped by its own configured timeout.
var errCheckTimeout = errors.New("check timeout")

// Terminal output is polled quickly at first, since most checks finish within
// moments, then less often.
const (
	firstCapturePoll = 50 * time.Millisecond
	maxCapturePoll   = 500 * time.Millisecond
)

func runTerminalCheck(ctx context.Context, c *paseo.Client, workspaceID, root string, check workflow.Check) (r verification.CheckResult) {
	start := time.Now()
	r = verification.CheckResult{Name: check.Name, Kind: check.Kind, Status: "error", Command: check.Command.Run, Directory: filepath.Join(root, check.Command.WorkingDirectory)}
	defer func() { r.DurationMS = time.Since(start).Milliseconds() }()
	duration, err := check.Command.Duration()
	if err != nil {
		r.Error = err.Error()
		return
	}
	createCtx, created := context.WithTimeout(ctx, paseoTimeout)
	terminal, err := c.CreateTerminal(createCtx, workspaceID, root, "awf-check")
	created()
	if err != nil {
		r.Error = err.Error()
		return
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		_ = c.KillTerminal(cleanup, terminal.ID)
	}()
	marker := "AWF_" + rand.Text()
	input, err := terminalCheckInput(marker, check)
	if err != nil {
		r.Error = err.Error()
		return
	}
	if err = c.SendTerminalInput(terminal.ID, input); err != nil {
		r.Error = err.Error()
		return
	}
	checkCtx, cancel := context.WithTimeoutCause(ctx, duration, errCheckTimeout)
	defer cancel()
	poll := firstCapturePoll
	for {
		captureCtx, captured := context.WithTimeout(checkCtx, paseoTimeout)
		capture, err := c.CaptureTerminal(captureCtx, terminal.ID, 0)
		captured()
		if err == nil {
			begin := -1
			for i, line := range capture.Lines {
				if line == marker+"_BEGIN" {
					begin = i + 1
					continue
				}
				if strings.HasPrefix(line, marker+":") {
					code, e := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, marker+":")))
					if e != nil || code < 0 || code > 255 {
						continue
					}
					r.ExitCode = &code
					if begin >= 0 && begin <= i {
						r.Stdout = strings.Join(capture.Lines[begin:i], "\n")
					} else {
						r.StdoutTruncated = true
					}
					if len(r.Stdout) > 32<<10 {
						r.Stdout = r.Stdout[:32<<10]
						r.StdoutTruncated = true
					}
					if code == 0 {
						r.Status = "passed"
					} else {
						r.Status = "failed"
						r.Error = fmt.Sprintf("command exited with status %d", code)
					}
					return
				}
			}
		} else if checkCtx.Err() == nil {
			r.Error = "capture Paseo terminal: " + err.Error()
			return
		}
		timer := time.NewTimer(poll)
		select {
		case <-checkCtx.Done():
			timer.Stop()
			// Only the check's own deadline is its timeout; the caller's
			// deadline or cancellation may stop it sooner.
			if context.Cause(checkCtx) == errCheckTimeout {
				r.Status = "timed_out"
				r.Error = fmt.Sprintf("command exceeded its timeout (%s)", duration)
			} else {
				r.Status = "canceled"
				r.Error = fmt.Sprintf("verification stopped after %s, before the command finished: %v", time.Since(start).Round(time.Millisecond), context.Cause(checkCtx))
			}
			return
		case <-timer.C:
		}
		poll = min(2*poll, maxCapturePoll)
	}
}

// terminalCheckInput is parsed by the user's interactive shell, which may be
// fish. Keep that outer command portable and run all POSIX syntax inside sh.
func terminalCheckInput(marker string, check workflow.Check) (string, error) {
	script := "root=$(pwd -P) && dir=$(cd -- " + shellQuote(check.Command.WorkingDirectory) + " && pwd -P) && case \"$dir/\" in \"$root/\"*) cd -- \"$dir\" && exec sh -c " + shellQuote(check.Command.Run) + ";; *) echo 'working directory outside workspace' >&2; exit 126;; esac"
	if check.Command.WorkingDirectory == "" {
		script = "exec sh -c " + shellQuote(check.Command.Run)
	}
	wrapper := "printf '\\n%s_BEGIN\\n' " + shellQuote(marker) + "; ( " + script + " ); awf_status=$?; printf '\\n%s:%s\\n' " + shellQuote(marker) + " \"$awf_status\""
	encoded := base64.StdEncoding.EncodeToString([]byte(wrapper))
	// Keep well below the PTY canonical input limit, including the wrapper.
	if len(encoded) > 3000 {
		return "", errors.New("check command is too long for the Paseo terminal")
	}
	return "printf %s '" + encoded + "' | base64 -d | sh\n", nil
}
