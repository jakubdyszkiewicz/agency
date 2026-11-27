package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agency/internal/tickets"
	"agency/internal/workflow"
)

func definition(t *testing.T) workflow.Config {
	t.Helper()
	data, err := os.ReadFile("../workflow/testdata/guidance.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestApplyAndTransition(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "agency.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	c := definition(t)
	result, err := s.Apply(ctx, c)
	if err != nil || !result.Changed {
		t.Fatalf("apply: %+v, %v", result, err)
	}
	result, err = s.Apply(ctx, c)
	if err != nil || result.Changed {
		t.Fatalf("reapply: %+v, %v", result, err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Feature", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil || ticket.Stage != "backlog" {
		t.Fatalf("create: %+v, %v", ticket, err)
	}
	if _, err := s.Create(ctx, tickets.CreateInput{Title: "Bug", Project: c.Metadata.Project, Workflow: "bugfix"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, tickets.CreateInput{Title: "Bad", Project: c.Metadata.Project, Workflow: "missing"}); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("missing workflow: %v", err)
	}
	if _, err := s.Create(ctx, tickets.CreateInput{Title: "Bad", Project: "missing", Workflow: "feature"}); !errors.Is(err, tickets.ErrProjectNotFound) {
		t.Fatalf("missing project: %v", err)
	}
	for _, target := range []string{"missing", "triage"} {
		if _, err := s.Transition(ctx, ticket.ID, target); !errors.Is(err, tickets.ErrInvalid) {
			t.Fatalf("target %q: %v", target, err)
		}
	}
	unchanged, err := s.Get(ctx, ticket.ID)
	if err != nil || unchanged.Stage != "backlog" || !unchanged.UpdatedAt.Equal(ticket.UpdatedAt) {
		t.Fatalf("invalid move changed ticket: %+v %v", unchanged, err)
	}
	// Skipping a stage is rejected; complete stages in order.
	if _, err := s.Transition(ctx, ticket.ID, "done"); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("skipped stages: %v", err)
	}
	for _, stage := range []string{"design", "implement"} {
		if _, err := s.Transition(ctx, ticket.ID, stage); err != nil {
			t.Fatal(err)
		}
	}
	moved, err := s.Transition(ctx, ticket.ID, "done")
	if err != nil || moved.Stage != "done" || !moved.CreatedAt.Equal(ticket.CreatedAt) || !moved.UpdatedAt.After(ticket.UpdatedAt) {
		t.Fatalf("transition: %+v, %v", moved, err)
	}
	again, err := s.Transition(ctx, ticket.ID, "done")
	if err != nil || !again.UpdatedAt.Equal(moved.UpdatedAt) {
		t.Fatalf("same-stage no-op: %+v %v", again, err)
	}

	// Applying a changed initial stage must not move existing tickets.
	feature := c.Spec.Workflows["feature"]
	feature.Stages[0], feature.Stages[1] = feature.Stages[1], feature.Stages[0]
	c.Spec.Workflows["feature"] = feature
	if result, err := s.Apply(ctx, c); err != nil || !result.Changed {
		t.Fatalf("update: %+v %v", result, err)
	}
	later, err := s.Create(ctx, tickets.CreateInput{Title: "Later", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil || later.Stage != "backlog" || later.NextStages[0] != "implement" {
		t.Fatalf("updated initial: %+v %v", later, err)
	}
	// A desired configuration may not remove occupied stages or workflows.
	if _, err := s.Transition(ctx, later.ID, "implement"); err != nil {
		t.Fatal(err)
	}
	bad := definition(t)
	removed := bad.Spec.Workflows["feature"]
	removed.Stages = removed.Stages[:len(removed.Stages)-1]
	bad.Spec.Workflows["feature"] = removed
	w := bad.Spec.Workflows["feature"]
	w.Transitions = nil
	bad.Spec.Workflows["feature"] = w
	if _, err := s.Apply(ctx, bad); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("remove occupied stage: %v", err)
	}
	bad = definition(t)
	delete(bad.Spec.Workflows, "bugfix")
	if _, err := s.Apply(ctx, bad); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("remove occupied workflow: %v", err)
	}
	// Ensure failed applies did not partially replace any configuration.
	saved, err := s.Project(ctx, c.Metadata.Project)
	if err != nil || saved.Spec.Workflows["feature"].StartStage != "implement" || len(saved.Spec.Workflows) != 2 {
		t.Fatalf("partial apply: %+v %v", saved, err)
	}
	s.Close()
	s, err = tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := s.Get(ctx, ticket.ID)
	if err != nil || persisted.Stage != "done" || !persisted.UpdatedAt.Equal(moved.UpdatedAt) {
		t.Fatalf("restart: %+v %v", persisted, err)
	}
	if _, err := s.Transition(ctx, ticket.ID, "design"); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("leaving terminal stage: %v", err)
	}
	if _, err := s.Transition(ctx, 99999, "design"); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("missing ticket: %v", err)
	}
	legacy, err := s.Create(ctx, tickets.CreateInput{Title: "Unassigned"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, legacy.ID, "design"); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("unassigned: %v", err)
	}
	// History and ticket state are committed together and no-op moves add no rows.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM ticket_transitions WHERE ticket_id = ?`, ticket.ID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("history count: %d %v", count, err)
	}
	if err := s.Delete(ctx, ticket.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM ticket_transitions WHERE ticket_id = ?`, ticket.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan history: %d %v", count, err)
	}
}

func TestMigrateOriginalDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE tickets (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT NOT NULL, description TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
		INSERT INTO tickets VALUES (42, 'Existing', 'Keep me', '2026-10-31T09:00:00Z', '2026-10-31T09:00:00Z');`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := tickets.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		ticket, err := s.Get(context.Background(), 42)
		s.Close()
		if err != nil || ticket.Title != "Existing" || ticket.Description != "Keep me" || ticket.Project != "" || ticket.Stage != "" {
			t.Fatalf("migration: %+v %v", ticket, err)
		}
	}
}

