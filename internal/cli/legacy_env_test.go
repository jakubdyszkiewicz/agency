package cli

import (
	"os"
	"testing"
)

func TestApplyLegacyEnvFillsUnsetAgencyVariables(t *testing.T) {
	t.Setenv("AWF_SERVER", "http://legacy")
	t.Setenv("AWF_TOKEN", "legacy-token")
	t.Setenv("AGENCY_TOKEN", "current-token")
	t.Setenv("AWF_SERVER_DB_PATH", "/data/awf.db")
	t.Cleanup(func() { os.Unsetenv("AGENCY_SERVER"); os.Unsetenv("AGENCY_SERVER_DB_PATH") })
	ApplyLegacyEnv()
	for name, want := range map[string]string{"AGENCY_SERVER": "http://legacy", "AGENCY_TOKEN": "current-token", "AGENCY_SERVER_DB_PATH": "/data/awf.db"} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
