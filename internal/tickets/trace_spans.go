package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"agency/internal/agentstate"
	"agency/internal/tracing"
	"agency/internal/workflow"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// Durable spans. From dispatch on, a ticket has one trace: a `ticket` root, a
// `ticket.stage` span per stage visit and an `agent.turn` span per agent turn.
// They stay open for minutes to hours, so they are rows of ticket_trace_spans
// changed in the transaction that changes the ticket, and published to the
// trace file after that transaction commits. See docs/design/ticket-trace-design.md.

const (
	spanKindTicket = "ticket"
	spanKindStage  = "stage"
	spanKindTurn   = "turn"
	spanKindWait   = "wait"
)

// Turn start reasons and end reasons.
const (
	turnStartDispatch = "dispatch"
	turnStartClaim    = "claim"
	turnStartHandoff  = "handoff"
	turnStartStage    = "stage"
	turnStartWakeup   = "wakeup"

	turnEndHandedOn   = "handed_on"
	turnEndReplaced   = "replaced"
	turnEndStageEnded = "stage_ended"

	// A turn ends with one of these when its agent hands the work to a human.
	turnEndWaitingForPullRequest    = "waiting_for_pull_request"
	turnEndWaitingForHuman          = "waiting_for_human"
	turnEndWaitingForReviewDecision = "waiting_for_review_decision"
)

// What a ticket.wait span waits for (agency.wait.for).
const (
	waitForPullRequest    = "pull_request"
	waitForApproval       = "approval"
	waitForReviewDecision = "review_decision"
)

// spanLog collects the durable span changes of one transaction.
type spanLog struct {
	mu    sync.Mutex
	spans []tracing.DurableSpan
}

type spanLogKey struct{}

// add records the latest state of a span; a span changed twice in one
// transaction is published once, in its first position.
func (l *spanLog) add(d tracing.DurableSpan) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.spans {
		if l.spans[i].SpanID == d.SpanID {
			l.spans[i] = d
			return
		}
	}
	l.spans = append(l.spans, d)
}

func (l *spanLog) take() []tracing.DurableSpan {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.spans
	l.spans = nil
	return out
}

func spanLogOf(ctx context.Context) *spanLog {
	l, _ := ctx.Value(spanLogKey{}).(*spanLog)
	return l
}

// spanScope returns a context in which durable span changes are written and
// collected for publishing after the transaction commits. A store without a
// recorder writes no durable span rows, so the context is returned unchanged.
func (s *Store) spanScope(ctx context.Context) context.Context {
	if s.trace == nil {
		return ctx
	}
	return context.WithValue(ctx, spanLogKey{}, &spanLog{})
}

// commit commits tx and publishes the durable span changes made in it. A
// transaction that does not commit publishes nothing.
func (s *Store) commit(ctx context.Context, tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return err
	}
	if l := spanLogOf(ctx); l != nil {
		s.trace.Publish(l.take()...)
	}
	return nil
}

// traceRow is a durable span as stored in ticket_trace_spans.
type traceRow struct {
	tracing.DurableSpan
	Kind, Stage, AgentName, AgentID, AuthSession string
}

func (r traceRow) open() bool { return r.EndTime == nil }

const traceRowColumns = `span_id, ticket_id, kind, trace_id, parent_span_id, name, stage, agent_name, agent_id, auth_session_id, start_time, end_time, attributes, links`

func scanTraceRow(row interface{ Scan(...any) error }) (traceRow, error) {
	var r traceRow
	var end sql.NullInt64
	var attrs, links string
	if err := row.Scan(&r.SpanID, &r.TicketID, &r.Kind, &r.TraceID, &r.ParentSpanID, &r.Name, &r.Stage, &r.AgentName, &r.AgentID, &r.AuthSession, &r.StartTime, &end, &attrs, &links); err != nil {
		return r, err
	}
	if end.Valid {
		v := end.Int64
		r.EndTime = &v
	}
	_ = json.Unmarshal([]byte(attrs), &r.Attributes)
	_ = json.Unmarshal([]byte(links), &r.Links)
	return r, nil
}

