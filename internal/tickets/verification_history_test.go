package tickets_test

import (
	"context"
	"errors"
	"testing"

	"agency/internal/tickets"
)

func TestVerificationsListEveryAttemptOldestFirst(t *testing.T) {
	f := newHandoffFixture(t, true)
	ctx := context.Background()
	if _, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session"); err == nil {
		t.Fatal("gated transition must wait for a human")
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Accept(ctx, current.ID, current.HumanGates[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.TransitionAs(ctx, current.ID, "testing", "developer-session"); err != nil {
		t.Fatal(err)
	}
	history, err := f.store.Verifications(ctx, f.ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].Status != "waiting_for_human" || history[1].Status == "waiting_for_human" {
		t.Fatalf("unexpected history: %+v", history)
	}
	for _, attempt := range history {
		if attempt.From != "implement" || attempt.To != "testing" || attempt.TicketID != f.ticket.ID {
			t.Fatalf("attempt does not describe the transition: %+v", attempt)
		}
	}
	latest, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || latest.Verification == nil || latest.Verification.ID != history[1].ID {
		t.Fatalf("latest verification differs from history: %+v %v", latest.Verification, err)
	}
	if _, err := f.store.Verifications(ctx, f.ticket.ID+100); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("missing ticket: %v", err)
	}
}
