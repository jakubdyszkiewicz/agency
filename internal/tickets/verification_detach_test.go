package tickets_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tickets"
)

// blockingGit holds the review's Git snapshot until the test releases it. Like
// the Paseo terminal it stands in for, it gives up when its context ends.
type blockingGit struct {
	inner   *fakeGit
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (g *blockingGit) Snapshot(ctx context.Context, a tickets.Agent, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	g.once.Do(func() { close(g.started) })
	select {
	case <-g.release:
		return g.inner.Snapshot(ctx, a, req)
	case <-ctx.Done():
		return agentruntime.GitSnapshot{}, ctx.Err()
	}
}

// settledAttempt waits until the ticket's latest transition attempt is no
// longer running and returns it.
func settledAttempt(t *testing.T, s *tickets.Store, id int64) tickets.VerificationResult {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		all, err := s.Verifications(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if len(all) > 0 && all[len(all)-1].Status != "running" {
			return all[len(all)-1]
		}
		if time.Now().After(deadline) {
			t.Fatalf("the transition attempt is still running: %+v", all)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The client of `agency ticket transition` (an agent's shell tool with a timeout)
// may disconnect while verification runs. Verification must not depend on the
// request: it runs to completion and its outcome is applied as usual.
func TestVerificationOutlivesTheRequest(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	f.submit(f.open(head1))
	if r := f.review(); r.Status != tickets.ReviewApproved {
		t.Fatalf("not approved: %+v", r)
	}
	// With the review approved on head1, the attempt only inspects Git and passes.
	g := &blockingGit{inner: f.git, started: make(chan struct{}), release: make(chan struct{})}
	f.store.UseGitInspector(g)
	request, disconnect := context.WithCancel(f.ctx)
	defer disconnect()
	returned := make(chan error, 1)
	go func() {
		_, err := f.store.TransitionAs(request, f.ticket.ID, "", "developer-session")
		returned <- err
	}()
	select {
	case <-g.started:
	case <-time.After(10 * time.Second):
		t.Fatal("verification did not start")
	}
	disconnect()
	close(g.release)
	select {
	case err := <-returned:
		t.Logf("the transition request returned: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the transition request did not return")
	}

	attempt := settledAttempt(t, f.store, f.ticket.ID)
	if attempt.Status != "passed" || attempt.Commit != head1 {
		t.Fatalf("a client disconnect must not fail the verification: status %q, error %q", attempt.Status, attempt.Error)
	}
	ticket, err := f.store.Get(f.ctx, f.ticket.ID)
	if err != nil || ticket.Stage != "implement" {
		t.Fatalf("the passed attempt must advance the ticket: %+v %v", ticket, err)
	}
}

// An attempt that was running when the server stopped (crash, restart or a
// shutdown that cut verification off) has no process left to finish it. It
// must not stay running: that blocks the ticket's transitions, archive, gate
// acceptance and the project's apply forever.
func TestRestartFinishesInterruptedAttempt(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	started := time.Now().UTC().Add(-time.Minute)
	raw, err := json.Marshal(map[string]any{"id": "interrupted", "ticket_id": f.ticket.ID, "from": f.ticket.Stage, "to": "implement", "status": "running", "workflow_digest": "", "definition": map[string]any{}, "checks": []any{}, "started_at": started})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES ('interrupted', ?, 'running', ?, ?)`, f.ticket.ID, string(raw), started.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}

	restarted, err := tickets.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	restarted.UseGitInspector(f.git)
	all, err := restarted.Verifications(f.ctx, f.ticket.ID)
	if err != nil || len(all) != 1 {
		t.Fatalf("history: %+v %v", all, err)
	}
	if all[0].Status != "failed" || all[0].Error == "" || all[0].FinishedAt == nil {
		t.Fatalf("an attempt interrupted by a restart must be finished as failed with a reason: %+v", all[0])
	}
	if _, err := restarted.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session"); errors.Is(err, tickets.ErrVerificationBusy) {
		t.Fatalf("the interrupted attempt still blocks the ticket: %v", err)
	}
}

// The agent whose CLI was killed repeats the transition and gets the running
// attempt's result instead of a conflict; other actors still get a conflict.
func TestRepeatedTransitionAttachesToRunningAttempt(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	f.submit(f.open(head1))
	if r := f.review(); r.Status != tickets.ReviewApproved {
		t.Fatalf("not approved: %+v", r)
	}
	g := &blockingGit{inner: f.git, started: make(chan struct{}), release: make(chan struct{})}
	f.store.UseGitInspector(g)
	request, disconnect := context.WithCancel(f.ctx)
	defer disconnect()
	go func() { _, _ = f.store.TransitionAs(request, f.ticket.ID, "", "developer-session") }()
	select {
	case <-g.started:
	case <-time.After(10 * time.Second):
		t.Fatal("verification did not start")
	}
	disconnect()
	if _, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "other-session"); !errors.Is(err, tickets.ErrVerificationBusy) {
		t.Fatalf("another actor must get a conflict: %v", err)
	}
	time.AfterFunc(100*time.Millisecond, func() { close(g.release) })
	ticket, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	if err != nil || ticket.Stage != "implement" {
		t.Fatalf("the repeated request must return the attempt's result: %+v %v", ticket, err)
	}
}
