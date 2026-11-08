package apimapping

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"awf/internal/agentstate"
	"awf/internal/tickets"
	"awf/internal/verification"
	"awf/internal/workflow"
)

// Compare wire shapes as well as values: omitempty and nullable fields matter to clients.
func assertSameJSON(t *testing.T, a, b any) {
	t.Helper()
	encode := func(v any) any {
		data, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		var result any
		if e = json.Unmarshal(data, &result); e != nil {
			t.Fatal(e)
		}
		return result
	}
	left, right := encode(a), encode(b)
	if !reflect.DeepEqual(left, right) {
		t.Fatalf("wire representation differs:\ndomain: %#v\nAPI: %#v", left, right)
	}
}
func TestWorkflowMappingPreservesContract(t *testing.T) {
	f, e := os.Open("../../examples/awf-workflow-commands.yaml")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	config, e := workflow.Parse(f)
	if e != nil {
		t.Fatal(e)
	}
	mapped := ToConfig(config)
	assertSameJSON(t, config, mapped)
	assertSameJSON(t, config, FromConfig(mapped))
}
func TestTicketMappingPreservesNestedContract(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	exit := 1
	v := tickets.Ticket{ID: 3, Title: "example", Project: "project", Workflow: "feature", Stage: "review", CreatedAt: now, UpdatedAt: now, Agent: &tickets.Agent{Runtime: "paseo", AgentID: "agent", HostID: "host", ClaimedAt: now}, NextStages: []string{"done"}, HumanGates: []tickets.HumanGate{{ID: "gate", TicketID: 3, Status: "pending", CreatedAt: now, Wakeup: &tickets.Wakeup{Status: "failed", Attempts: 2, Error: "unavailable"}}}, Verification: &tickets.VerificationResult{ID: "attempt", TicketID: 3, From: "review", To: "done", Status: "failed", StartedAt: now, Checks: []verification.CheckResult{{Name: "test", Kind: "command", Status: "failed", ExitCode: &exit, DurationMS: 9}}, Definition: workflow.Verification{Execution: "worker-workspace", Checks: []workflow.Check{{Name: "test", Kind: "command", Command: &workflow.Command{Run: "go test ./...", Timeout: "10m"}}}}},
		Status: tickets.StatusAwaitingInput, StatusReason: "waiting for permission", AgentState: &agentstate.Observation{AgentID: "agent", State: agentstate.Running, PendingPermissions: []string{"Bash"}, Since: now, ObservedAt: now}}
	assertSameJSON(t, v, ToTicket(v))
	v.StatusReason, v.AgentState = "", &agentstate.Observation{AgentID: "agent", State: agentstate.Unknown, Detail: "Paseo is unavailable", Since: now, ObservedAt: now}
	assertSameJSON(t, v, ToTicket(v))
}

func TestProviderSettingsRoundTrip(t *testing.T) {
	settings := &workflow.ProviderSettings{Model: "model", Thinking: "medium", Mode: "build"}
	for _, provider := range []workflow.Provider{
		{Kind: "codex", Codex: settings},
		{Kind: "codex", Name: "isodev-codex", Codex: settings},
		{Kind: "claude", Claude: settings},
		{Kind: "opencode", Opencode: settings},
		{Kind: "mock", Mock: settings},
	} {
		t.Run(provider.Kind, func(t *testing.T) {
			config := workflow.Config{
				APIVersion: "awf/v1", Kind: "Project", Metadata: workflow.Metadata{Project: "providers"},
				Spec: workflow.Spec{
					Agents: []workflow.AgentDefinition{{Name: "developer", Provider: provider}},
					Workflows: map[string]workflow.Workflow{"feature": {

						Stages: []workflow.Stage{{Name: "work", Agent: "developer"}},
					}},
				},
			}
			config = config.Normalized()
			if err := config.Validate(); err != nil {
				t.Fatal(err)
			}
			mapped := ToConfig(config)
			assertSameJSON(t, config, mapped)
			assertSameJSON(t, config, FromConfig(mapped))
		})
	}
}
