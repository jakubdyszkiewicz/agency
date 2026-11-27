package tickets_test

import (
	"context"
	"testing"
	"time"

	"agency/internal/github"
	"agency/internal/tickets"
	"agency/internal/tracing"
	"agency/internal/workflow"
)

// Ticket 43: a turn ends when its agent hands the work to a human, a
// ticket.wait span shows the wait under the stage, and the next wake-up starts
// a new turn. A dispatched ticket works in its first stage, not in backlog.

const (
	keyWaitFor    = "agency.wait.for"
	keyWaitEnd    = "agency.wait.end_reason"
	keyWakeReason = "agency.turn.wake_reason"
)

func lastNamed(spans []tracing.Span, name string) tracing.Span {
	got := byName(spans, name)
	if len(got) == 0 {
		return tracing.Span{}
	}
	return got[len(got)-1]
}

func stageSpan(spans []tracing.Span, stage string) tracing.Span {
	var out tracing.Span
	for _, s := range byName(spans, "ticket.stage") {
		if attrString(s, tracing.KeyStage) == stage {
			out = s
		}
	}
	return out
}

func openWaits(spans []tracing.Span) []tracing.Span { return openSpans(byName(spans, "ticket.wait")) }

// expectWaiting checks that the agent's last turn ended with reason and that
// one ticket.wait for waitingFor is open under the stage.
func expectWaiting(t *testing.T, spans []tracing.Span, stage, reason, waitingFor string) tracing.Span {
	t.Helper()
	if open := openSpans(byName(spans, "agent.turn")); len(open) != 0 {
		t.Fatalf("a turn stays open while the ticket waits for a human: %+v", open)
	}
	turn := lastNamed(spans, "agent.turn")
	if turn.EndTime == nil || attrString(turn, tracing.KeyTurnEnd) != reason {
		t.Fatalf("turn end reason %q, want %q: %+v", attrString(turn, tracing.KeyTurnEnd), reason, turn)
	}
	waits := openWaits(spans)
	if len(waits) != 1 {
		t.Fatalf("%d open ticket.wait spans, want 1: %+v", len(waits), byName(spans, "ticket.wait"))
	}
	st := stageSpan(spans, stage)
	if waits[0].ParentSpanID != st.SpanID || attrString(waits[0], keyWaitFor) != waitingFor || attrString(waits[0], tracing.KeyStage) != stage {
		t.Fatalf("wait %+v is not a %s wait under stage %s %s", waits[0], waitingFor, stage, st.SpanID)
	}
	if waits[0].StartTime < *turn.EndTime {
		t.Fatalf("the wait starts before the turn ends: %+v %+v", waits[0], turn)
	}
	return waits[0]
}

// expectWokenTurn checks that wait ended with endReason and that a new turn of
// agent started as a wake-up with wakeReason under the stage.
func expectWokenTurn(t *testing.T, spans []tracing.Span, wait tracing.Span, endReason, stage, agent, wakeReason string) tracing.Span {
	t.Helper()
	var ended tracing.Span
	for _, w := range byName(spans, "ticket.wait") {
		if w.SpanID == wait.SpanID {
			ended = w
		}
	}
	if ended.EndTime == nil || attrString(ended, keyWaitEnd) != endReason {
		t.Fatalf("wait end reason %q, want %q: %+v", attrString(ended, keyWaitEnd), endReason, ended)
	}
	open := openSpans(byName(spans, "agent.turn"))
	if len(open) != 1 {
		t.Fatalf("a wake-up after a human hand-off starts a new turn: open turns %+v", open)
	}
	turn := open[0]
	if attrString(turn, tracing.KeyTurnStart) != "wakeup" || attrString(turn, keyWakeReason) != wakeReason || attrString(turn, tracing.KeyAgentName) != agent ||
		turn.ParentSpanID != stageSpan(spans, stage).SpanID {
		t.Fatalf("woken turn %+v, want start=wakeup reason=%s agent=%s under %s", turn, wakeReason, agent, stage)
	}
	return turn
}