func jsonOrEmpty(v any) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return "[]"
	}
	return string(b)
}

// traceFailed logs a durable span statement that failed. Recording never fails
// the ticket operation, so the trace just misses that change.
func traceFailed(what string, err error) {
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("record ticket trace", "change", what, "error", err)
	}
}

// ticketSpans reads the ticket's root, open stage and open turn rows. root is
// the ticket's root, ended or not; stage and turn are the most recently
// started open rows.
func ticketSpans(ctx context.Context, db dbq, ticketID int64) (*traceRow, *traceRow, *traceRow, error) {
	var root *traceRow
	var stage *traceRow
	var turn *traceRow
	var err error
	rows, err := db.QueryContext(ctx, `SELECT `+traceRowColumns+` FROM ticket_trace_spans WHERE ticket_id = ? AND (end_time IS NULL OR kind = 'ticket') ORDER BY start_time, rowid`, ticketID)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, scanErr := scanTraceRow(rows)
		if scanErr != nil {
			return nil, nil, nil, scanErr
		}
		switch {
		case r.Kind == spanKindTicket:
			root = &r
		case r.Kind == spanKindStage && r.open():
			stage = &r
		case r.Kind == spanKindTurn && r.open():
			turn = &r
		}
	}
	return root, stage, turn, rows.Err()
}

func insertTraceRow(ctx context.Context, db dbq, log *spanLog, r traceRow) {
	_, err := db.ExecContext(ctx, `INSERT INTO ticket_trace_spans (`+traceRowColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.SpanID, r.TicketID, r.Kind, r.TraceID, r.ParentSpanID, r.Name, r.Stage, r.AgentName, r.AgentID, r.AuthSession, r.StartTime, r.EndTime, jsonOrEmpty(r.Attributes), jsonOrEmpty(r.Links))
	if err != nil {
		traceFailed("open "+r.Name, err)
		return
	}
	log.add(r.DurableSpan)
}

// endTraceRow ends an open row, with its end reason as an attribute.
func endTraceRow(ctx context.Context, db dbq, log *spanLog, r *traceRow, now time.Time, kv ...attribute.KeyValue) {
	if r == nil || !r.open() {
		return
	}
	d := r.Ended(now, kv...)
	_, err := db.ExecContext(ctx, `UPDATE ticket_trace_spans SET end_time = ?, attributes = ? WHERE span_id = ? AND end_time IS NULL`, *d.EndTime, jsonOrEmpty(d.Attributes), d.SpanID)
	if err != nil {
		traceFailed("end "+r.Name, err)
		return
	}
	r.DurableSpan = d
	log.add(d)
}

// OpenTicketTrace opens the ticket's trace: a root and its first stage, if the
// ticket is in the backlog with a project, not archived, and has no root yet.
// arrival is the start of the request that dispatches or claims the ticket.
func (s *Store) OpenTicketTrace(ctx context.Context, id int64, arrival time.Time) {
	if s.trace == nil {
		return
	}
	ctx = s.spanScope(ctx)
	if err := s.openTicketTrace(ctx, id, arrival); err != nil {
		traceFailed("open ticket trace", err)
	}
}

func (s *Store) openTicketTrace(ctx context.Context, id int64, arrival time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return nil // a request for a missing ticket fails by itself
	}
	if t.Stage != "backlog" || t.ArchivedAt != nil || t.Project == "" {
		return nil
	}
	root, _, _, err := ticketSpans(ctx, tx, id)
	if err != nil || root != nil {
		return err
	}
	var stageAgent string
	if c, err := projectConfig(ctx, tx, t.Project); err == nil {
		stageAgent = assignedAgentName(t, c)
	}
	log := spanLogOf(ctx)
	rootSpan := tracing.NewTicketTrace(id, "ticket", arrival,
		attribute.String(tracing.KeyTicketTitle, t.Title), attribute.String(tracing.KeyProject, t.Project), attribute.String(tracing.KeyWorkflow, t.Workflow))
	insertTraceRow(ctx, tx, log, traceRow{DurableSpan: rootSpan, Kind: spanKindTicket})
	insertTraceRow(ctx, tx, log, newStageRow(rootSpan, "backlog", stageAgent, arrival))
	return s.commit(ctx, tx)
}

