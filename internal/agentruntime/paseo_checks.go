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
)

// RunChecks executes each check in a fresh terminal on the registered daemon.
// Terminal output combines stdout and stderr and is limited by Paseo's scrollback.
func (Paseo) RunChecks(ctx context.Context, hostID, workspaceID, agentID string, checks []workflow.Check) (string, []verification.CheckResult, error) {
	if hostID == "" || workspaceID == "" || agentID == "" {
		return "", nil, errors.New("verification requires a claimed ticket with a registered worker workspace")
	}
	var status struct {
		ID string `json:"serverId"`
	}
	if err := paseoCommand(ctx, &status, "status", "--json"); err != nil {
		return "", nil, err
	}
	if status.ID != hostID {
		return "", nil, errors.New("worker workspace is on another Paseo host")
	}
	var workspaces []struct {
		ID        string `json:"workspaceId"`
		Directory string `json:"cwd"`
	}
	if err := paseoCommand(ctx, &workspaces, "workspace", "ls", "--json"); err != nil {
		return "", nil, err
	}
	var root string
	for _, w := range workspaces {
		if w.ID == workspaceID {
			root = w.Directory
			break
		}
	}
	if !filepath.IsAbs(root) {
		return "", nil, errors.New("registered worker workspace is unavailable")
	}
	var agent struct {
		ID        string `json:"Id"`
		Directory string `json:"Cwd"`
		Archived  bool   `json:"Archived"`
	}
	if err := paseoCommand(ctx, &agent, "inspect", agentID, "--json"); err != nil {
		return "", nil, err
	}
	if agent.ID != agentID || agent.Archived || filepath.Clean(agent.Directory) != filepath.Clean(root) {
		return "", nil, errors.New("the saved agent no longer matches its registered workspace")
	}
	var results []verification.CheckResult
	for _, check := range checks {
		r := runTerminalCheck(ctx, workspaceID, root, check)
		results = append(results, r)
		if r.Status != "passed" {
			return root, results, fmt.Errorf("check %q %s: %s", r.Name, r.Status, r.Error)
		}
	}
	return root, results, nil
}

func runTerminalCheck(ctx context.Context, workspaceID, root string, check workflow.Check) (r verification.CheckResult) {
	start := time.Now()
	r = verification.CheckResult{Name: check.Name, Kind: check.Kind, Status: "error", Command: check.Command.Run, Directory: filepath.Join(root, check.Command.WorkingDirectory)}
	defer func() { r.DurationMS = time.Since(start).Milliseconds() }()
	duration, err := check.Command.Duration()
	if err != nil {
		r.Error = err.Error()
		return
	}
	var terminal struct {
		ID string `json:"id"`
	}
	if err = paseoCommand(ctx, &terminal, "terminal", "create", "--workspace", workspaceID, "--name", "awf-check", "--json"); err != nil {
		r.Error = err.Error()
		return
	}
	if terminal.ID == "" {
		r.Error = "Paseo did not return a terminal ID"
		return
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		_ = paseoCommand(cleanup, nil, "terminal", "kill", terminal.ID, "--json")
	}()
	marker := "AWF_" + rand.Text()
	input, err := terminalCheckInput(marker, check)
	if err != nil {
		r.Error = err.Error()
		return
	}
	if err = paseoCommand(ctx, nil, "terminal", "send-keys", terminal.ID, "--literal", "--", input); err != nil {
		r.Error = err.Error()
		return
	}
	checkCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var capture struct {
			Lines []string `json:"lines"`
		}
		err = paseoCommand(checkCtx, &capture, "terminal", "capture", terminal.ID, "--scrollback", "--json")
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
		select {
		case <-checkCtx.Done():
			if errors.Is(checkCtx.Err(), context.DeadlineExceeded) {
				r.Status = "timed_out"
				r.Error = fmt.Sprintf("command exceeded its timeout (%s)", duration)
			} else {
				r.Status = "canceled"
				r.Error = checkCtx.Err().Error()
			}
			return
		case <-ticker.C:
		}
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
