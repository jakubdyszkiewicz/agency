package apimapping

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"agency/internal/agentstate"
	"agency/internal/tickets"
	"agency/internal/verification"
	"agency/internal/workflow"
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
	f, e := os.Open("../../examples/agency-workflow-commands.yaml")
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
	// The stage's verification and the reused checks' attempt survive the mapping.
	stage := workflow.Verification{Execution: "worker-workspace", Gates: []workflow.Gate{{Name: "acceptance"}}, Checks: []workflow.Check{{Name: "test", Kind: "command", Command: &workflow.Command{Run: "mise run test", WorkingDirectory: "sub", Timeout: "20s"}}}, Review: &workflow.Review{MaxRounds: 2, Reviewers: []workflow.Reviewer{{Name: "r", Agent: "a"}}}}
	v.StageVerification, v.Verification.ChecksFrom = &stage, "earlier"
	assertSameJSON(t, v, ToTicket(v))
	if got := ToTicket(v); got.StageVerification == nil || got.Verification == nil || got.Verification.ChecksFrom == nil || *got.Verification.ChecksFrom != "earlier" {
		t.Fatalf("mapped: %+v", got)
	}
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
				APIVersion: "agency/v1", Kind: "Project", Metadata: workflow.Metadata{Project: "providers"},
				Spec: workflow.Spec{
					Repository: "github.com/example/project",
					Agents:     []workflow.AgentDefinition{{Name: "developer", Provider: provider}},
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

func TestReviewMappingPreservesContract(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	summary := tickets.ReviewSummary{ID: "r1", TicketID: 4, Stage: "design", Status: "changes_requested", Round: 2, MaxRounds: 3, Turn: "stage_agent", StageAgent: "developer", Reviewer: "design-review", ReviewerAgent: "reviewer",
		OpenBlockingFindings: 1, BaseCommit: "b", HeadCommit: "h", DiffRange: "p..h", CreatedAt: now}
	review := tickets.Review{ReviewSummary: summary,
		Rounds: []tickets.ReviewRound{{Number: 2, Scope: "incremental", PrevCommit: "p", HeadCommit: "h", DiffRange: "p..h", ChangedFiles: []string{"a.md"}, GrantedBy: "admin/ops", SubmittedAt: now,
			Verdicts: []tickets.ReviewVerdict{{Reviewer: "design-review", Agent: "reviewer", Verdict: "changes_requested", Summary: "s", SubmittedAt: &now}, {Reviewer: "other", Agent: "x"}}}},
		Findings: []tickets.Finding{{Number: 1, Reviewer: "design-review", RoundOpened: 1, Severity: "blocking", Status: "disputed", File: "a.md", Line: 7, Title: "t", Body: "b", ReopenCount: 1,
			Comments: []tickets.FindingComment{{ID: 9, Round: 1, Actor: "agent", Role: "stage_agent", Action: "disputed", Commit: "c", Message: "m", CreatedAt: now}}}, {Number: 2, Reviewer: "design-review", Severity: "suggestion", Status: "open", Title: "t2", Comments: []tickets.FindingComment{}}}}
	assertSameJSON(t, review, ToReview(review))
	assertSameJSON(t, summary, ToReviewSummary(summary))
	approved := summary
	approved.Status, approved.ApprovedCommit, approved.FinishedAt = "approved", "h", &now
	assertSameJSON(t, approved, ToReviewSummary(approved))
	assertSameJSON(t, tickets.VerificationResult{ID: "v", Status: "waiting_for_review", Review: &summary, Checks: []verification.CheckResult{}, StartedAt: now}, ToVerificationResult(tickets.VerificationResult{ID: "v", Status: "waiting_for_review", Review: &summary, Checks: []verification.CheckResult{}, StartedAt: now}))
	config := workflow.Verification{Execution: "worker-workspace", Review: &workflow.Review{MaxRounds: 2, Reviewers: []workflow.Reviewer{{Name: "r", Agent: "a", Prompt: "p"}}}}
	assertSameJSON(t, config, toVerification(config))
	if got := fromVerification(toVerification(config)); !reflect.DeepEqual(got, config) {
		t.Fatalf("review config round trip: %+v", got)
	}
}

func TestPullRequestMappingPreservesContract(t *testing.T) {
	config := workflow.Config{
		APIVersion: "agency/v1", Kind: "Project", Metadata: workflow.Metadata{Project: "pr"},
		Spec: workflow.Spec{
			Repository:   "github.com/example/project",
			AgentRuntime: &workflow.AgentRuntime{Type: "paseo"},
			Agents:       []workflow.AgentDefinition{{Name: "developer", Provider: workflow.Provider{Kind: "codex", Codex: &workflow.ProviderSettings{}}}},
			Workflows: map[string]workflow.Workflow{"feature": {Stages: []workflow.Stage{
				{Name: "implement", Agent: "developer"},
				{Name: "pull-request", Agent: "developer", PullRequest: &workflow.PullRequest{MaxRounds: 7}},
			}}},
		},
	}.Normalized()
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	mapped := ToConfig(config)
	if mapped.Spec.Repository != "github.com/example/project" || mapped.Spec.Workflows["feature"].Stages[1].PullRequest == nil || *mapped.Spec.Workflows["feature"].Stages[1].PullRequest.MaxRounds != 7 {
		t.Fatalf("mapped: %+v", mapped.Spec)
	}
	if mapped.Spec.AgentRuntime.Paseo == nil || mapped.Spec.AgentRuntime.Paseo.ProjectKey == nil || *mapped.Spec.AgentRuntime.Paseo.ProjectKey != "remote:github.com/example/project" {
		t.Fatalf("the inferred project key is part of the contract: %+v", mapped.Spec.AgentRuntime)
	}
	assertSameJSON(t, config, mapped)
	assertSameJSON(t, config, FromConfig(mapped))
}