func newStageRow(root tracing.DurableSpan, stage, agent string, start time.Time) traceRow {
	kv := []attribute.KeyValue{attribute.String(tracing.KeyStage, stage)}
	if agent != "" {
		kv = append(kv, attribute.String(tracing.KeyStageAgent, agent))
	}
	return traceRow{DurableSpan: root.Child("ticket.stage", start, kv...), Kind: spanKindStage, Stage: stage}
}

// traceTurnEnd ends the ticket's open turn.
func traceTurnEnd(ctx context.Context, db dbq, ticketID int64, reason string, now time.Time) {
	log := spanLogOf(ctx)
	if log == nil {
		return
	}
	_, _, turn, err := ticketSpans(ctx, db, ticketID)
	if err != nil {
		traceFailed("end turn", err)
		return
	}
	endTraceRow(ctx, db, log, turn, now, attribute.String(tracing.KeyTurnEnd, reason))
}

// traceStageChange ends the open turn and stage of a ticket that moved from
// one stage to another and, unless the ticket reached a terminal stage, opens
// the next stage. A terminal stage ends the root. reason is why the stage
// ended: transition, or merged.
func traceStageChange(ctx context.Context, db dbq, t Ticket, c workflow.Config, to, reason string, now time.Time) {
	log := spanLogOf(ctx)
	if log == nil {
		return
	}
	root, stage, turn, err := ticketSpans(ctx, db, t.ID)
	if err != nil {
		traceFailed("stage change", err)
		return
	}
	if root == nil {
		return
	}
	done := enteredDone(c, t, to)
	turnReason, stageReason := turnEndStageEnded, reason
	if done {
		turnReason, stageReason = "done", "done"
	}
	endTraceRow(ctx, db, log, turn, now, attribute.String(tracing.KeyTurnEnd, turnReason))
	endOpenWait(ctx, db, log, t.ID, stageReason, now)
	endTraceRow(ctx, db, log, stage, now, attribute.String(tracing.KeyStageEnd, stageReason), attribute.String(tracing.KeyTransitionTo, to))
	if !root.open() {
		return
	}
	if done {
		endTraceRow(ctx, db, log, root, now, attribute.String(tracing.KeyTicketEnd, "done"))
		return
	}
	insertTraceRow(ctx, db, log, newStageRow(root.DurableSpan, to, assignedAgentName(Ticket{Workflow: t.Workflow, Stage: to}, c), now))
}

// traceStageTurn starts the `stage` turn of a ticket that moved into a stage
// its current agent keeps: the stage names the same agent or none, so no stage
// handoff is queued. Call it after queueHandoff, with t in the new stage.
func traceStageTurn(ctx context.Context, db dbq, t Ticket, c workflow.Config) {
	if spanLogOf(ctx) == nil || t.Agent == nil || enteredDone(c, t, t.Stage) {
		return
	}
	if _, _, queued := stageHandoffRecipient(t, c); queued {
		return
	}
	traceTurnStart(ctx, db, turnStart{Ticket: t.ID, Agent: *t.Agent, Session: agentSessionOf(ctx, db, t.ID, t.Agent.AgentID), Reason: turnStartStage, StartedBy: tracing.SpanContext(ctx)})
}

// turnStart describes the start of an agent turn.
type turnStart struct {
	Ticket    int64
	Agent     Agent
	Session   string
	Reason    string
	HandoffID string
	Purpose   string
	// WakeReason is why Agency woke the agent, for a wakeup turn.
	WakeReason string
	StartedBy  trace.SpanContext
}

