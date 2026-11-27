package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agency/internal/agentstate"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

type handoffRuntime struct {
	creates            int
	found              string
	createErr, sendErr error
	jobs               []tickets.HandoffJob
	messages           []string
	onSend             func(tickets.Agent)
}

func (r *handoffRuntime) Find(context.Context, tickets.HandoffJob) (string, error) {
	return r.found, nil
}
func (r *handoffRuntime) Create(_ context.Context, j tickets.HandoffJob) (string, error) {
	r.creates++
	if r.createErr != nil {
		return "", r.createErr
	}
	return "tester-session", nil
}
func (r *handoffRuntime) Send(_ context.Context, j tickets.HandoffJob, a tickets.Agent, m string) error {
	if r.onSend != nil {
		r.onSend(a)
	}
	r.jobs = append(r.jobs, j)
	r.messages = append(r.messages, m)
	return r.sendErr
}

type handoffFixture struct {
	store  *tickets.Store
	path   string
	ticket tickets.Ticket
	config workflow.Config
}

func newHandoffFixture(t *testing.T, gate bool) handoffFixture {
	t.Helper()
	ctx := context.Background()
	c := definition(t)
	c.Spec.Agents = append(c.Spec.Agents, workflow.AgentDefinition{Name: "tester", Provider: workflow.Provider{Kind: "codex", Codex: &workflow.ProviderSettings{Model: "test-model"}}, Prompt: "Independent testing instructions."})
	w := c.Spec.Workflows["feature"]
	w.Stages = append(w.Stages[:2], append([]workflow.Stage{{Name: "testing", Agent: "tester", Prompt: "Verify the submitted change."}, {Name: "rework", Agent: "developer"}}, w.Stages[2:]...)...)
	if gate {
		w.Stages[1].Verification.Gates = []workflow.Gate{{Name: "ready-for-tester"}}
	}
	c.Spec.Workflows["feature"] = w
	path := filepath.Join(t.TempDir(), "handoff.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Two agents", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	ticket, err = s.Claim(ctx, ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session", AuthSessionID: "developer-binding"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"design", "implement"} {
		ticket, err = s.TransitionAs(ctx, ticket.ID, stage, "developer-session")
		if err != nil {
			t.Fatal(err)
		}
		if ticket.NextAction != "" {
			t.Fatalf("same agent must continue: %+v", ticket)
		}
	}
	return handoffFixture{s, path, ticket, c}
}
func retryNow(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE agent_handoffs SET next_attempt_at='2000-01-01T00:00:00Z',lease_until='2000-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
}
func TestAutomaticHandoffCreatesThenResumesNamedSession(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	moved, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session")
	if err != nil {
		t.Fatal(err)
	}
	if moved.NextAction != "yield" || moved.Prompt != "" || len(moved.NextStages) != 0 || moved.Handoff == nil || moved.Handoff.ToAgent != "tester" {
		t.Fatalf("outgoing response leaks next stage work: %+v", moved)
	}
	r := &handoffRuntime{onSend: func(a tickets.Agent) {
		current, err := f.store.Get(ctx, f.ticket.ID)
		if err != nil || current.Agent.AgentID != a.AgentID || current.Agent.Name != "tester" || !strings.Contains(current.Prompt, "Independent testing") {
			t.Fatalf("task sent before assignment committed: %+v %v", current, err)
		}
	}}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost:8080", r); err != nil {
		t.Fatal(err)
	}
	if r.creates != 1 || len(r.messages) != 1 || !strings.Contains(r.messages[0], "Verify the submitted change.") {
		t.Fatalf("missing target prompt: %+v", r)
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "sent" || current.Agent.AgentID != "tester-session" || len(current.Agents) != 2 {
		t.Fatalf("handoff: %+v %v", current, err)
	}
	if _, err := f.store.AuthAgent(ctx, f.ticket.ID, f.config.Metadata.Project, "developer", "developer-binding"); err == nil {
		t.Fatal("inactive developer token authorized")
	}
	if id, err := f.store.AuthAgent(ctx, f.ticket.ID, f.config.Metadata.Project, "tester", moved.Handoff.ID); err != nil || id != "tester-session" {
		t.Fatalf("tester binding: %s %v", id, err)
	}
	if _, err := f.store.TransitionAs(ctx, f.ticket.ID, "implement", "developer-session"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("old session retained authority: %v", err)
	}
	back, err := f.store.TransitionAs(ctx, f.ticket.ID, "rework", "tester-session")
	if err != nil || back.NextAction != "yield" {
		t.Fatalf("return handoff: %+v %v", back, err)
	}
	r.onSend = nil
	if err := f.store.DeliverHandoffs(ctx, "http://localhost:8080", r); err != nil {
		t.Fatal(err)
	}
	current, err = f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Agent.AgentID != "developer-session" || r.creates != 1 {
		t.Fatalf("developer session was not reused: %+v %v creates=%d", current, err, r.creates)
	}
	if _, err := f.store.AuthAgent(ctx, f.ticket.ID, f.config.Metadata.Project, "tester", moved.Handoff.ID); err == nil {
		t.Fatal("inactive tester token authorized")
	}
	if id, err := f.store.AuthAgent(ctx, f.ticket.ID, f.config.Metadata.Project, "developer", "developer-binding"); err != nil || id != "developer-session" {
		t.Fatalf("reactivated developer binding: %s %v", id, err)
	}
}
func TestGateMustPassBeforeAgentHandoff(t *testing.T) {
	f := newHandoffFixture(t, true)
	ctx := context.Background()
	_, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session")
	var failure *tickets.VerificationFailure
	if !errors.As(err, &failure) || failure.Result.Status != "waiting_for_human" {
		t.Fatal(err)
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff != nil || current.Agent.Name != "developer" {
		t.Fatalf("handoff before gate: %+v %v", current, err)
	}
	if _, err := f.store.Accept(ctx, current.ID, current.HumanGates[0].ID); err != nil {
		t.Fatal(err)
	}
	moved, err := f.store.TransitionAs(ctx, current.ID, "testing", "developer-session")
	if err != nil || moved.NextAction != "yield" || moved.Handoff == nil {
		t.Fatalf("verified handoff not queued: %+v %v", moved, err)
	}
}
func TestHandoffRestartRetriesSendWithoutCreatingAnotherSession(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{sendErr: errors.New("connection lost after send")}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	f.store.Close()
	reopened, err := tickets.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	retryNow(t, f.path)
	r.sendErr = nil
	if err := reopened.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err := reopened.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "sent" || r.creates != 1 || len(r.messages) != 2 {
		t.Fatalf("restart duplicated create/lost delivery: %+v %v %+v", current, err, r)
	}
}
func TestUncertainLaunchIsReconciledAndNeverDuplicated(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{createErr: errors.New("lost create response")}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		retryNow(t, f.path)
		if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
			t.Fatal(err)
		}
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || r.creates != 1 || current.Handoff.Status != "failed" || current.Handoff.Attempts != 3 {
		t.Fatalf("unbounded/duplicate launch: %+v %v %+v", current, err, r)
	}
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r.found = "recovered-tester"
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err = f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Agent.AgentID != "recovered-tester" || r.creates != 1 {
		t.Fatalf("reconciliation failed: %+v %v", current, err)
	}
}
func TestOperatorRetryRelaunchesAfterFailedCreate(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{createErr: errors.New("connection refused")}
	for range 3 {
		retryNow(t, f.path)
		if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
			t.Fatal(err)
		}
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "failed" || r.creates != 1 {
		t.Fatalf("failed create was not held: %+v %v %+v", current, err, r)
	}
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r.createErr = nil
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err = f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "sent" || current.Agent.AgentID != "tester-session" || r.creates != 2 {
		t.Fatalf("operator retry did not relaunch: %+v %v %+v", current, err, r)
	}
}

// A delivery interrupted because the server stops does not count as an
// attempt, so a restart never finds the handoff failed for it.
func TestShutdownDuringDeliveryDoesNotUseUpAnAttempt(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{sendErr: errors.New("connection reset")}
	for range 2 {
		retryNow(t, f.path)
		if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
			t.Fatal(err)
		}
	}
	stopping, stop := context.WithCancel(ctx)
	r.onSend = func(tickets.Agent) { stop() }
	r.sendErr = context.Canceled
	retryNow(t, f.path)
	if err := f.store.DeliverHandoffs(stopping, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "pending" || current.Handoff.Attempts != 2 {
		t.Fatalf("an interrupted delivery counted as a failed attempt: %+v %v", current.Handoff, err)
	}
}

// Queued messages waiting for busy recipients do not hold back later
// deliveries, however many there are.
func TestQueuedDeliveriesToBusyAgentsDoNotBlockOthers(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		_, err = db.Exec(`INSERT INTO agent_handoffs(id,ticket_id,from_agent,to_agent,stage,stage_version,workflow_digest,source_agent,agent_id,purpose,behavior,next_attempt_at,created_at)
 VALUES(?,?,'lead','developer','implement','','','{}','busy-agent','message','queue','2000-01-01T00:00:00Z','2000-01-01T00:00:00Z')`, fmt.Sprintf("queued-%d", i), f.ticket.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	f.store.SetAgentObserver(func(id string) (agentstate.Observation, bool) {
		return agentstate.Observation{AgentID: id, State: agentstate.Running}, id == "busy-agent"
	})
	r := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff == nil || current.Handoff.Status != "sent" || r.creates != 1 {
		t.Fatalf("the stage handoff waited behind queued messages: %+v %v", current.Handoff, err)
	}
}

func TestStaleHandoffDoesNotWakeAnAgent(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	c := f.config
	c.Spec.Agents[1].Prompt = "Changed criteria"
	if _, err := f.store.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "canceled" || r.creates != 0 || len(r.messages) != 0 {
		t.Fatalf("stale job executed: %+v %v", current, err)
	}
}

type blockingHandoff struct {
	handoffRuntime
	started, release chan struct{}
}

func (r *blockingHandoff) Create(ctx context.Context, j tickets.HandoffJob) (string, error) {
	close(r.started)
	select {
	case <-r.release:
		return "tester-session", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func TestHandoffLeaseExcludesConcurrentDispatchers(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r := &blockingHandoff{started: make(chan struct{}), release: make(chan struct{})}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-r.started:
	case <-time.After(3 * time.Second):
		t.Fatal("handoff did not start")
	}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Claim(ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "intruder", Handoff: true}); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("handoff overwritten during launch: %v", err)
	}
	close(r.release)
	wg.Wait()
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Attempts != 1 || current.Handoff.Status != "sent" {
		t.Fatal(fmt.Sprint(current.Handoff, err))
	}
}

func TestHandoffDoesNotCheckSavedWorkspace(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO ticket_agents(ticket_id,name,runtime,host_id,workspace_id,agent_id,claimed_at,released_at)
 VALUES(?, 'tester','paseo','host','other-workspace','old-tester',?,?)`, f.ticket.ID, time.Now().UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
		t.Fatal(err)
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "sent" || current.Agent.AgentID != "old-tester" || r.creates != 0 {
		t.Fatalf("saved session was not resumed: %+v %v", current, err)
	}
}

func TestHandoffRejectsSavedAgentOnAnotherHost(t *testing.T) {
	f := newHandoffFixture(t, false)
	ctx := context.Background()
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO ticket_agents(ticket_id,name,runtime,host_id,workspace_id,agent_id,claimed_at,released_at)
 VALUES(?, 'tester','paseo','other-host','workspace','old-tester',?,?)`, f.ticket.ID, time.Now().UTC().Format(time.RFC3339Nano), time.Now().UTC().Format(time.RFC3339Nano))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Transition(ctx, f.ticket.ID, "testing"); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{}
	for range 3 {
		retryNow(t, f.path)
		if err := f.store.DeliverHandoffs(ctx, "http://localhost", r); err != nil {
			t.Fatal(err)
		}
	}
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || current.Handoff.Status != "failed" || !strings.Contains(current.Handoff.Error, "different Paseo host") || current.Agent.AgentID != "developer-session" || r.creates != 0 {
		t.Fatalf("cross-host session was activated: %+v %v", current, err)
	}
	retried, err := f.store.Transition(ctx, f.ticket.ID, "")
	if err != nil || retried.Stage != "testing" || retried.Handoff == nil || retried.Handoff.Status != "pending" {
		t.Fatalf("retry advanced stage or failed to queue handoff: %+v %v", retried, err)
	}
}
