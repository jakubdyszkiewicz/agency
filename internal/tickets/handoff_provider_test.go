package tickets

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"awf/internal/workflow"
)

func TestHandoffUsesNamedPaseoProvider(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := `#!/bin/sh
if [ "$1" = status ]; then
  printf '{"serverId":"host"}'
else
  printf '%s\n' "$@" > "$HANDOFF_ARGS"
  printf '{"agentId":"new-agent"}'
fi
`
	if err := os.WriteFile(filepath.Join(dir, "paseo"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("HANDOFF_ARGS", argsFile)
	t.Setenv("AWF_SIGNING_KEY", "test-only-signing-key-32-characters-long")
	j := HandoffJob{AgentHandoff: AgentHandoff{ToAgent: "developer", ID: "handoff"}, Definition: workflow.AgentDefinition{Provider: workflow.Provider{Kind: "codex", Name: "isodev-codex", Codex: &workflow.ProviderSettings{Thinking: "medium"}}}, Source: Agent{HostID: "host", WorkspaceID: "workspace"}, Ticket: Ticket{ID: 1, Project: "project"}, authSessionID: "session"}
	id, err := (paseoHandoffExecutor{}).Create(context.Background(), j)
	if err != nil || id != "new-agent" {
		t.Fatalf("Create = %q, %v", id, err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--provider\nisodev-codex\n", "--thinking\nmedium\n", "--mode\nauto-review\n"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("missing %q from invocation", want)
		}
	}
}