// traceTurnStart opens a turn under the open stage and ends the open turn of
// another session as replaced. started tells whether it opened a turn now: a
// handoff to the session that already has the open turn of the stage visit
// starts nothing.
func traceTurnStart(ctx context.Context, db dbq, in turnStart) bool {
	log := spanLogOf(ctx)
	if log == nil {
		return false
	}
	root, stage, turn, err := ticketSpans(ctx, db, in.Ticket)
	if err != nil {
		traceFailed("start turn", err)
		return false
	}
	if root == nil || stage == nil {
		return false
	}
	now := time.Now()
	wait, err := openWait(ctx, db, in.Ticket)
	if err != nil {
		traceFailed("start turn", err)
		return false
	}
	if in.Reason == turnStartWakeup {
		// A wake-up starts a turn only for a ticket nobody is working on. An
		// escalated review's wait belongs to the admin's decision, not to the
		// stage agent.
		if turn != nil || (wait != nil && waitFor(wait) == waitForReviewDecision) {
			return false
		}
	}
	if turn != nil {
		if turn.AgentID == in.Agent.AgentID && turn.ParentSpanID == stage.SpanID && in.Reason == turnStartHandoff {
			return false
		}
		endTraceRow(ctx, db, log, turn, now, attribute.String(tracing.KeyTurnEnd, turnEndReplaced))
	}
	endTraceRow(ctx, db, log, wait, now, attribute.String(tracing.KeyWaitEnd, "wakeup"))
	kv := []attribute.KeyValue{attribute.String(tracing.KeyStage, stage.Stage), attribute.String(tracing.KeyTurnStart, in.Reason)}
	if in.WakeReason != "" {
		kv = append(kv, attribute.String(tracing.KeyTurnWake, in.WakeReason))
	}
	if in.Agent.Name != "" {
		kv = append(kv, attribute.String(tracing.KeyAgentName, in.Agent.Name))
	}
	kv = append(kv, tracing.PaseoAgent(in.Agent.HostID, in.Agent.WorkspaceID, in.Agent.AgentID)...)
	if in.HandoffID != "" {
		kv = append(kv, attribute.String(tracing.KeyHandoffID, in.HandoffID), attribute.String(tracing.KeyHandoffPurpose, in.Purpose))
	}
	d := stage.Child("agent.turn", now, kv...)
	d = d.LinkTo(in.StartedBy, attribute.String(tracing.KeyLinkReason, "started_by"))
	insertTraceRow(ctx, db, log, traceRow{DurableSpan: d, Kind: spanKindTurn, Stage: stage.Stage, AgentName: in.Agent.Name, AgentID: in.Agent.AgentID, AuthSession: in.Session})
	return true
}

// traceArchive ends the ticket's open turn, stage and root.
func traceArchive(ctx context.Context, db dbq, ticketID int64, now time.Time) {
	log := spanLogOf(ctx)
	if log == nil {
		return
	}
	root, stage, turn, err := ticketSpans(ctx, db, ticketID)
	if err != nil {
		traceFailed("archive", err)
		return
	}
	endTraceRow(ctx, db, log, turn, now, attribute.String(tracing.KeyTurnEnd, "archived"))
	endOpenWait(ctx, db, log, ticketID, "archived", now)
	endTraceRow(ctx, db, log, stage, now, attribute.String(tracing.KeyStageEnd, "archived"))
	endTraceRow(ctx, db, log, root, now, attribute.String(tracing.KeyTicketEnd, "archived"))
}

