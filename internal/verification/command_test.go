package verification_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/verification"
	"agency/internal/workflow"
)

func TestWorkingDirectoryCannotEscapeThroughSymlink(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	results := verification.Run(context.Background(), root, []workflow.Check{{Name: "escape", Kind: "command", Command: &workflow.Command{Run: "touch should-not-run", WorkingDirectory: "outside"}}})
	if results[0].Status != "error" || !strings.Contains(results[0].Error, "outside the worker workspace") {
		t.Fatalf("escaped workspace: %+v", results)
	}
	if _, err := os.Stat(filepath.Join(outside, "should-not-run")); !os.IsNotExist(err) {
		t.Fatal("command ran outside workspace")
	}
}

func TestCommandOutputIsBoundedAndCancellationStopsChildren(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	results := verification.Run(context.Background(), root, []workflow.Check{{Name: "logs", Kind: "command", Command: &workflow.Command{Run: "head -c 65536 /dev/zero; head -c 65536 /dev/zero >&2"}}})
	r := results[0]
	if r.Status != "passed" || len(r.Stdout) != 32<<10 || len(r.Stderr) != 32<<10 || !r.StdoutTruncated || !r.StderrTruncated {
		t.Fatalf("unbounded output: status=%s stdout=%d stderr=%d", r.Status, len(r.Stdout), len(r.Stderr))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	results = verification.Run(ctx, root, []workflow.Check{{Name: "children", Kind: "command", Command: &workflow.Command{Run: "sleep 10 & wait"}}})
	if results[0].Status != "timed_out" || time.Since(start) > 2*time.Second {
		t.Fatalf("child survived timeout: %+v", results)
	}
}
