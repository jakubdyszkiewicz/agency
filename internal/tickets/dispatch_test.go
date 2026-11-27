package tickets_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"agency/internal/tickets"
)

func TestDispatchReservationLifecycle(t *testing.T) {
	ctx := context.Background()
	s, err := tickets.Open(filepath.Join(t.TempDir(), "dispatch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Apply(ctx, definition(t)); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Backlog", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	dispatches := make(chan tickets.Dispatch, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := s.BeginDispatch(ctx, ticket.ID)
			results <- err
			if err == nil {
				dispatches <- d
			}
		}()
	}
	wg.Wait()
	close(results)
	close(dispatches)
	successes, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, tickets.ErrDispatchConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("dispatch races: %d successes %d conflicts", successes, conflicts)
	}
	first := <-dispatches
	if err := s.Delete(ctx, ticket.ID); !errors.Is(err, tickets.ErrDispatchConflict) {
		t.Fatalf("deleted reserved ticket: %v", err)
	}
	if err := s.UpdateDispatch(ctx, ticket.ID, first.ID, "failed", "preparation failed"); err != nil {
		t.Fatal(err)
	}
	d, err := s.BeginDispatch(ctx, ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID == first.ID || d.Ticket.Stage != "backlog" || d.Project.Spec.Workflows["feature"].StartStage != "design" {
		t.Fatalf("new dispatch: %+v", d)
	}
	if err := s.UpdateDispatch(ctx, ticket.ID, d.ID, "launching", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDispatch(ctx, ticket.ID, d.ID, "failed", ""); !errors.Is(err, tickets.ErrDispatchConflict) {
		t.Fatalf("cleared uncertain launch: %v", err)
	}
	in := tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "agent"}
	if _, err := s.Claim(ctx, ticket.ID, in); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("unrelated agent stole reservation: %v", err)
	}
	in.DispatchID = d.ID
	if _, err := s.Claim(ctx, ticket.ID, in); err != nil {
		t.Fatal(err)
	}
	// The claim moved the dispatched ticket into its first stage.
	if moved, err := s.Get(ctx, ticket.ID); err != nil || moved.Stage != "design" {
		t.Fatalf("claimed ticket: %+v %v", moved, err)
	}
	if _, err := s.BeginDispatch(ctx, ticket.ID); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("dispatched claimed ticket: %v", err)
	}
	if err := s.Delete(ctx, ticket.ID); err != nil {
		t.Fatal(err)
	}
}
