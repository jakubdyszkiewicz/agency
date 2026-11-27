package agentruntime

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agency/internal/workflow"
)

func TestTerminalCheckInputShells(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, shell := range []string{"sh", "fish"} {
		shellPath, err := exec.LookPath(shell)
		if err != nil {
			t.Logf("%s unavailable", shell)
			continue
		}
		for _, tc := range []struct{ name, directory, command, expected string }{
			{"success", "nested", "printf 'hello world'", "hello world\nAGENCY_TEST:0"},
			{"failure", ".", "exit 7", "AGENCY_TEST:7"},
			{"escape", "escape", "echo unexpected", "AGENCY_TEST:126"},
		} {
			t.Run(shell+"/"+tc.name, func(t *testing.T) {
				input, err := terminalCheckInput("AGENCY_TEST", workflow.Check{Command: &workflow.Command{Run: tc.command, WorkingDirectory: tc.directory}})
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(shellPath, "-c", input)
				cmd.Dir = root
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("outer shell: %v: %s", err, output)
				}
				if !strings.Contains(string(output), "AGENCY_TEST_BEGIN\n") || !strings.Contains(string(output), tc.expected) {
					t.Fatalf("unexpected output: %q", output)
				}
			})
		}
	}
}
