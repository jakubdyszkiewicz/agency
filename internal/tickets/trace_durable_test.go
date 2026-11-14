package tickets_test

import (
	"awf/internal/github"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"awf/internal/agentstate"
	"awf/internal/tickets"
	"awf/internal/tracing"
	"awf/internal/workflow"
)

// tracedFixture is the two-agent workflow of newHandoffFixture with a recorder
// set before the ticket is created, so the ticket has a trace root.
type tracedFixture struct {
	store  *tickets.Store
	rec    *tracing.Recorder
	path   string
	trace  string
	ticket tickets.Ticket
	config workflow.Config
}

func newTracedFixture(t *testing.T) *tracedFixture {
	t.Helper()
	return newTracedFixtureWith(t, nil)
}

// newTracedFixtureWith is newTracedFixture with a change to the workflow
// (stages design, implement, testing, rework) before it is applied.
func newTracedFixtureWith(t *testing.T, change func(w *workflow.Workflow)) *tracedFixture {
	t.Helper()
	ctx := context.Background()
	c := definition(t)
	c.Spec.Agents = append(c.Spec.Agents, workflow.AgentDefinition{Name: "tester", Provider: workflow.Provider{Kind: "codex", Codex: &workflow.ProviderSettings{Model: "test-model"}}, Prompt: "Independent testing instructions."})
	w := c.Spec.Workflows["feature"]
	w.Stages = append(w.Stages[:2], append([]workflow.Stage{{Name: "testing", Agent: "tester", Prompt: "Verify the submitted change."}, {Name: "rework", Agent: "developer"}}, w.Stages[2:]...)...)
	if change != nil {
		change(&w)
	}
	c.Spec.Workflows["feature"] = w
	path := filepath.Join(t.TempDir(), "traced.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	rec, tracePath := traceRecorder(t)
	s.SetTrace(rec)
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Trace me", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	return &tracedFixture{store: s, rec: rec, path: path, trace: tracePath, ticket: ticket, config: c}
}

// request runs fn inside a span that stands for an API request, parented as the
// server parents it.
func (f *tracedFixture) request(who tickets.TraceCaller, fn func(ctx context.Context)) {
	ctx := context.Background()
	parent := f.store.TraceParent(ctx, f.ticket.ID, who)
	ctx, span := f.rec.Continue(ctx, f.ticket.ID, parent, "POST /request")
	fn(ctx)
	tracing.End(span, nil)
}

func (f *tracedFixture) open() {
	f.store.OpenTicketTrace(context.Background(), f.ticket.ID, time.Now())
}

func (f *tracedFixture) claim() {
	f.request(tickets.TraceCaller{}, func(ctx context.Context) {
		if _, err := f.store.Claim(ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session", AuthSessionID: "developer-binding"}); err != nil {
			panic(err)
		}
	})
}

func (f *tracedFixture) transition(to string) tickets.Ticket {
	var out tickets.Ticket
	f.request(tickets.TraceCaller{Agent: "developer", Session: "developer-binding"}, func(ctx context.Context) {
		var err error
		if out, err = f.store.TransitionAsBound(ctx, f.ticket.ID, to, "developer-session", f.config.Metadata.Project, "developer", "developer-binding"); err != nil {
			panic(err)
		}
	})
	return out
}

func (f *tracedFixture) spans(t *testing.T) []tracing.Span { return traceSpans(t, f.rec, f.ticket.ID) }

func children(spans []tracing.Span, parent tracing.Span) []tracing.Span {
	var out []tracing.Span
	for _, s := range spans {
		if s.ParentSpanID == parent.SpanID {
			out = append(out, s)
		}
	}
	return out
}

func only(t *testing.T, spans []tracing.Span, name string) tracing.Span {
	t.Helper()
	got := byName(spans, name)
	if len(got) != 1 {
		t.Fatalf("%d spans named %s", len(got), name)
	}
	return got[0]
}

func TestTraceOpenTicketTraceOnce(t *testing.T) {
	f := newTracedFixture(t)
	f.open()
	f.open()
	spans := f.spans(t)
	root := only(t, spans, "ticket")
	stage := only(t, spans, "ticket.stage")
	if root.ParentSpanID != "" || stage.ParentSpanID != root.SpanID || attrString(stage, tracing.KeyStage) != "backlog" || attrString(root, tracing.KeyTicketTitle) != "Trace me" {
		t.Fatalf("root %+v stage %+v", root, stage)
	}
	if root.EndTime != nil || stage.EndTime != nil {
		t.Fatal("root and stage must be open")
	}
	// No root for a ticket without a project, past the backlog or archived.
	plain, err := f.store.Create(context.Background(), tickets.CreateInput{Title: "No project"})
	if err != nil {
		t.Fatal(err)
	}
	f.store.OpenTicketTrace(context.Background(), plain.ID, time.Now())
	if got := traceSpans(t, f.rec, plain.ID); len(byName(got, "ticket")) != 0 {
		t.Fatalf("a ticket without a project got a root: %+v", got)
	}
}

func TestTraceTurnsStagesAndRoot(t *testing.T) {
	ctx := context.Background()
	f := newTracedFixture(t)
	f.open()
	f.claim()
	spans := f.spans(t)
	root := only(t, spans, "ticket")
	backlog := only(t, spans, "ticket.stage")
	turn := only(t, spans, "agent.turn")
	if turn.ParentSpanID != backlog.SpanID || attrString(turn, tracing.KeyTurnStart) != "claim" || attrString(turn, tracing.KeyAgentName) != "developer" ||
		attrString(turn, tracing.KeyPaseoAgent) != "developer-session" || attrString(turn, tracing.KeyPaseoHost) != "host" || attrString(turn, tracing.KeyPaseoWorkspace) != "workspace" {
		t.Fatalf("turn: %+v", turn)
	}
	if len(turn.Links) != 1 || attrOf(turn.Links[0].Attributes, tracing.KeyLinkReason) != "started_by" {
		t.Fatalf("a turn links to what started it: %+v", turn.Links)
	}
	claim := only(t, spans, "ticket.claim")
	if turn.Links[0].SpanID != claim.SpanID {
		t.Fatalf("link %s is not the claim %s", turn.Links[0].SpanID, claim.SpanID)
	}

	// The same agent keeps the ticket into design: the turn ends with the stage and a stage turn starts.
	f.transition("design")
	spans = f.spans(t)
	backlog = byName(spans, "ticket.stage")[0]
	if backlog.EndTime == nil || attrString(backlog, tracing.KeyStageEnd) != "transition" || attrString(backlog, tracing.KeyTransitionTo) != "design" {
		t.Fatalf("backlog stage: %+v", backlog)
	}
	turns := byName(spans, "agent.turn")
	if len(turns) != 2 || turns[0].EndTime == nil || attrString(turns[0], tracing.KeyTurnEnd) != "stage_ended" || turns[1].EndTime != nil || attrString(turns[1], tracing.KeyTurnStart) != "stage" {
		t.Fatalf("turns: %+v", turns)
	}
	design := byName(spans, "ticket.stage")[1]
	if design.ParentSpanID != root.SpanID || turns[1].ParentSpanID != design.SpanID || attrString(design, tracing.KeyStage) != "design" || attrString(design, tracing.KeyStageAgent) != "developer" {
		t.Fatalf("design stage %+v turn %+v", design, turns[1])
	}
	// The transition request, made by the agent, sits under its turn (the one open when it started).
	req := byName(spans, "POST /request")
	last := req[len(req)-1]
	if last.ParentSpanID != turns[0].SpanID {
		t.Fatalf("the agent's transition is under %s, want its turn %s", last.ParentSpanID, turns[0].SpanID)
	}

	f.transition("implement")
	// A move to a stage with another agent opens the stage without a turn.
	f.transition("testing")
	spans = f.spans(t)
	stages := byName(spans, "ticket.stage")
	testing3 := stages[len(stages)-1]
	if attrString(testing3, tracing.KeyStage) != "testing" || attrString(testing3, tracing.KeyStageAgent) != "tester" || testing3.EndTime != nil {
		t.Fatalf("testing stage: %+v", testing3)
	}
	if open := openSpans(byName(spans, "agent.turn")); len(open) != 0 {
		t.Fatalf("a stage handed to another agent has no turn until the delivery: %+v", open)
	}

	// Delivering the handoff opens the tester's turn, linked to the delivery. A failed then retried delivery opens one turn.
	r := &handoffRuntime{sendErr: errBoom}
	if err := f.store.DeliverHandoffs(ctx, "http://awf", r); err != nil {
		t.Fatal(err)
	}
	retryNow(t, f.path)
	r.sendErr = nil
	if err := f.store.DeliverHandoffs(ctx, "http://awf", r); err != nil {
		t.Fatal(err)
	}
	spans = f.spans(t)
	open := openSpans(byName(spans, "agent.turn"))
	if len(open) != 1 || attrString(open[0], tracing.KeyAgentName) != "tester" || attrString(open[0], tracing.KeyTurnStart) != "handoff" || attrString(open[0], tracing.KeyHandoffPurpose) != "stage" || open[0].ParentSpanID != testing3.SpanID {
		t.Fatalf("tester turn: %+v", open)
	}
	deliveries := byName(spans, "handoff.deliver")
	linked := false
	for _, d := range deliveries {
		if d.SpanID == open[0].Links[0].SpanID {
			linked = true
		}
	}
	if !linked {
		t.Fatalf("the turn does not link to a handoff.deliver span: %+v", open[0].Links)
	}
	if attrString(open[0], tracing.KeyPaseoAgent) != "tester-session" {
		t.Fatalf("turn Paseo agent: %+v", open[0])
	}

	// Archiving ends the open turn, stage and root.
	if _, err := f.store.Archive(ctx, f.ticket.ID, true); err != nil {
		t.Fatal(err)
	}
	spans = f.spans(t)
	root = only(t, spans, "ticket")
	if root.EndTime == nil || attrString(root, tracing.KeyTicketEnd) != "archived" || len(openSpans(byName(spans, "ticket.stage"))) != 0 || len(openSpans(byName(spans, "agent.turn"))) != 0 {
		t.Fatalf("archive left spans open: %+v", spans)
	}
	tester := byName(spans, "agent.turn")[3]
	if attrString(tester, tracing.KeyTurnEnd) != "archived" {
		t.Fatalf("tester turn: %+v", tester)
	}
}

func TestTraceTicketDoneEndsRoot(t *testing.T) {
	f := newTracedFixture(t)
	f.open()
	f.claim()
	for _, stage := range []string{"design", "implement"} {
		f.transition(stage)
	}
	f.transition("testing")
	r := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(context.Background(), "http://awf", r); err != nil {
		t.Fatal(err)
	}
	// An admin moves the ticket on: no agent restriction applies.
	if _, err := f.store.TransitionAs(context.Background(), f.ticket.ID, "rework", ""); err != nil {
		t.Fatal(err)
	}
	spans := f.spans(t)
	if attrString(byName(spans, "agent.turn")[3], tracing.KeyTurnEnd) != "stage_ended" {
		t.Fatalf("turns: %+v", byName(spans, "agent.turn"))
	}
	if err := f.store.DeliverHandoffs(context.Background(), "http://awf", r); err != nil {
		t.Fatal(err)
	}
	last := byName(f.spans(t), "agent.turn")[4]
	if last.EndTime != nil || attrString(last, tracing.KeyAgentName) != "developer" || attrString(last, tracing.KeyTurnStart) != "handoff" {
		t.Fatalf("developer's turn in rework: %+v", last)
	}
	if _, err := f.store.TransitionAs(context.Background(), f.ticket.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	spans = f.spans(t)
	root := only(t, spans, "ticket")
	if root.EndTime == nil || attrString(root, tracing.KeyTicketEnd) != "done" || root.Status != "ok" {
		t.Fatalf("root: %+v", root)
	}
	stages := byName(spans, "ticket.stage")
	lastStage := stages[len(stages)-1]
	if attrString(lastStage, tracing.KeyStage) != "rework" || attrString(lastStage, tracing.KeyStageEnd) != "done" || attrString(lastStage, tracing.KeyTransitionTo) != "done" {
		t.Fatalf("last stage: %+v", lastStage)
	}
	for _, s := range stages {
		if attrString(s, tracing.KeyStage) == "done" {
			t.Fatal("no stage span for done")
		}
	}
	if len(openSpans(byName(spans, "agent.turn"))) != 0 {
		t.Fatal("turns open after done")
	}
	if got := attrString(byName(spans, "agent.turn")[4], tracing.KeyTurnEnd); got != "done" {
		t.Fatalf("turn end reason %q, want done", got)
	}
	// After the root ended, a request hangs under it.
	parent := f.store.TraceParent(context.Background(), f.ticket.ID, tickets.TraceCaller{})
	if sc, ok := tracing.ParseTraceparent(parent); !ok || sc.SpanID().String() != root.SpanID {
		t.Fatalf("parent after done: %q", parent)
	}
}

func TestTraceClaimReplacementEndsTurnReplaced(t *testing.T) {
	f := newTracedFixture(t)
	f.open()
	f.claim()
	f.request(tickets.TraceCaller{}, func(ctx context.Context) {
		if _, err := f.store.Claim(ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "other-session", AuthSessionID: "other-binding", Handoff: true}); err != nil {
			panic(err)
		}
	})
	turns := byName(f.spans(t), "agent.turn")
	if len(turns) != 2 || attrString(turns[0], tracing.KeyTurnEnd) != "replaced" || turns[1].EndTime != nil || attrString(turns[1], tracing.KeyTurnStart) != "claim" {
		t.Fatalf("turns: %+v", turns)
	}
}

func TestTraceParentRules(t *testing.T) {
	ctx := context.Background()
	f := newTracedFixture(t)
	if got := f.store.TraceParent(ctx, f.ticket.ID, tickets.TraceCaller{}); got != "" {
		t.Fatalf("a ticket without a root has no parent: %q", got)
	}
	f.open()
	f.claim()
	spans := f.spans(t)
	stage, turn := only(t, spans, "ticket.stage"), only(t, spans, "agent.turn")
	parentOf := func(who tickets.TraceCaller) string {
		sc, ok := tracing.ParseTraceparent(f.store.TraceParent(ctx, f.ticket.ID, who))
		if !ok {
			return ""
		}
		return sc.SpanID().String()
	}
	if got := parentOf(tickets.TraceCaller{Agent: "developer", Session: "developer-binding"}); got != turn.SpanID {
		t.Fatalf("agent request: %s want turn %s", got, turn.SpanID)
	}
	if got := parentOf(tickets.TraceCaller{Agent: "developer", Session: "old-binding"}); got != stage.SpanID {
		t.Fatalf("stale session: %s want stage %s", got, stage.SpanID)
	}
	if got := parentOf(tickets.TraceCaller{Agent: "reviewer", Session: "developer-binding"}); got != stage.SpanID {
		t.Fatalf("other agent: %s want stage %s", got, stage.SpanID)
	}
	if got := parentOf(tickets.TraceCaller{}); got != stage.SpanID {
		t.Fatalf("admin or lead: %s want stage %s", got, stage.SpanID)
	}
}

func TestTraceAgentStatesAreEventsOnTheTurn(t *testing.T) {
	ctx := context.Background()
	f := newTracedFixture(t)
	f.open()
	f.claim()
	now := time.Now()
	f.store.RecordAgentStates(ctx, []agentstate.Change{
		{HostID: "host", Observation: agentstate.Observation{AgentID: "developer-session", State: agentstate.Running, ObservedAt: now}},
		{HostID: "host", Previous: &agentstate.Observation{AgentID: "developer-session", State: agentstate.Running}, Observation: agentstate.Observation{AgentID: "developer-session", State: agentstate.Idle, ObservedAt: now.Add(time.Second)}},
		{HostID: "host", Observation: agentstate.Observation{AgentID: "a-lead-session", State: agentstate.Idle}},
	})
	spans := f.spans(t)
	if len(byName(spans, "agent.state")) != 0 {
		t.Fatal("agent state must not be a span on a ticket with a root")
	}
	turn := only(t, spans, "agent.turn")
	if len(turn.Events) != 2 || turn.Events[0].Name != "agent.state" || attrOf(turn.Events[1].Attributes, "awf.agent.state") != "idle" || attrOf(turn.Events[1].Attributes, "awf.agent.previous_state") != "running" {
		t.Fatalf("events: %+v", turn.Events)
	}
	// A session without an open turn on a ticket with a root is not recorded.
	f.store.RecordAgentStates(ctx, []agentstate.Change{{HostID: "host", Observation: agentstate.Observation{AgentID: "unknown-session", State: agentstate.Idle}}})
	if len(byName(f.spans(t), "agent.state")) != 0 {
		t.Fatal("recorded an unknown session")
	}
	// Events survive the end of the turn.
	f.transition("design")
	turn = byName(f.spans(t), "agent.turn")[0]
	if turn.EndTime == nil || len(turn.Events) != 2 {
		t.Fatalf("ended turn lost events: %+v", turn)
	}
}

func TestTraceAgentStateOnTicketWithoutRootKeepsRootSpan(t *testing.T) {
	f := newTracedFixture(t)
	// Claimed without a root: dispatched before one trace per ticket.
	if _, err := f.store.Claim(context.Background(), f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session"}); err != nil {
		t.Fatal(err)
	}
	f.store.RecordAgentStates(context.Background(), []agentstate.Change{{HostID: "host", Observation: agentstate.Observation{AgentID: "developer-session", State: agentstate.Running}}})
	spans := f.spans(t)
	if len(byName(spans, "agent.state")) != 1 || len(byName(spans, "agent.turn")) != 0 {
		t.Fatalf("spans: %+v", spans)
	}
}

func openSpans(spans []tracing.Span) []tracing.Span {
	var out []tracing.Span
	for _, s := range spans {
		if s.EndTime == nil {
			out = append(out, s)
		}
	}
	return out
}

func attrOf(attrs []tracing.Attr, key string) string {
	for _, a := range attrs {
		if a.Key == key {
			return a.String()
		}
	}
	return ""
}

// A restart publishes what the stopped process had queued but not written.
func TestTraceRestartRepairsDurableSpans(t *testing.T) {
	f := newTracedFixture(t)
	f.open()
	f.claim()
	f.transition("design")
	if err := f.rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	before := f.spans(t)
	stage, turn := byName(before, "ticket.stage")[1], byName(before, "agent.turn")[1]
	f.store.Close()
	f.rec.Close(context.Background())

	// The trace file lost the stage change: reopen with a copy that never saw it.
	raw, err := sql.Open("sqlite", f.trace)
	if err != nil {
		t.Fatal(err)
	}
	// The new stage and turn were never written; the old turn and stage never ended.
	if _, err := raw.Exec(`DELETE FROM spans WHERE span_id IN (?, ?)`, stage.SpanID, turn.SpanID); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE spans SET end_time = NULL, status = 'unset' WHERE name IN ('ticket.stage', 'agent.turn') AND span_id NOT IN (?, ?)`, stage.SpanID, turn.SpanID); err != nil {
		t.Fatal(err)
	}
	// A running durable span whose row does not exist.
	orphan := tracing.NewTicketTrace(f.ticket.ID, "agent.turn", time.Now())
	rec, err := tracing.Open(f.trace)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()
	rec.Publish(orphan)
	rec.Close(context.Background())

	s, err := tickets.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rec, err = tracing.Open(f.trace)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close(context.Background())
	s.SetTrace(rec)
	after := traceSpans(t, rec, f.ticket.ID)
	root := only(t, after, "ticket")
	if root.EndTime != nil {
		t.Fatalf("the root must stay open across a restart: %+v", root)
	}
	for _, s := range byName(after, "ticket.stage") {
		if s.SpanID == stage.SpanID && s.EndTime != nil {
			t.Fatalf("open stage ended: %+v", s)
		}
		if s.SpanID != stage.SpanID && (s.EndTime == nil || attrString(s, tracing.KeyStageEnd) != "transition") {
			t.Fatalf("ended stage was not repaired with its end: %+v", s)
		}
	}
	turns := byName(after, "agent.turn")
	var openTurns int
	for _, tr := range turns {
		switch {
		case tr.SpanID == orphan.SpanID:
			if tr.EndTime == nil || tr.Status != "error" || attrOf(tr.Attributes, tracing.KeyInterrupted) != "true" {
				t.Fatalf("a running span without a row must be interrupted: %+v", tr)
			}
		case tr.SpanID == turn.SpanID:
			openTurns++
			if tr.EndTime != nil {
				t.Fatalf("open turn ended: %+v", tr)
			}
		default:
			if tr.EndTime == nil || attrString(tr, tracing.KeyTurnEnd) != "stage_ended" {
				t.Fatalf("ended turn was not repaired: %+v", tr)
			}
		}
	}
	if openTurns != 1 {
		t.Fatalf("open turns %d", openTurns)
	}
	// After the restart the transitions that end them run in the new process.
	if _, err := s.TransitionAsBound(context.Background(), f.ticket.ID, "implement", "developer-session", f.config.Metadata.Project, "developer", "developer-binding"); err != nil {
		t.Fatal(err)
	}
	after = traceSpans(t, rec, f.ticket.ID)
	for _, tr := range byName(after, "agent.turn") {
		if tr.SpanID == turn.SpanID && (tr.EndTime == nil || attrString(tr, tracing.KeyTurnEnd) != "stage_ended") {
			t.Fatalf("the turn did not end after the restart: %+v", tr)
		}
	}
}

func TestTraceDeleteRemovesDurableRows(t *testing.T) {
	f := newTracedFixture(t)
	f.open()
	if err := f.store.Delete(context.Background(), f.ticket.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.spans(t); len(got) != 0 {
		t.Fatalf("spans after delete: %+v", got)
	}
	raw, _ := sql.Open("sqlite", f.path)
	defer raw.Close()
	var n int
	raw.QueryRow(`SELECT count(*) FROM ticket_trace_spans`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d durable rows left", n)
	}
}

func TestTraceDurableFailureDoesNotFailOperations(t *testing.T) {
	f := newTracedFixture(t)
	raw, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER broken BEFORE INSERT ON ticket_trace_spans BEGIN SELECT RAISE(ABORT, 'broken'); END`); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.claim()
	f.transition("design")
	if _, err := f.store.Archive(context.Background(), f.ticket.ID, true); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationRefusesNewerDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "future.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, _ := sql.Open("sqlite", path)
	raw.Exec(`PRAGMA user_version = 21`)
	raw.Close()
	if _, err := tickets.Open(path); err == nil {
		t.Fatal("a version 21 database must be refused")
	}
}