func TestTraceDispatchedTicketWorksInItsFirstStage(t *testing.T) {
	ctx := context.Background()
	f := newTracedFixture(t)
	f.open()
	d, err := f.store.BeginDispatchWithBase(ctx, f.ticket.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.UpdateDispatch(ctx, f.ticket.ID, d.ID, "launching", ""); err != nil {
		t.Fatal(err)
	}
	var claimed tickets.Ticket
	f.request(tickets.TraceCaller{}, func(ctx context.Context) {
		if claimed, err = f.store.Claim(ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session", AuthSessionID: d.ID, DispatchID: d.ID}); err != nil {
			t.Fatal(err)
		}
	})
	// The dispatched agent starts in the workflow's first stage, with its instructions.
	if claimed.Stage != "design" || len(claimed.NextStages) != 1 || claimed.NextStages[0] != "implement" {
		t.Fatalf("a dispatched ticket stays in %s (next %v); want design", claimed.Stage, claimed.NextStages)
	}
	if current, err := f.store.Get(ctx, f.ticket.ID); err != nil || current.Stage != "design" {
		t.Fatalf("stored stage: %+v %v", current, err)
	}
	spans := f.spans(t)
	backlog := stageSpan(spans, "backlog")
	if backlog.EndTime == nil || attrString(backlog, tracing.KeyStageEnd) != "dispatched" || attrString(backlog, tracing.KeyTransitionTo) != "design" {
		t.Fatalf("the backlog stage ends at dispatch: %+v", backlog)
	}
	design := stageSpan(spans, "design")
	turns := byName(spans, "agent.turn")
	if design.SpanID == "" || design.EndTime != nil || len(turns) != 1 {
		t.Fatalf("design stage %+v, turns %+v", design, turns)
	}
	if turns[0].ParentSpanID != design.SpanID || attrString(turns[0], tracing.KeyTurnStart) != "dispatch" || turns[0].EndTime != nil {
		t.Fatalf("the first turn is not the dispatch turn under the first stage: %+v", turns[0])
	}
	// An agent that still follows the old instruction asks for the first stage: a no-op.
	var moved tickets.Ticket
	f.request(tickets.TraceCaller{Agent: "developer", Session: d.ID}, func(ctx context.Context) {
		if moved, err = f.store.TransitionAsBound(ctx, f.ticket.ID, "design", "developer-session", f.config.Metadata.Project, "developer", d.ID); err != nil {
			t.Fatal(err)
		}
	})
	if moved.Stage != "design" || len(byName(f.spans(t), "agent.turn")) != 1 {
		t.Fatalf("a request for the current stage changed the ticket: %+v", moved)
	}
}

func TestTracePullRequestWaitEndsTheTurnUntilAWakeUp(t *testing.T) {
	f, rec := newTracedPRFixture(t)
	spans := func() []tracing.Span { return traceSpans(t, rec, f.id) }
	f.open()
	f.start()
	// The agent yields with waiting_for_pull_request: its turn ends and the ticket waits.
	wait := expectWaiting(t, spans(), "pull-request", "waiting_for_pull_request", "pull_request")

	// CI fails: the poll that opens the round hangs under the wait, and the wake-up starts a new turn.
	f.edit(func(o *github.Observation) { o.Checks = []github.Check{failedCheck("unit", "12")} })
	f.poll()
	poll := lastNamed(spans(), "pull_request.poll")
	if poll.ParentSpanID != wait.SpanID {
		t.Fatalf("the poll that opened the round is under %s, want the wait %s", poll.ParentSpanID, wait.SpanID)
	}
	f.deliver()
	turn := expectWokenTurn(t, spans(), wait, "wakeup", "pull-request", "developer", "pull_request_check_failed")
	if attrString(turn, tracing.KeyHandoffPurpose) != "pull_request" {
		t.Fatalf("woken turn: %+v", turn)
	}

	// The agent fixes CI and submits the round: the turn ends and the ticket waits again.
	f.git.snap.Head = prHead2
	f.edit(func(o *github.Observation) {
		o.HeadOID, o.ChecksHead = prHead2, prHead2
		o.Checks = []github.Check{{Name: "unit", Status: "in_progress"}}
	})
	if result, err := f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" {
		t.Fatalf("round submission: %+v %v", result, err)
	}
	wait = expectWaiting(t, spans(), "pull-request", "waiting_for_pull_request", "pull_request")

	// A message from the admin wakes the agent into a new turn too.
	if _, err := f.store.SendMessage(f.ctx, f.id, tickets.Caller{Role: tickets.RoleAdmin, Subject: "admin/alice"}, "Mind the changelog.", false); err != nil {
		t.Fatal(err)
	}
	f.deliver()
	expectWokenTurn(t, spans(), wait, "wakeup", "pull-request", "developer", "message")
	// Nothing to submit: the agent yields again.
	if result, err := f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" {
		t.Fatalf("request without a round: %+v %v", result, err)
	}
	wait = expectWaiting(t, spans(), "pull-request", "waiting_for_pull_request", "pull_request")

	// The merge ends the wait with the stage.
	merged := time.Now().Add(-time.Minute)
	f.edit(func(o *github.Observation) {
		o.State, o.Merged, o.MergedAt, o.MergedBy, o.MergeCommit = "MERGED", true, &merged, "alice", "m000000000000000000000000000000000000000"
		o.Checks = []github.Check{{Name: "unit", Status: "completed", Conclusion: "success", RunID: "12"}}
	})
	f.sql(`UPDATE pull_requests SET next_poll_at = NULL`)
	f.poll()
	all := spans()
	if len(openWaits(all)) != 0 {
		t.Fatalf("the merge left a wait open: %+v", openWaits(all))
	}
	for _, w := range byName(all, "ticket.wait") {
		if w.SpanID == wait.SpanID && attrString(w, keyWaitEnd) != "merged" {
			t.Fatalf("last wait: %+v", w)
		}
	}
	if st := stageSpan(all, "pull-request"); st.EndTime == nil || attrString(st, tracing.KeyStageEnd) != "merged" {
		t.Fatalf("pull-request stage: %+v", st)
	}
}

