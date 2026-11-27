// Package agenttest has fakes for tests that dispatch through a fake Paseo daemon.
package agenttest

import (
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

// terminalLines is how many lines a Paseo terminal keeps: its 24 rows
// and 10000 lines of scrollback (Paseo 0.15). Older lines are dropped.
const terminalLines = 24 + 10000

// Terminals runs terminal input with sh in the workspace directory and
// serves the echoed input and the output, as they are written, as the
// terminal's text, keeping as many lines as Paseo. Killing a terminal kills
// its processes.
type Terminals struct {
	mu  sync.Mutex
	Dir string
	// ProjectPath, when set, makes the daemon list a local workspace on it, as
	// it does for a registered project, so dispatch can open a terminal there.
	ProjectPath string
	text        map[string]string
	processes   map[string]*exec.Cmd
	Killed      []string
	Created     int
}

// terminalWriter appends a process's output to its terminal's text.
type terminalWriter struct {
	f  *Terminals
	id string
}

func (w terminalWriter) Write(p []byte) (int, error) {
	w.f.mu.Lock()
	defer w.f.mu.Unlock()
	w.f.text[w.id] += string(p)
	return len(p), nil
}

func (f *Terminals) Install(s *paseotest.Server) {
	f.text, f.processes = map[string]string{}, map[string]*exec.Cmd{}
	if f.ProjectPath != "" {
		s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{
			map[string]any{"id": "checkout", "workspaceDirectory": f.ProjectPath, "workspaceKind": "local_checkout", "name": "checkout"},
		}, "pageInfo": map[string]any{"hasMore": false}}))
	}
	s.Handle("create_terminal_request", func(r paseotest.Request) paseotest.Response {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.Created++
		id := "term-" + strconv.Itoa(f.Created)
		f.text[id] = ""
		return paseotest.Response{Type: "create_terminal_response", Payload: map[string]any{"terminal": map[string]any{"id": id, "name": r.Field("name"), "cwd": r.Field("cwd")}, "error": nil}}
	})
	s.Handle("terminal_input", func(r paseotest.Request) paseotest.Response {
		id := r.Field("terminalId").(string)
		data := r.Field("message").(map[string]any)["data"].(string)
		cmd := exec.Command("sh", "-c", data)
		cmd.Dir = f.Dir
		cmd.Stdout = terminalWriter{f, id}
		cmd.Stderr = cmd.Stdout
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		f.mu.Lock()
		// A terminal echoes its input before the command's output.
		f.text[id] += data
		f.processes[id] = cmd
		err := cmd.Start()
		f.mu.Unlock()
		if err == nil {
			go func() { _ = cmd.Wait() }()
		}
		return paseotest.Response{}
	})
	s.Handle("capture_terminal_request", func(r paseotest.Request) paseotest.Response {
		f.mu.Lock()
		defer f.mu.Unlock()
		lines := strings.Split(f.text[r.Field("terminalId").(string)], "\n")
		lines = lines[max(0, len(lines)-terminalLines):]
		return paseotest.Response{Type: "capture_terminal_response", Payload: map[string]any{"terminalId": r.Field("terminalId"), "lines": lines, "totalLines": len(lines)}}
	})
	s.Handle("kill_terminal_request", func(r paseotest.Request) paseotest.Response {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.Field("terminalId").(string)
		f.Killed = append(f.Killed, id)
		if cmd := f.processes[id]; cmd != nil && cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return paseotest.Response{Type: "kill_terminal_response", Payload: map[string]any{"terminalId": r.Field("terminalId"), "success": true}}
	})
}

// Repo creates a Git repository with one commit on main, standing in for a
// project's checkout when dispatch resolves its base.
func Repo(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}