type boomError struct{}

func (boomError) Error() string { return "Paseo is unavailable" }

var errBoom error = boomError{}

func newTracedPRFixture(t *testing.T) (*prFixture, *tracing.Recorder) {
	t.Helper()
	rec, _ := traceRecorder(t)
	f := newPRFixtureSetup(t, prDefinition(t, 3), nil, func(s *tickets.Store) { s.SetTrace(rec) })
	return f, rec
}

func TestTracePullRequestPollsOnlyRecordWhatMatters(t *testing.T) {
	f, rec := newTracedPRFixture(t)
	f.open()
	f.start()
	polls := func() []tracing.Span { return byName(traceSpans(t, rec, f.id), "pull_request.poll") }

	// Routine polls are not recorded.
	f.poll()
	f.sql(`UPDATE pull_requests SET next_poll_at = NULL`)
	f.poll()
	if got := polls(); len(got) != 0 {
		t.Fatalf("routine polls were recorded: %+v", got)
	}

	// A failing check is something AWF acts on: a round opens under the developer's turn.
	f.edit(func(o *github.Observation) { o.Checks = []github.Check{failedCheck("unit", "12")} })
	f.poll()
	spans := traceSpans(t, rec, f.id)
	got := byName(spans, "pull_request.poll")
	if len(got) != 1 {
		t.Fatalf("polls: %+v", got)
	}
	poll := got[0]
	if attrString(poll, "awf.pull_request.outcome") != "round_opened" {
		t.Fatalf("outcome: %+v", poll.Attributes)
	}
	var turn tracing.Span
	for _, tr := range byName(spans, "agent.turn") {
		if tr.EndTime == nil {
			turn = tr
		}
	}
	if turn.SpanID == "" || attrString(turn, tracing.KeyStage) != "pull-request" || poll.ParentSpanID != turn.SpanID {
		t.Fatalf("poll %s is not under the developer's open pull-request turn %+v", poll.ParentSpanID, turn)
	}
	var events []string
	for _, e := range poll.Events {
		events = append(events, e.Name+":"+attrOf(e.Attributes, "awf.pull_request.item.label"))
	}
	if len(events) != 2 || events[0] != "pull_request.item:K1" || events[1] != "pull_request.round_opened:" {
		t.Fatalf("events: %v", events)
	}
	if q := byName(spans, "handoff.queue"); len(q) == 0 || q[len(q)-1].ParentSpanID != poll.SpanID {
		t.Fatalf("the round's wake-up is not under the poll: %+v", q)
	}

	// The wake-up delivery adds a turn.wake event to the same turn, and starts no turn.
	f.deliver()
	spans = traceSpans(t, rec, f.id)
	var woke int
	for _, tr := range byName(spans, "agent.turn") {
		if tr.SpanID == turn.SpanID {
			for _, e := range tr.Events {
				if e.Name == "turn.wake" && attrOf(e.Attributes, tracing.KeyHandoffPurpose) == "pull_request" {
					woke++
				}
			}
		}
	}
	if woke != 1 || len(openSpans(byName(spans, "agent.turn"))) != 1 {
		t.Fatalf("wake events %d, open turns %d", woke, len(openSpans(byName(spans, "agent.turn"))))
	}

	// The merge is recorded and ends the stage with reason merged.
	merged := time.Now().Add(-time.Minute)
	f.edit(func(o *github.Observation) {
		o.State, o.Merged, o.MergedAt, o.MergedBy, o.MergeCommit = "MERGED", true, &merged, "alice", "m000000000000000000000000000000000000000"
		o.Checks = []github.Check{{Name: "unit", Status: "completed", Conclusion: "success", RunID: "12"}}
	})
	f.sql(`UPDATE pull_requests SET next_poll_at = NULL`)
	f.poll()
	spans = traceSpans(t, rec, f.id)
	var mergePoll tracing.Span
	for _, p := range byName(spans, "pull_request.poll") {
		if attrString(p, "awf.pull_request.outcome") == "merged" {
			mergePoll = p
		}
	}
	if mergePoll.SpanID == "" || len(mergePoll.Events) == 0 || mergePoll.Events[len(mergePoll.Events)-1].Name != "pull_request.merged" {
		t.Fatalf("merge poll: %+v", mergePoll)
	}
	var prStage tracing.Span
	for _, s := range byName(spans, "ticket.stage") {
		if attrString(s, tracing.KeyStage) == "pull-request" {
			prStage = s
		}
	}
	if prStage.EndTime == nil || attrString(prStage, tracing.KeyStageEnd) != "merged" || attrString(prStage, tracing.KeyTransitionTo) != "testing" {
		t.Fatalf("pull-request stage: %+v", prStage)
	}
	if turn := byName(spans, "agent.turn"); attrString(turn[len(turn)-2], tracing.KeyTurnEnd) != "stage_ended" {
		t.Fatalf("turns: %+v", turn)
	}
}