// openTurn returns the open turn of an agent session on a ticket.
func (s *Store) openTurn(ctx context.Context, ticketID int64, agentID string) (traceRow, bool) {
	if s.trace == nil || agentID == "" {
		return traceRow{}, false
	}
	r, err := scanTraceRow(s.db.QueryRowContext(ctx, `SELECT `+traceRowColumns+` FROM ticket_trace_spans WHERE ticket_id = ? AND kind = 'turn' AND agent_id = ? AND end_time IS NULL ORDER BY start_time DESC, rowid DESC LIMIT 1`, ticketID, agentID))
	return r, err == nil
}

// traceWake adds a turn.wake event to the open turn of the agent that a
// delivery woke, if it has one.
func (s *Store) traceWake(ctx context.Context, ticketID int64, agentID string, kv ...attribute.KeyValue) {
	turn, ok := s.openTurn(ctx, ticketID, agentID)
	if !ok {
		return
	}
	s.trace.AddEvent(ticketID, turn.TraceID, turn.SpanID, tracing.Event{Name: "turn.wake", Time: time.Now().UnixNano(), Attributes: attrsOf(kv)})
}

func attrsOf(kv []attribute.KeyValue) []tracing.Attr {
	return tracing.Attrs(kv)
}

// TraceCaller identifies the caller of an API request for parenting its span.
type TraceCaller struct {
	// Agent and Session are set for a ticket agent: its name and the session
	// its token names. Background work for an agent sets only Agent.
	Agent, Session string
}

// TraceParent returns the W3C traceparent a request's span hangs under: the
// caller's open turn, else the open wait, else the open stage, else the root. It is empty for a
// ticket without a root.
func (s *Store) TraceParent(ctx context.Context, ticketID int64, who TraceCaller) string {
	if s.trace == nil {
		return ""
	}
	return traceParent(ctx, s.db, ticketID, who)
}

// traceParent is TraceParent on a given connection or transaction: the store
// has one connection, so code inside a transaction must not use s.db.
func traceParent(ctx context.Context, db dbq, ticketID int64, who TraceCaller) string {
	rows, err := db.QueryContext(ctx, `SELECT `+traceRowColumns+` FROM ticket_trace_spans WHERE ticket_id = ? AND (end_time IS NULL OR kind = 'ticket') ORDER BY start_time, rowid`, ticketID)
	if err != nil {
		traceFailed("trace parent", err)
		return ""
	}
	defer rows.Close()
	var root, stage, turn, wait *traceRow
	for rows.Next() {
		r, scanErr := scanTraceRow(rows)
		if scanErr != nil {
			return ""
		}
		switch {
		case r.Kind == spanKindTicket:
			root = &r
		case r.Kind == spanKindStage && r.open():
			stage = &r
		case r.Kind == spanKindWait && r.open():
			wait = &r
		case r.Kind == spanKindTurn && r.open() && who.Agent != "" && r.AgentName == who.Agent && (who.Session == "" || r.AuthSession == who.Session):
			turn = &r
		}
	}
	switch {
	case turn != nil:
		return turn.Traceparent()
	case wait != nil:
		return wait.Traceparent()
	case stage != nil:
		return stage.Traceparent()
	case root != nil:
		return root.Traceparent()
	}
	return ""
}

