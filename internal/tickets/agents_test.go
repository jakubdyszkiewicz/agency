package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"agency/internal/tickets"
)

func TestAgentClaimsAndHistory(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "agents.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, definition(t)); err != nil {
		t.Fatal(err)
	}
	created, err := s.Create(ctx, tickets.CreateInput{Title: "Claim me", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	first := tickets.ClaimInput{Runtime: "paseo", HostID: "host-a", WorkspaceID: "workspace-a", AgentID: "agent-a"}
	claimed, err := s.Claim(ctx, created.ID, first)
	if err != nil || claimed.Agent == nil || claimed.Agent.AgentID != "agent-a" || claimed.Agent.ClaimedAt.IsZero() || claimed.Stage != "backlog" {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	again, err := s.Claim(ctx, created.ID, first)
	if err != nil || !again.UpdatedAt.Equal(claimed.UpdatedAt) || !again.Agent.ClaimedAt.Equal(claimed.Agent.ClaimedAt) {
		t.Fatalf("repeat claim: %+v %v", again, err)
	}
	second := first
	second.AgentID = "agent-b"
	if _, err := s.Claim(ctx, created.ID, second); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("conflicting claim: %v", err)
	}
	second.Handoff = true
	if _, err := s.Claim(ctx, created.ID, second); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"design", "implement"} {
		if _, err := s.Transition(ctx, created.ID, stage); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Transition(ctx, created.ID, "done"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	saved, err := s.Get(ctx, created.ID)
	if err != nil || saved.Agent == nil || saved.Agent.AgentID != "agent-b" || saved.Stage != "done" {
		t.Fatalf("persisted completed link: %+v %v", saved, err)
	}
	board, err := s.Board(ctx)
	if err != nil || len(board.Tickets) != 1 || board.Tickets[0].Agent == nil || board.Tickets[0].Agent.AgentID != "agent-b" {
		t.Fatalf("board association: %+v %v", board, err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var history, current int
	if err := db.QueryRow(`SELECT count(*), count(CASE WHEN released_at IS NULL THEN 1 END) FROM ticket_agents WHERE ticket_id = ?`, created.ID).Scan(&history, &current); err != nil || history != 2 || current != 1 {
		t.Fatalf("claim history: %d %d %v", history, current, err)
	}
	if err := s.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM ticket_agents`).Scan(&history); err != nil || history != 0 {
		t.Fatalf("orphan claim history: %d %v", history, err)
	}
	if _, err := s.Claim(ctx, created.ID, first); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("missing ticket: %v", err)
	}
}

func TestConcurrentAgentClaims(t *testing.T) {
	s, err := tickets.Open(filepath.Join(t.TempDir(), "agents.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ticket, err := s.Create(context.Background(), tickets.CreateInput{Title: "Race for claim"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, agent := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Claim(context.Background(), ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", AgentID: agent})
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var successes, conflicts int
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, tickets.ErrAgentConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d", successes, conflicts)
	}
}

func TestMigrateWorkflowDatabaseForClaims(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v1.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.Create(context.Background(), tickets.CreateInput{Title: "Keep existing ticket"})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`DROP TABLE pull_request_items; DROP TABLE pull_request_rounds; DROP TABLE pull_requests; DROP TABLE review_comments; DROP TABLE review_findings; DROP TABLE review_verdicts; DROP TABLE review_rounds; DROP TABLE reviews; DROP TABLE agent_handoffs; DROP TABLE ticket_agents; DROP TABLE ticket_dispatches; DROP TABLE transition_attempts; DROP TABLE human_approvals; DROP TABLE approval_notifications; DROP TABLE lead_sessions; DROP TABLE ticket_questions; DROP TABLE ticket_messages; DROP TABLE ticket_retros; DROP TABLE lead_notifications; DROP TABLE ticket_trace_spans; DROP INDEX tickets_archived_at; ALTER TABLE tickets DROP COLUMN archived_at; ALTER TABLE tickets DROP COLUMN created_by; PRAGMA user_version = 1;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err = tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	preserved, err := s.Get(context.Background(), created.ID)
	if err != nil || preserved.Title != created.Title || preserved.Agent != nil {
		t.Fatalf("migration lost ticket: %+v %v", preserved, err)
	}
	if _, err := s.Claim(context.Background(), created.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", AgentID: "agent"}); err != nil {
		t.Fatal(err)
	}
}