func TestTraceFailedPollIsRecordedUnderTheTurn(t *testing.T) {
	f, rec := newTracedPRFixture(t)
	f.open()
	f.start()
	f.host.errs[7] = errors.New("gh: rate limited")
	f.poll()
	spans := traceSpans(t, rec, f.id)
	polls := byName(spans, "pull_request.poll")
	var turn tracing.Span
	for _, tr := range byName(spans, "agent.turn") {
		if tr.EndTime == nil {
			turn = tr
		}
	}
	if len(polls) != 1 || polls[0].Status != "error" || polls[0].ParentSpanID != turn.SpanID {
		t.Fatalf("polls %+v turn %+v", polls, turn)
	}
}

func TestTraceMessageWakesTheTurnWithoutStartingOne(t *testing.T) {
	ctx := context.Background()
	f := newTracedFixture(t)
	f.open()
	f.claim()
	f.transition("design")
	f.request(tickets.TraceCaller{}, func(ctx context.Context) {
		if _, err := f.store.SendMessage(ctx, f.ticket.ID, tickets.Caller{Role: tickets.RoleAdmin, Subject: "admin/alice"}, "Mind the changelog.", false); err != nil {
			panic(err)
		}
	})
	if err := f.store.DeliverHandoffs(ctx, "http://awf", &handoffRuntime{}); err != nil {
		t.Fatal(err)
	}
	spans := f.spans(t)
	open := openSpans(byName(spans, "agent.turn"))
	if len(open) != 1 {
		t.Fatalf("a message must not start a turn: %+v", open)
	}
	var wake []tracing.Event
	for _, e := range open[0].Events {
		if e.Name == "turn.wake" {
			wake = append(wake, e)
		}
	}
	if len(wake) != 1 || attrOf(wake[0].Attributes, tracing.KeyHandoffPurpose) != "message" {
		t.Fatalf("events: %+v", open[0].Events)
	}
	// The admin's request is under the stage, not the agent's turn.
	stage := byName(spans, "ticket.stage")[1]
	var req tracing.Span
	for _, s := range byName(spans, "POST /request") {
		req = s
	}
	if req.ParentSpanID != stage.SpanID {
		t.Fatalf("admin request under %s, want stage %s", req.ParentSpanID, stage.SpanID)
	}
}

