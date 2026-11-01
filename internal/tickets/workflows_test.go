package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"awf/internal/tickets"
	"awf/internal/workflow"
)

func definition(t *testing.T) workflow.Config {
	t.Helper()
	data, err := os.ReadFile("../../examples/awf-workflow.yaml")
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
	path := filepath.Join(t.TempDir(), "awf.db")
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
	for _, target := range []string{"missing", "triage", ""} {
		if _, err := s.Transition(ctx, ticket.ID, target); !errors.Is(err, tickets.ErrInvalid) {
			t.Fatalf("target %q: %v", target, err)
		}
	}
	unchanged, err := s.Get(ctx, ticket.ID)
	if err != nil || unchanged.Stage != "backlog" || !unchanged.UpdatedAt.Equal(ticket.UpdatedAt) {
		t.Fatalf("invalid move changed ticket: %+v %v", unchanged, err)
	}
	// No declared edge exists from design to done; terminal stages may also be left.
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
	feature.StartStage = "implement"
	c.Spec.Workflows["feature"] = feature
	if result, err := s.Apply(ctx, c); err != nil || !result.Changed {
		t.Fatalf("update: %+v %v", result, err)
	}
	later, err := s.Create(ctx, tickets.CreateInput{Title: "Later", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil || later.Stage != "backlog" || later.NextStages[0] != "implement" {
		t.Fatalf("updated initial: %+v %v", later, err)
	}
	// A desired configuration may not remove occupied stages or workflows.
	bad := definition(t)
	delete(bad.Spec.Workflows["feature"].Stages, "done")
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
	if _, err := s.Transition(ctx, ticket.ID, "design"); err != nil {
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
	if err := db.QueryRow(`SELECT count(*) FROM ticket_transitions WHERE ticket_id = ?`, ticket.ID).Scan(&count); err != nil || count != 2 {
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
	s, err := tickets.Open(filepath.Join(t.TempDir(), "awf.db"))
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
	if _, err := s.Transition(ctx, ticket.ID, "fix"); err != nil {
		t.Fatalf("other project's workflow changed: %v", err)
	}
	invalid := definition(t)
	w := invalid.Spec.Workflows["feature"]
	w.StartStage = "missing"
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
	s, err := tickets.Open(filepath.Join(t.TempDir(), "awf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := definition(t)
	w := c.Spec.Workflows["feature"]
	w.Transitions = append(w.Transitions, workflow.Transition{From: "design", To: "done"}, workflow.Transition{From: "design", To: "implement"})
	c.Spec.Workflows["feature"] = w
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	feature, err := s.Create(ctx, tickets.CreateInput{Title: "Branching", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	feature, err = s.Transition(ctx, feature.ID, "design")
	if err != nil || strings.Join(feature.NextStages, ",") != "implement,done" {
		t.Fatalf("branch choices: %+v %v", feature, err)
	}
	bug, err := s.Create(ctx, tickets.CreateInput{Title: "No edges", Project: c.Metadata.Project, Workflow: "bugfix"})
	if err != nil {
		t.Fatal(err)
	}
	bug, err = s.Transition(ctx, bug.ID, "triage")
	if err != nil || strings.Join(bug.NextStages, ",") != "backlog,done,fix" {
		t.Fatalf("undeclared order choices: %+v %v", bug, err)
	}
	moved, err := s.Transition(ctx, feature.ID, "done")
	if err != nil || moved.PreviousStage != "design" || !moved.Terminal || len(moved.NextStages) != 0 {
		t.Fatalf("terminal guidance: %+v %v", moved, err)
	}
	back, err := s.Transition(ctx, feature.ID, "design")
	if err != nil || back.PreviousStage != "done" || back.Terminal || strings.Join(back.NextStages, ",") != "implement,done" {
		t.Fatalf("backwards guidance: %+v %v", back, err)
	}
	// Reapplying removes the branch immediately from guidance without moving the ticket.
	c = definition(t)
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	shown, err := s.Get(ctx, feature.ID)
	if err != nil || shown.PreviousStage != "" || strings.Join(shown.NextStages, ",") != "implement" {
		t.Fatalf("updated guidance: %+v %v", shown, err)
	}
}

func TestStoredLegacyProjectUpgradedOnRead(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "awf.db")
	store, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	c := definition(t)
	if _, err := store.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE projects SET config = replace(replace(config, 'awf/v1', 'awf/v1alpha1'), '"kind":"Project"', '"kind":"ProjectWorkflows"') WHERE name = ?`, c.Metadata.Project)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.Project(ctx, c.Metadata.Project)
	if err != nil {
		t.Fatal(err)
	}
	if project.APIVersion != "awf/v1" || project.Kind != "Project" {
		t.Fatalf("project: %+v", project)
	}
	board, err := store.Board(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Projects) != 1 || board.Projects[0].APIVersion != "awf/v1" || board.Projects[0].Kind != "Project" {
		t.Fatalf("board projects: %+v", board.Projects)
	}
}