// repairTraceSpans publishes the durable spans a stopped process had queued
// but not written, from the rows in the main database: open rows as running,
// spans the trace file still shows running whose row ended as ended, and
// running spans without a row as interrupted.
func (s *Store) repairTraceSpans(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT `+traceRowColumns+` FROM ticket_trace_spans WHERE end_time IS NULL`)
	if err != nil {
		return err
	}
	var open []tracing.DurableSpan
	for rows.Next() {
		r, err := scanTraceRow(rows)
		if err != nil {
			rows.Close()
			return err
		}
		open = append(open, r.DurableSpan)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	s.trace.Publish(open...)
	running, err := s.trace.RunningDurable(ctx)
	if err != nil {
		return err
	}
	var ended []tracing.DurableSpan
	var orphans []tracing.SpanRef
	for _, ref := range running {
		r, err := scanTraceRow(s.db.QueryRowContext(ctx, `SELECT `+traceRowColumns+` FROM ticket_trace_spans WHERE span_id = ?`, ref.SpanID))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			orphans = append(orphans, ref)
		case err != nil:
			return err
		case !r.open():
			ended = append(ended, r.DurableSpan)
		}
	}
	s.trace.Publish(ended...)
	s.trace.Interrupt(orphans...)
	return nil
}

// RecordAgentStates records each observed agent state change as an agent.state
// event on the open turn of that agent session. A ticket without a trace root
// that has the agent gets a zero-length agent.state root span instead, as before
// one trace per ticket. Observations of a session without an open turn on a
// ticket with a root are not recorded, and lead agents map to no ticket.
func (s *Store) RecordAgentStates(ctx context.Context, changes []agentstate.Change) {
	if !s.trace.Enabled() {
		return
	}
	for _, c := range changes {
		o := c.Observation
		if o.ObservedAt.IsZero() {
			o.ObservedAt = time.Now()
		}
		turns, err := s.db.QueryContext(ctx, `SELECT ticket_id, trace_id, span_id FROM ticket_trace_spans WHERE kind = 'turn' AND agent_id = ? AND end_time IS NULL`, o.AgentID)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("record agent state", "agent", o.AgentID, "error", err)
			}
			continue
		}
		type turnRef struct {
			ticket          int64
			traceID, spanID string
		}
		var refs []turnRef
		for turns.Next() {
			var r turnRef
			if err := turns.Scan(&r.ticket, &r.traceID, &r.spanID); err == nil {
				refs = append(refs, r)
			}
		}
		turns.Close()
		ev := agentStateEvent(c, o)
		for _, r := range refs {
			s.trace.AddEvent(r.ticket, r.traceID, r.spanID, ev)
		}
		s.recordLegacyAgentState(ctx, c, o)
	}
}

func agentStateEvent(c agentstate.Change, o agentstate.Observation) tracing.Event {
	kv := []attribute.KeyValue{
		attribute.String(tracing.KeyAgentState, string(o.State)),
		attribute.Bool(tracing.KeyAgentPermission, len(o.PendingPermissions) > 0),
	}
	if c.Previous != nil {
		kv = append(kv, attribute.String(tracing.KeyAgentPrevious, string(c.Previous.State)))
	}
	if (o.State == agentstate.Unknown || o.State == agentstate.Error || o.State == agentstate.Missing) && o.Detail != "" {
		kv = append(kv, attribute.String(tracing.KeyAgentDetail, o.Detail))
	}
	return tracing.Event{Name: "agent.state", Time: o.ObservedAt.UnixNano(), Attributes: tracing.Attrs(kv)}
}

// recordLegacyAgentState records the agent.state root span of a ticket that has
// the agent but no trace root: a ticket dispatched before one trace per ticket.
func (s *Store) recordLegacyAgentState(ctx context.Context, c agentstate.Change, o agentstate.Observation) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT a.ticket_id, a.name, a.workspace_id FROM ticket_agents a WHERE a.agent_id = ?
 AND NOT EXISTS (SELECT 1 FROM ticket_trace_spans r WHERE r.ticket_id = a.ticket_id AND r.kind = 'ticket')`, o.AgentID)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("record agent state", "agent", o.AgentID, "error", err)
		}
		return
	}
	type target struct {
		id       int64
		name, ws string
	}
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.name, &t.ws); err == nil {
			targets = append(targets, t)
		}
	}
	rows.Close()
	for _, t := range targets {
		kv := []attribute.KeyValue{
			attribute.String(tracing.KeyAgentState, string(o.State)), attribute.String(tracing.KeyAgentName, t.name),
			attribute.Bool(tracing.KeyAgentPermission, len(o.PendingPermissions) > 0),
		}
		kv = append(kv, tracing.PaseoAgent(c.HostID, t.ws, o.AgentID)...)
		if c.Previous != nil {
			kv = append(kv, attribute.String(tracing.KeyAgentPrevious, string(c.Previous.State)))
		}
		if o.State == agentstate.Unknown && o.Detail != "" {
			kv = append(kv, attribute.String(tracing.KeyAgentDetail, o.Detail))
		}
		_, span := s.trace.Root(context.Background(), t.id, "agent.state", trace.WithAttributes(kv...), trace.WithTimestamp(o.ObservedAt))
		var spanErr error
		if o.State == agentstate.Error || o.State == agentstate.Missing {
			msg := "agent state " + string(o.State)
			if o.Detail != "" {
				msg += ": " + o.Detail
			}
			spanErr = errors.New(msg)
		}
		tracing.End(span, spanErr, trace.WithTimestamp(o.ObservedAt))
	}
}

