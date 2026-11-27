package tickets_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"agency/internal/tickets"
)

func TestArchiveUnfinishedTickets(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // No Paseo: workspace cleanup reports unavailable.
	ctx := context.Background()
	s, err := tickets.Open(filepath.Join(t.TempDir(), "archive.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Apply(ctx, definition(t)); err != nil {
		t.Fatal(err)
	}
	backlog, err := s.Create(ctx, tickets.CreateInput{Title: "Not wanted", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.Archive(ctx, backlog.ID, false)
	if err != nil || !result.Changed || result.Ticket.ArchivedAt == nil || result.Ticket.Stage != "backlog" || result.WorkspaceArchive.Status != "not_linked" {
		t.Fatalf("archive backlog: %+v %v", result, err)
	}
	unassigned, err := s.Create(ctx, tickets.CreateInput{Title: "Loose idea"})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := s.Archive(ctx, unassigned.ID, false); err != nil || result.Ticket.ArchivedAt == nil {
		t.Fatalf("archive unassigned: %+v %v", result, err)
	}

	dispatching, err := s.Create(ctx, tickets.CreateInput{Title: "Starting", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginDispatch(ctx, dispatching.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Archive(ctx, dispatching.ID, false); !errors.Is(err, tickets.ErrDispatchConflict) {
		t.Fatalf("archived during a dispatch: %v", err)
	}
	if current, _ := s.Get(ctx, dispatching.ID); current.ArchivedAt != nil {
		t.Fatal("rejected archive changed the ticket")
	}

	// Archived tickets can be deleted.
	if err := s.Delete(ctx, backlog.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, backlog.ID); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("deleted ticket remains: %v", err)
	}
}

func TestArchiveActiveTicketCancelsQueuedHandoff(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	result, err := f.store.Archive(ctx, f.ticket.ID, false)
	if err != nil || result.Ticket.ArchivedAt == nil || result.Ticket.Stage != "testing" {
		t.Fatalf("archive active ticket: %+v %v", result, err)
	}
	if result.WorkspaceArchive.Status != "unavailable" || result.WorkspaceArchive.Error == "" {
		t.Fatalf("linked workspace cleanup must be attempted: %+v", result.WorkspaceArchive)
	}
	r := &handoffRuntime{}
	retryNow(t, f.path)
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff == nil || current.Handoff.Status != "canceled" || r.creates != 0 || len(r.messages) != 0 {
		t.Fatalf("archived ticket handoff: %+v %v (creates %d)", current.Handoff, err, r.creates)
	}
}
