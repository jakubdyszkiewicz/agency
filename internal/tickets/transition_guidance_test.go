package tickets_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"agency/internal/tickets"
)

// wantTransitionGuidance checks the parts of the transition guidance an agent
// needs so its shell tool does not lose a long verification.
func wantTransitionGuidance(t *testing.T, text string, id string) {
	t.Helper()
	for _, want := range []string{
		"can take several minutes",
		"as a single command, not chained with other commands",
		"as a foreground command with a shell timeout long enough for the checks",
		"the checks keep running: run `agency ticket transition " + id + "` again to wait for the same attempt",
		"409 \"transition verification is already running\"",
		"wait a few minutes, then read its result under Last transition verification in `agency ticket show " + id + "`",
		// Ticket 33: an agent that cut the response off missed the next stage's instructions.
		"Read the whole response and do not truncate it",
		"the next stage's instructions",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("transition guidance is missing %q:\n%s", want, text)
		}
	}
}

func TestTransitionGuidance(t *testing.T) {
	wantTransitionGuidance(t, tickets.TransitionGuidance(7), "7")
}

func TestStageHandoffExplainsLongTransitions(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session"); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost:8080", r); err != nil {
		t.Fatal(err)
	}
	if len(r.messages) != 1 {
		t.Fatalf("handoff messages: %q", r.messages)
	}
	wantTransitionGuidance(t, r.messages[0], strconv.FormatInt(f.ticket.ID, 10))
}

func TestReviewWakeupsExplainLongTransitions(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.add(r, "blocking", "design.md", "Missing error model")
	f.submit(r)
	wantTransitionGuidance(t, f.rt.messages[len(f.rt.messages)-1], strconv.FormatInt(f.ticket.ID, 10))
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "fixed", Message: "added"}); err != nil {
		t.Fatal(err)
	}
	f.git.snap.ChangedFiles = []string{"design.md"}
	r = f.open(head2)
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, tickets.ReplyInput{Action: "resolved"}); err != nil {
		t.Fatal(err)
	}
	if r = f.submit(r); r.Status != tickets.ReviewApproved {
		t.Fatalf("not approved: %+v", r)
	}
	wantTransitionGuidance(t, f.rt.messages[len(f.rt.messages)-1], strconv.FormatInt(f.ticket.ID, 10))
}

// The 409 for a running verification tells the agent what to do.
func TestBusyTransitionExplainsWhatToDo(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	f.submit(f.open(head1))
	g := &blockingGit{inner: f.git, started: make(chan struct{}), release: make(chan struct{})}
	f.store.UseGitInspector(g)
	go func() { _, _ = f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session") }()
	select {
	case <-g.started:
	case <-time.After(10 * time.Second):
		t.Fatal("verification did not start")
	}
	defer func() { close(g.release); settledAttempt(t, f.store, f.ticket.ID) }()
	_, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "other-session")
	if !errors.Is(err, tickets.ErrVerificationBusy) || !strings.Contains(err.Error(), "transition verification is already running") || !strings.Contains(err.Error(), "wait for it to finish, then read its result with agency ticket show "+strconv.FormatInt(f.ticket.ID, 10)) {
		t.Fatalf("busy error: %v", err)
	}
}
