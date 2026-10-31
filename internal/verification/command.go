package verification

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"awf/internal/workflow"
)

type CheckResult struct {
	Name            string `json:"name" yaml:"name"`
	Kind            string `json:"kind" yaml:"kind"`
	Status          string `json:"status" yaml:"status"`
	Command         string `json:"command" yaml:"command"`
	Directory       string `json:"working_directory" yaml:"working_directory"`
	ExitCode        *int   `json:"exit_code,omitempty" yaml:"exit_code,omitempty"`
	Stdout          string `json:"stdout" yaml:"stdout"`
	Stderr          string `json:"stderr" yaml:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty" yaml:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty" yaml:"stderr_truncated,omitempty"`
	DurationMS      int64  `json:"duration_ms" yaml:"duration_ms"`
	Error           string `json:"error,omitempty" yaml:"error,omitempty"`
	ApprovalID      string `json:"approval_id,omitempty" yaml:"approval_id,omitempty"`
}

type cappedOutput struct {
	data      []byte
	truncated bool
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := (32 << 10) - len(b.data)
	if len(p) > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	b.data = append(b.data, p...)
	return n, nil
}

func workingDirectory(root, relative string) (string, error) {
	if relative == "" {
		relative = "."
	}
	if filepath.IsAbs(relative) {
		return "", errors.New("workingDirectory must be relative to the worker workspace")
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, relative))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("workingDirectory resolves outside the worker workspace")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("workingDirectory is not a directory")
	}
	return resolved, nil
}

// Run executes checks in order and stops at the first failure. Logs are bounded
// separately so a noisy process cannot exhaust server memory or hide stderr.
func Run(ctx context.Context, root string, checks []workflow.Check) []CheckResult {
	var results []CheckResult
	for _, check := range checks {
		r := CheckResult{Name: check.Name, Kind: check.Kind, Status: "error", Command: check.Command.Run}
		start := time.Now()
		dir, err := workingDirectory(root, check.Command.WorkingDirectory)
		r.Directory = dir
		if err == nil {
			duration, durationErr := check.Command.Duration()
			if durationErr != nil {
				err = durationErr
			} else {
				checkCtx, cancel := context.WithTimeout(ctx, duration)
				command := shellCommand(checkCtx, check.Command.Run)
				command.Dir = dir
				var stdout, stderr cappedOutput
				command.Stdout, command.Stderr = &stdout, &stderr
				err = command.Run()
				cleanupCommand(command)
				r.Stdout, r.Stderr = string(stdout.data), string(stderr.data)
				r.StdoutTruncated, r.StderrTruncated = stdout.truncated, stderr.truncated
				if command.ProcessState != nil {
					code := command.ProcessState.ExitCode()
					r.ExitCode = &code
				}
				switch {
				case errors.Is(checkCtx.Err(), context.DeadlineExceeded):
					r.Status = "timed_out"
					err = fmt.Errorf("command exceeded its timeout (%s)", duration)
				case checkCtx.Err() != nil:
					r.Status = "canceled"
					err = checkCtx.Err()
				case err == nil:
					r.Status = "passed"
				case r.ExitCode != nil:
					r.Status = "failed"
				}
				cancel()
			}
		}
		if err != nil {
			r.Error = err.Error()
		}
		r.DurationMS = time.Since(start).Milliseconds()
		results = append(results, r)
		if r.Status != "passed" {
			break
		}
	}
	return results
}
