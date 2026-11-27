package main

import (
	"bytes"
	"os"
	"testing"

	"agency/internal/testenv"
)

// Tests must not inherit an Agency agent session's server, token or Paseo daemon.
func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }

func TestReferenceIsCurrent(t *testing.T) {
	// Simulate an agent shell, ensuring personal defaults never leak into docs.
	for _, name := range []string{"AGENCY_SERVER", "AGENCY_SERVER_ADDR", "AGENCY_SERVER_DB_PATH", "PASEO_AGENT_ID", "AGENCY_PASEO_HOST_ID", "AGENCY_PASEO_WORKSPACE_ID"} {
		t.Setenv(name, "personal-default-must-not-appear")
	}
	got, err := reference()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../docs/content/reference/cli.md")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("CLI reference is stale; run mise run docs:generate and commit docs/content/reference/cli.md")
	}
	if bytes.Contains(got, []byte("personal-default-must-not-appear")) {
		t.Fatal("environment leaked into reference")
	}
}
