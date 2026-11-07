package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIndependentEnvironmentExcludesAWFCredentials(t *testing.T) {
	for _, key := range []string{"AWF_SIGNING_KEY", "AWF_TOKEN", "AWF_SERVER_PASEO_PASSWORD"} {
		t.Setenv(key, "secret-value")
	}
	for _, entry := range independentEnvironment() {
		for _, prefix := range []string{"AWF_SIGNING_KEY=", "AWF_TOKEN=", "AWF_SERVER_PASEO_PASSWORD="} {
			if strings.HasPrefix(entry, prefix) {
				t.Fatalf("secret passed to subprocess: %s", prefix)
			}
		}
	}
}

func TestCreateHandoffPassesTokenToNewAgent(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	script := "#!/bin/sh\ncase \"$1\" in\nstatus) printf '{\"serverId\":\"host\"}' ;;\nrun) printf '%s\\n' \"$@\" > \"$TEST_ARGS\"; printf '{\"agentId\":\"session\"}' ;;\n*) exit 1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "paseo"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_ARGS", log)
	id, err := (Paseo{}).CreateHandoffAgent(context.Background(), Request{Token: "test-credential", AgentName: "tester", Provider: "mock", DispatchID: "handoff", TicketID: 1, Project: "project"}, "host", "workspace")
	if err != nil || id != "session" {
		t.Fatalf("handoff launch: %s %v", id, err)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--env\nAWF_TOKEN=test-credential\n") {
		t.Fatalf("token not passed to agent environment: %s", args)
	}
}
