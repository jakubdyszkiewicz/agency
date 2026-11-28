package version_test

import (
	"strings"
	"testing"

	"agency/internal/version"
)

func TestGetHasDevDefaults(t *testing.T) {
	info := version.Get()
	if info.Version != "dev" {
		t.Fatalf("version = %q, want dev", info.Version)
	}
	if info.Commit == "" || info.Date == "" {
		t.Fatalf("commit and date must never be empty: %+v", info)
	}
}

func TestStringUsesLinkerValues(t *testing.T) {
	oldV, oldC, oldD := version.Version, version.Commit, version.Date
	t.Cleanup(func() { version.Version, version.Commit, version.Date = oldV, oldC, oldD })
	version.Version, version.Commit, version.Date = "1.2.3", "abc123", "2026-01-02T03:04:05Z"
	got := version.Get().String()
	if got != "agency 1.2.3 (commit abc123, built 2026-01-02T03:04:05Z)" {
		t.Fatalf("got %q", got)
	}
	if !strings.HasPrefix(got, "agency ") {
		t.Fatal("missing prefix")
	}
}
