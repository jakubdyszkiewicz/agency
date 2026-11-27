package tickets

import (
	"context"
	"testing"

	"agency/internal/workflow"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

func TestHandoffUsesNamedPaseoProvider(t *testing.T) {
	daemon := paseotest.New(t)
	daemon.ServerID = "host"
	daemon.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{
		"entries": []any{map[string]any{"id": "workspace", "workspaceDirectory": "/worktrees/ws", "workspaceKind": "worktree"}}, "pageInfo": map[string]any{"hasMore": false},
	}))
	daemon.Handle("agent.create.request", paseotest.Reply("agent.create.response", map[string]any{"agent": map[string]any{"id": "new-agent", "cwd": "/worktrees/ws", "provider": "isodev-codex", "status": "running"}, "error": nil}))
	t.Setenv("AGENCY_SERVER_PASEO_HOST", daemon.Endpoint())
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "")
	t.Setenv("AGENCY_SIGNING_KEY", "test-only-signing-key-32-characters-long")
	j := HandoffJob{AgentHandoff: AgentHandoff{ToAgent: "developer", ID: "handoff"}, Definition: workflow.AgentDefinition{Provider: workflow.Provider{Kind: "codex", Name: "isodev-codex", Codex: &workflow.ProviderSettings{Thinking: "medium"}}}, Source: Agent{HostID: "host", WorkspaceID: "workspace"}, Ticket: Ticket{ID: 1, Project: "project"}, authSessionID: "session"}
	id, err := (paseoHandoffExecutor{}).Create(context.Background(), j)
	if err != nil || id != "new-agent" {
		t.Fatalf("Create = %q, %v", id, err)
	}
	var launch struct {
		Config struct {
			Provider, ThinkingOptionId, ModeId string
		} `json:"config"`
	}
	if err := daemon.Requests("agent.create.request")[0].Decode(&launch); err != nil {
		t.Fatal(err)
	}
	if launch.Config.Provider != "isodev-codex" || launch.Config.ThinkingOptionId != "medium" || launch.Config.ModeId != "auto-review" {
		t.Errorf("agent config: %+v", launch.Config)
	}
}