// parentWithin is TraceParent for code that holds a transaction.
func (s *Store) parentWithin(ctx context.Context, tx dbq, ticketID int64, who TraceCaller) string {
	if s.trace == nil {
		return ""
	}
	return traceParent(ctx, tx, ticketID, who)
}

func waitFor(r *traceRow) string {
	for _, a := range r.Attributes {
		if a.Key == tracing.KeyWaitFor {
			if v, ok := a.Value.(string); ok {
				return v
			}
		}
	}
	return ""
}

// openWait returns the ticket's open ticket.wait row, if any.
func openWait(ctx context.Context, db dbq, ticketID int64) (*traceRow, error) {
	r, err := scanTraceRow(db.QueryRowContext(ctx, `SELECT `+traceRowColumns+` FROM ticket_trace_spans WHERE ticket_id = ? AND kind = 'wait' AND end_time IS NULL ORDER BY start_time DESC, rowid DESC LIMIT 1`, ticketID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func endOpenWait(ctx context.Context, db dbq, log *spanLog, ticketID int64, reason string, now time.Time) {
	wait, err := openWait(ctx, db, ticketID)
	if err != nil {
		traceFailed("end wait", err)
		return
	}
	endTraceRow(ctx, db, log, wait, now, attribute.String(tracing.KeyWaitEnd, reason))
}

// traceWaitEnd ends the ticket's open wait: a gate was accepted, or the last
// finding of an escalated review was decided.
func traceWaitEnd(ctx context.Context, db dbq, ticketID int64, reason string) {
	if log := spanLogOf(ctx); log != nil {
		endOpenWait(ctx, db, log, ticketID, reason, time.Now())
	}
}

// traceHumanWait records that the work went to a human: the turn of the agent
// whose request got the waiting outcome ends with endReason (only if that agent
// holds the open turn, so an admin's request ends none), and a ticket.wait span
// opens under the stage unless the ticket already waits. actorAgentID is the
// requesting agent's session, empty for an admin.
func traceHumanWait(ctx context.Context, db dbq, ticketID int64, actorAgentID, endReason, waitingFor string, kv ...attribute.KeyValue) {
	log := spanLogOf(ctx)
	if log == nil {
		return
	}
	root, stage, turn, err := ticketSpans(ctx, db, ticketID)
	if err != nil {
		traceFailed("start wait", err)
		return
	}
	if root == nil || stage == nil {
		return
	}
	now := time.Now()
	if turn != nil && actorAgentID != "" && turn.AgentID == actorAgentID {
		endTraceRow(ctx, db, log, turn, now, attribute.String(tracing.KeyTurnEnd, endReason))
	}
	wait, err := openWait(ctx, db, ticketID)
	if err != nil {
		traceFailed("start wait", err)
		return
	}
	if wait != nil {
		return
	}
	kv = append([]attribute.KeyValue{attribute.String(tracing.KeyStage, stage.Stage), attribute.String(tracing.KeyWaitFor, waitingFor)}, kv...)
	d := stage.Child("ticket.wait", now, kv...)
	insertTraceRow(ctx, db, log, traceRow{DurableSpan: d, Kind: spanKindWait, Stage: stage.Stage})
}