func TestTraceHumanGateWaitEndsTheTurnUntilTheApprovalWakeUp(t *testing.T) {
	ctx := context.Background()
	f := newTracedFixtureWith(t, func(w *workflow.Workflow) {
		w.Stages[1].Verification = workflow.Verification{Gates: []workflow.Gate{{Name: "acceptance"}}}
	})
	f.open()
	f.claim()
	f.transition("design")
	f.transition("implement")
	var err error
	f.request(tickets.TraceCaller{Agent: "developer", Session: "developer-binding"}, func(ctx context.Context) {
		_, err = f.store.TransitionAsBound(ctx, f.ticket.ID, "testing", "developer-session", f.config.Metadata.Project, "developer", "developer-binding")
	})
	if failure, ok := err.(*tickets.VerificationFailure); !ok || failure.Result.Status != "waiting_for_human" {
		t.Fatalf("want waiting_for_human: %v", err)
	}
	wait := expectWaiting(t, f.spans(t), "implement", "waiting_for_human", "approval")

	// The admin's decision ends the wait; the approval wake-up starts a new turn.
	current, err := f.store.Get(ctx, f.ticket.ID)
	if err != nil || len(current.HumanGates) == 0 {
		t.Fatalf("gates: %+v %v", current, err)
	}
	f.request(tickets.TraceCaller{}, func(ctx context.Context) {
		if _, err := f.store.Accept(ctx, f.ticket.ID, current.HumanGates[0].ID); err != nil {
			t.Fatal(err)
		}
	})
	spans := f.spans(t)
	for _, w := range byName(spans, "ticket.wait") {
		if w.SpanID == wait.SpanID && (w.EndTime == nil || attrString(w, keyWaitEnd) != "approved") {
			t.Fatalf("the gate decision ends the wait: %+v", w)
		}
	}
	if err := f.store.DeliverApprovalNotifications(ctx, func(context.Context, tickets.Agent, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	expectWokenTurn(t, f.spans(t), wait, "approved", "implement", "developer", "approval")
	// The retried transition passes: the woken turn ends with the stage.
	f.transition("testing")
	if turn := lastNamed(f.spans(t), "agent.turn"); attrString(turn, tracing.KeyTurnEnd) != "stage_ended" {
		t.Fatalf("woken turn after the move: %+v", turn)
	}
}

func TestTraceEscalatedReviewWaitsForTheAdminDecision(t *testing.T) {
	rec, _ := traceRecorder(t)
	f := newReviewFixtureSetup(t, 2, false, func(s *tickets.Store) { s.SetTrace(rec) })
	escalate(f)
	spans := traceSpans(t, rec, f.ticket.ID)
	wait := expectWaiting(t, spans, "design", "waiting_for_review_decision", "review_decision")
	if turn := lastNamed(spans, "agent.turn"); attrString(turn, tracing.KeyAgentName) != "reviewer" {
		t.Fatalf("the reviewer's turn ends at the escalation: %+v", turn)
	}
	r := f.review()
	for n := int64(1); n <= 2; n++ {
		if _, err := f.store.DecideFinding(f.ctx, f.ticket.ID, r.ID, n, admin, "dismiss", ""); err != nil {
			t.Fatal(err)
		}
	}
	spans = traceSpans(t, rec, f.ticket.ID)
	for _, w := range byName(spans, "ticket.wait") {
		if w.SpanID == wait.SpanID && (w.EndTime == nil || attrString(w, keyWaitEnd) != "decided") {
			t.Fatalf("the last decision ends the wait: %+v", w)
		}
	}
	// The verdict goes to the stage agent as a review handoff, which starts its turn as before.
	f.deliver()
	open := openSpans(byName(traceSpans(t, rec, f.ticket.ID), "agent.turn"))
	if len(open) != 1 || attrString(open[0], tracing.KeyAgentName) != "developer" || attrString(open[0], tracing.KeyHandoffPurpose) != "review_result" {
		t.Fatalf("developer turn after the decision: %+v", open)
	}
}
