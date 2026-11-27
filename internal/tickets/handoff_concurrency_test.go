package tickets_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"agency/internal/tickets"
)

// gatedRuntime holds every Send until release is closed and records what is
// in flight, so tests can see which deliveries overlap.
type gatedRuntime struct {
	mu        sync.Mutex
	inFlight  map[string]int // by agent ID
	maxAgent  int            // most concurrent sends to one agent
	maxTotal  int            // most concurrent sends overall
	total     int
	sent      []string
	started   chan string
	releaseCh chan struct{}
}

func newGatedRuntime() *gatedRuntime {
	return &gatedRuntime{inFlight: map[string]int{}, started: make(chan string, 16), releaseCh: make(chan struct{})}
}

func (r *gatedRuntime) Find(context.Context, tickets.HandoffJob) (string, error) { return "", nil }
func (r *gatedRuntime) Create(context.Context, tickets.HandoffJob) (string, error) {
	return "created-session", nil
}
func (r *gatedRuntime) Send(ctx context.Context, _ tickets.HandoffJob, a tickets.Agent, m string) error {
	r.mu.Lock()
	r.inFlight[a.AgentID]++
	r.total++
	r.maxAgent = max(r.maxAgent, r.inFlight[a.AgentID])
	r.maxTotal = max(r.maxTotal, r.total)
	r.mu.Unlock()
	r.started <- m
	select {
	case <-r.releaseCh:
	case <-ctx.Done():
		return ctx.Err()
	}
	r.mu.Lock()
	r.inFlight[a.AgentID]--
	r.total--
	r.sent = append(r.sent, m)
	r.mu.Unlock()
	return nil
}

// runHandoffs runs the delivery loop until the test ends.
func runHandoffs(t *testing.T, s *tickets.Store, r tickets.HandoffExecutor) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.RunHandoffs(ctx, "http://agency", r) }()
	t.Cleanup(func() { cancel(); <-done })
}

func waitStarted(t *testing.T, r *gatedRuntime, want string) {
	t.Helper()
	select {
	case m := <-r.started:
		if !strings.Contains(m, want) {
			t.Fatalf("started %q, want a message containing %q", m, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no delivery containing %q started", want)
	}
}

func TestRunHandoffsDeliversDifferentTicketsConcurrently(t *testing.T) {
	f := newLeadFixture(t, true, true)
	other, err := f.store.Create(f.ctx, tickets.CreateInput{Title: "Add import", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Claim(f.ctx, other.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws-2", AgentID: "dev-2", AuthSessionID: "binding-2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.TransitionAs(f.ctx, other.ID, "", "dev-2"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{f.ticket.ID, other.ID} {
		if _, err := f.store.SendMessage(f.ctx, id, f.leadCaller(), "Please hurry.", true); err != nil {
			t.Fatal(err)
		}
	}
	r := newGatedRuntime()
	runHandoffs(t, f.store, r)
	// Both sends start while neither has finished.
	waitStarted(t, r, "Please hurry.")
	waitStarted(t, r, "Please hurry.")
	close(r.releaseCh)
	eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.sent) == 2
	})
	if r.maxTotal != 2 {
		t.Fatalf("deliveries did not overlap: %d at most", r.maxTotal)
	}
}

func TestRunHandoffsDeliversOneTicketsMessagesInOrder(t *testing.T) {
	f := newLeadFixture(t, true, true)
	for _, text := range []string{"First message.", "Second message."} {
		if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), text, true); err != nil {
			t.Fatal(err)
		}
	}
	r := newGatedRuntime()
	runHandoffs(t, f.store, r)
	waitStarted(t, r, "First message.")
	// The second message waits for the first, however long it takes.
	select {
	case m := <-r.started:
		t.Fatalf("second delivery started while the first was in flight: %q", m)
	case <-time.After(time.Second):
	}
	close(r.releaseCh)
	waitStarted(t, r, "Second message.")
	eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.sent) == 2
	})
	if r.maxAgent != 1 || !strings.Contains(r.sent[0], "First message.") || !strings.Contains(r.sent[1], "Second message.") {
		t.Fatalf("one agent's messages overlapped or reordered: max %d, %q", r.maxAgent, r.sent)
	}
	// The status is recorded after Send returns.
	eventually(t, func() bool {
		msgs, err := f.store.Messages(f.ctx, f.ticket.ID)
		return err == nil && len(msgs) == 2 && msgs[0].Status == tickets.MessageDelivered && msgs[1].Status == tickets.MessageDelivered
	})
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