// A delivery that keeps failing the same way is recorded for its first ten
// attempts and afterwards only when its outcome or error changes.
func TestTraceRepeatedDeliveryFailuresAreDeferred(t *testing.T) {
	ctx := context.Background()
	f := newTracedFixture(t)
	f.open()
	f.claim()
	f.request(tickets.TraceCaller{}, func(ctx context.Context) {
		if _, err := f.store.SendMessage(ctx, f.ticket.ID, tickets.Caller{Role: tickets.RoleAdmin, Subject: "admin/alice"}, "Hello.", false); err != nil {
			panic(err)
		}
	})
	r := &handoffRuntime{sendErr: errBoom}
	for i := 0; i < 14; i++ {
		if err := f.store.DeliverHandoffs(ctx, "http://awf", r); err != nil {
			t.Fatal(err)
		}
		retryNow(t, f.path)
	}
	queue := only(t, f.spans(t), "handoff.queue")
	deliveries := byName(f.spans(t), "handoff.deliver")
	if len(deliveries) != 10 {
		t.Fatalf("%d delivery spans, want the first ten", len(deliveries))
	}
	for _, d := range deliveries {
		if d.ParentSpanID != queue.SpanID {
			t.Fatalf("delivery is not under the queue span: %+v", d)
		}
	}
	// A different error is recorded again, under the same producer, with its attempt number.
	r.sendErr = errors.New("Paseo is down for maintenance")
	if err := f.store.DeliverHandoffs(ctx, "http://awf", r); err != nil {
		t.Fatal(err)
	}
	deliveries = byName(f.spans(t), "handoff.deliver")
	if len(deliveries) != 11 {
		t.Fatalf("%d delivery spans after the error changed", len(deliveries))
	}
	var changed tracing.Span
	for _, d := range deliveries {
		if attrOf(d.Attributes, tracing.KeyDeliveryAttempt) == "15" {
			changed = d
		}
	}
	if changed.SpanID == "" || changed.ParentSpanID != queue.SpanID || changed.StatusMessage != "Paseo is down for maintenance" || changed.TraceID != queue.TraceID {
		t.Fatalf("changed attempt: %+v", changed)
	}
	for _, d := range deliveries {
		for _, a := range d.Attributes {
			if a.Key == tracing.KeyPrevError || a.Key == tracing.KeyDeferred {
				t.Fatalf("internal attribute stored: %+v", d.Attributes)
			}
		}
	}
}

