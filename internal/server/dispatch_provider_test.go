package server

import (
	"strings"
	"testing"

	"agency/internal/api"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

func TestRuntimeRequestPaseoProviderName(t *testing.T) {
	for _, tc := range []struct {
		name, configured, override, mode, wantProvider, wantMode string
	}{
		{name: "defaults to kind", wantProvider: "codex", wantMode: "auto-review"},
		{name: "named provider", configured: "isodev-codex", wantProvider: "isodev-codex", wantMode: "auto-review"},
		{name: "override", configured: "isodev-codex", override: "other-codex", wantProvider: "other-codex", wantMode: "auto-review"},
		{name: "known different override", configured: "isodev-codex", override: "claude", wantProvider: "claude"},
		{name: "explicit mode", configured: "isodev-codex", mode: "plan", wantProvider: "isodev-codex", wantMode: "plan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := workflow.Config{Spec: workflow.Spec{
				AgentRuntime: &workflow.AgentRuntime{Type: "paseo", Paseo: &workflow.Paseo{ProjectKey: "project"}},
				Agents:       []workflow.AgentDefinition{{Name: "developer", Provider: workflow.Provider{Kind: "codex", Name: tc.configured, Codex: &workflow.ProviderSettings{Thinking: "medium", Mode: tc.mode}}}},
				Workflows:    map[string]workflow.Workflow{"feature": {StartStage: "implement", Stages: []workflow.Stage{{Name: "implement", Agent: "developer"}}}},
			}}
			options := api.LaunchDispatchRequest{Base: "main"}
			if tc.override != "" {
				options.Provider = &tc.override
			}
			req, _, err := runtimeRequest(c, "feature", options)
			if err != nil {
				t.Fatal(err)
			}
			if req.Provider != tc.wantProvider || req.Mode != tc.wantMode || req.Thinking != "medium" {
				t.Fatalf("unexpected runtime request: %+v", req)
			}
		})
	}
}

// The server may run inside a Paseo session or with a lead token in its
// environment; the dispatched agent's instructions must not depend on that.
func TestDispatchInstructionsIgnoreTheServerEnvironment(t *testing.T) {
	t.Setenv("PASEO_AGENT_ID", "the-server-session")
	t.Setenv("AGENCY_TOKEN", "")
	claimed := tickets.Ticket{ID: 3, Project: "p", Workflow: "feature", Stage: "design", Prompt: "Write the design.", Agent: &tickets.Agent{Name: "developer", AgentID: "dispatched-agent"}}
	text, err := dispatchInstructions(claimed)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Write the design.") {
		t.Fatalf("the stage prompt was withheld from the dispatched agent:\n%s", text)
	}
}
