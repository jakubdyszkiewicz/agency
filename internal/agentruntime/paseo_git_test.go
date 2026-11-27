package agentruntime

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestSnapshotScriptAgainstRepository(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	first := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-q", "-b", "feature")
	long := strings.Repeat("deep/", 30) + "file.txt"
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(long)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, long), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "two")
	head := gitIn(t, dir, "rev-parse", "HEAD")
	req := GitSnapshotRequest{Base: "main", Previous: first}
	run := func() GitSnapshot {
		cmd := exec.Command("sh", "-c", snapshotScript(req))
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("script: %v: %s", err, out)
		}
		s, err := parseSnapshot(string(out), req)
		if err != nil {
			t.Fatalf("parse: %v: %s", err, out)
		}
		return s
	}
	s := run()
	if !s.Clean || s.Head != head || s.MergeBase != first || !s.Ancestor || len(s.ChangedFiles) != 2 || s.ChangedFiles[0] != "b.txt" && s.ChangedFiles[1] != "b.txt" {
		t.Fatalf("unexpected snapshot: %+v", s)
	}
	found := false
	for _, f := range s.ChangedFiles {
		found = found || f == long
	}
	if !found {
		t.Fatalf("long path lost: %+v", s.ChangedFiles)
	}
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s = run(); s.Clean || !strings.Contains(s.Status, "c.txt") {
		t.Fatalf("dirty tree not detected: %+v", s)
	}
	req.Previous = head
	gitIn(t, dir, "checkout", "-q", "main")
	if s = run(); s.Ancestor {
		t.Fatalf("a descendant is not an ancestor of main: %+v", s)
	}
}

func TestParseSnapshotRejectsGarbage(t *testing.T) {
	if _, err := parseSnapshot("h:bm90IGEgY29tbWl0\ns:\n", GitSnapshotRequest{}); err == nil {
		t.Fatal("expected an invalid HEAD to fail")
	}
}

func TestSnapshotScriptReportsBranchAndAncestry(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	first := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-q", "-b", "agency/p-1-abc")
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "two")
	head := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), []byte("c\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "elsewhere")
	other := gitIn(t, dir, "rev-parse", "HEAD")
	gitIn(t, dir, "checkout", "-q", "agency/p-1-abc")
	req := GitSnapshotRequest{Branch: true, Ancestors: []string{first, other, head, "0000000000000000000000000000000000000000"}}
	snapshot := func() GitSnapshot {
		cmd := exec.Command("sh", "-c", snapshotScript(req))
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("script: %v: %s", err, out)
		}
		s, err := parseSnapshot(string(out), req)
		if err != nil {
			t.Fatalf("parse: %v: %s", err, out)
		}
		return s
	}
	s := snapshot()
	if s.Branch != "agency/p-1-abc" || s.Head != head || !s.AncestorOf[first] || s.AncestorOf[other] || !s.AncestorOf[head] || s.AncestorOf[req.Ancestors[3]] {
		t.Fatalf("snapshot: %+v", s)
	}
	gitIn(t, dir, "checkout", "-q", "--detach")
	if s := snapshot(); s.Branch != "" {
		t.Fatalf("a detached HEAD has no branch: %+v", s)
	}
	if err := os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := snapshot(); s.Clean {
		t.Fatal("untracked files make the worktree dirty")
	}
}