// The store has one connection: the reminder pass must not read the ticket's
// trace rows while it holds its transaction.
func TestTraceReminderUnderTheTurnDoesNotDeadlock(t *testing.T) {
	f, rec := newTracedPRFixture(t)
	idle := observeDeveloper(agentstate.Idle, time.Now().Add(-time.Hour))
	f.store.SetAgentObserver(idle)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.poll()
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the reminder pass hangs with tracing enabled")
	}
	spans := traceSpans(t, rec, f.id)
	remind := byName(spans, "pull_request.remind")
	if len(remind) != 1 {
		t.Fatalf("remind spans: %d", len(remind))
	}
	var turn tracing.Span
	for _, tr := range byName(spans, "agent.turn") {
		if tr.EndTime == nil {
			turn = tr
		}
	}
	if remind[0].ParentSpanID != turn.SpanID {
		t.Fatalf("the reminder is under %s, want the developer's open turn %s", remind[0].ParentSpanID, turn.SpanID)
	}
	f.deliver()
	if len(f.rt.messages) != 1 {
		t.Fatalf("messages %d", len(f.rt.messages))
	}
	// The reminder's delivery wakes the same turn.
	var woke bool
	for _, tr := range byName(traceSpans(t, rec, f.id), "agent.turn") {
		if tr.SpanID == turn.SpanID {
			for _, e := range tr.Events {
				if e.Name == "turn.wake" && attrOf(e.Attributes, tracing.KeyHandoffPurpose) == "pull_request_open" {
					woke = true
				}
			}
		}
	}
	if !woke {
		t.Fatal("no turn.wake event for the reminder")
	}
}
