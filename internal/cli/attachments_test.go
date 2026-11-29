package cli

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agency/internal/tickets"
)

func TestAttachmentCLI(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = store.Create(context.Background(), tickets.CreateInput{Title: "test"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(authenticatedTestHandler(t, store, ""))
	defer srv.Close()
	dir := t.TempDir()
	file := filepath.Join(dir, "report.md")
	if err = os.WriteFile(file, []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		args = append(args, "--server", srv.URL)
		if err := Run(context.Background(), append([]string{"ticket", "attachment"}, args...), &out, &stderr); err != nil {
			t.Fatalf("%v: %v %s", args, err, stderr.String())
		}
		return out.String()
	}
	if got := run("upload", "1", file, "-o", "json"); !strings.Contains(got, `"filename": "report.md"`) {
		t.Fatal(got)
	}
	if got := run("list", "1", "-o", "json"); !strings.Contains(got, `"filename": "report.md"`) {
		t.Fatal(got)
	}
	target := filepath.Join(dir, "download")
	run("download", "1", "1", "--file", target)
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "report" {
		t.Fatal(string(data), err)
	}
	run("delete", "1", "1")
	if got := run("list", "1"); strings.Contains(got, "report.md") {
		t.Fatal(got)
	}
}

func TestAttachmentContentTypesDoNotDependOnTheMachine(t *testing.T) {
	for name, want := range map[string]string{"qa.webm": "video/webm", "QA.MP4": "video/mp4", "notes.md": "text/markdown", "shot.png": "image/png", "blob": "application/octet-stream"} {
		if got := attachmentContentType(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
