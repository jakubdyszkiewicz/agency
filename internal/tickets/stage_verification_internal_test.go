package tickets

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"agency/internal/verification"
	"agency/internal/workflow"
)

func TestAddGuidanceSetsStageVerification(t *testing.T) {
	check := workflow.Check{Name: "test", Kind: "command", Command: &workflow.Command{Run: "mise run test"}}
	cfg := workflow.Config{Spec: workflow.Spec{Workflows: map[string]workflow.Workflow{"feature": {
		StartStage: "work",
		Stages: []workflow.Stage{
			{Name: "work", Agent: "developer", Verification: workflow.Verification{Checks: []workflow.Check{check}}},
			{Name: "bare", Agent: "developer"},
			{Name: "gated", Agent: "developer", Verification: workflow.Verification{Gates: []workflow.Gate{{Name: "ok"}}}},
			{Name: "review", Agent: "developer", Verification: workflow.Verification{Review: &workflow.Review{Reviewers: []workflow.Reviewer{{Name: "r", Agent: "reviewer"}}}}},
			{Name: "pr", Agent: "developer", PullRequest: &workflow.PullRequest{}},
		},
	}}}}
	for _, tc := range []struct {
		name   string
		ticket Ticket
		want   bool
	}{
		{"checks", Ticket{Project: "p", Workflow: "feature", Stage: "work"}, true},
		{"gates only", Ticket{Project: "p", Workflow: "feature", Stage: "gated"}, true},
		{"review only", Ticket{Project: "p", Workflow: "feature", Stage: "review"}, true},
		{"no verification", Ticket{Project: "p", Workflow: "feature", Stage: "bare"}, false},
		{"backlog", Ticket{Project: "p", Workflow: "feature", Stage: "backlog"}, false},
		{"done", Ticket{Project: "p", Workflow: "feature", Stage: "done"}, false},
		{"pull request stage", Ticket{Project: "p", Workflow: "feature", Stage: "pr"}, false},
		{"no project", Ticket{Workflow: "feature", Stage: "work"}, false},
		{"archived", Ticket{Project: "p", Workflow: "feature", Stage: "work", ArchivedAt: &time.Time{}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addGuidance(&tc.ticket, cfg)
			if got := tc.ticket.StageVerification != nil; got != tc.want {
				t.Fatalf("StageVerification set = %v, want %v: %+v", got, tc.want, tc.ticket.StageVerification)
			}
		})
	}
	// The field is a copy of the stage definition.
	tk := Ticket{Project: "p", Workflow: "feature", Stage: "work"}
	addGuidance(&tk, cfg)
	if len(tk.StageVerification.Checks) != 1 || tk.StageVerification.Checks[0].Command.Run != "mise run test" {
		t.Fatalf("checks: %+v", tk.StageVerification)
	}
}

func TestReusedChecksAttempt(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	visit := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	passed := []verification.CheckResult{{Name: "test", Status: "passed"}}
	n := 0
	insert := func(id, from, commit string, status string, started time.Time, checks []verification.CheckResult) {
		t.Helper()
		n++
		r := VerificationResult{ID: id, TicketID: 1, From: from, Status: status, Commit: commit, Checks: checks, StartedAt: started}
		data, _ := json.Marshal(r)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES (?, 1, ?, ?, ?)`, id, status, string(data), started.Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	after := visit.Add(time.Minute)
	insert("before-visit", "work", "c1", "waiting_for_review", visit.Add(-time.Hour), passed)
	insert("other-stage", "other", "c1", "waiting_for_review", after, passed)
	insert("other-commit", "work", "c2", "waiting_for_review", after.Add(time.Second), passed)
	insert("failed-check", "work", "c1", "waiting_for_review", after.Add(2*time.Second), []verification.CheckResult{{Name: "test", Status: "failed"}})
	insert("no-checks", "work", "c1", "waiting_for_review", after.Add(3*time.Second), nil)
	insert("not-waiting", "work", "c1", "failed", after.Add(4*time.Second), passed)
	find := func() string {
		t.Helper()
		id, err := reusedChecksAttempt(ctx, s.db, 1, "work", "c1", visit)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if id := find(); id != "" {
		t.Fatalf("no attempt qualifies, got %q", id)
	}
	insert("round-1", "work", "c1", "waiting_for_review", after.Add(5*time.Second), passed)
	if id := find(); id != "round-1" {
		t.Fatalf("got %q", id)
	}
	// The latest qualifying attempt wins.
	insert("round-2", "work", "c1", "waiting_for_review", after.Add(6*time.Second), passed)
	if id := find(); id != "round-2" {
		t.Fatalf("got %q", id)
	}
	if id, err := reusedChecksAttempt(ctx, s.db, 2, "work", "c1", visit); err != nil || id != "" {
		t.Fatalf("another ticket: %q %v", id, err)
	}
}