func TestProjectIsolationAndCompleteReplacement(t *testing.T) {
	ctx := context.Background()
	s, err := tickets.Open(filepath.Join(t.TempDir(), "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first, second := definition(t), definition(t)
	second.Metadata.Project = "second-project"
	for _, c := range []workflow.Config{first, second} {
		if _, err := s.Apply(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Second project bug", Project: second.Metadata.Project, Workflow: "bugfix"})
	if err != nil {
		t.Fatal(err)
	}
	delete(first.Spec.Workflows, "bugfix")
	if _, err := s.Apply(ctx, first); err != nil {
		t.Fatalf("other project's tickets blocked apply: %v", err)
	}
	saved, err := s.Project(ctx, first.Metadata.Project)
	if err != nil || len(saved.Spec.Workflows) != 1 {
		t.Fatalf("definition was merged rather than replaced: %+v %v", saved, err)
	}
	if _, err := s.Create(ctx, tickets.CreateInput{Title: "Removed workflow", Project: first.Metadata.Project, Workflow: "bugfix"}); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("removed workflow still usable: %v", err)
	}
	if _, err := s.Transition(ctx, ticket.ID, "triage"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, ticket.ID, "fix"); err != nil {
		t.Fatalf("other project's workflow changed: %v", err)
	}
	invalid := definition(t)
	w := invalid.Spec.Workflows["feature"]
	w.Stages[0].Name = "bad/name"
	invalid.Spec.Workflows["feature"] = w
	if _, err := s.Apply(ctx, invalid); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("invalid config: %v", err)
	}
	saved, err = s.Project(ctx, first.Metadata.Project)
	if err != nil || len(saved.Spec.Workflows) != 1 {
		t.Fatalf("invalid apply changed definition: %+v %v", saved, err)
	}
}

func TestNextStageGuidance(t *testing.T) {
	ctx := context.Background()
	s, err := tickets.Open(filepath.Join(t.TempDir(), "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := definition(t)
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Ordered", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ stage, next string }{{"backlog", "design"}, {"design", "implement"}, {"implement", "done"}, {"done", ""}} {
		if ticket.Stage != step.stage || strings.Join(ticket.NextStages, ",") != step.next {
			t.Fatalf("guidance: %+v", ticket)
		}
		if step.next != "" {
			ticket, err = s.Transition(ctx, ticket.ID, step.next)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.Transition(ctx, ticket.ID, "design"); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("backward transition: %v", err)
	}
}

// A check too long for the Paseo terminal is refused when the project is
// applied, not when every transition later tries to run it.
func TestApplyRefusesACheckTooLongForTheTerminal(t *testing.T) {
	s, err := tickets.Open(filepath.Join(t.TempDir(), "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := definition(t)
	w := c.Spec.Workflows["feature"]
	long := strings.Repeat("echo 'step done'\n", 200)
	w.Stages[0].Verification = workflow.Verification{Execution: "worker-workspace", Checks: []workflow.Check{{Name: "test", Kind: "command", Command: &workflow.Command{Run: long}}}}
	c.Spec.Workflows["feature"] = w
	if _, err := s.Apply(context.Background(), c); !errors.Is(err, tickets.ErrInvalid) || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("a check too long for the terminal was applied: %v", err)
	}
	w.Stages[0].Verification.Checks[0].Command.Run = "make test"
	c.Spec.Workflows["feature"] = w
	if _, err := s.Apply(context.Background(), c); err != nil {
		t.Fatalf("a short check was refused: %v", err)
	}
}
