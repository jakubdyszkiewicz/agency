package tickets

import (
	"awf/internal/agentstate"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"awf/internal/agentruntime"
	"awf/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// SetTrace sets where the store records spans of what AWF does for tickets.
// It also drops spans of tickets that no longer exist. Without it nothing is traced.
func (s *Store) SetTrace(rec *tracing.Recorder) {
	s.trace = rec
	if !rec.Enabled() {
		return
	}
	_ = rec.KeepTickets(context.Background(), func(ids []int64) (map[int64]bool, error) {
		live := map[int64]bool{}
		for _, id := range ids {
			var n int
			err := s.db.QueryRow(`SELECT 1 FROM tickets WHERE id = ?`, id).Scan(&n)
			switch {
			case err == nil:
				live[id] = true
			case errors.Is(err, sql.ErrNoRows):
			default:
				return nil, err
			}
		}
		return live, nil
	})
}

// Tracer returns the recorder set with SetTrace; it may be nil.
func (s *Store) Tracer() *tracing.Recorder { return s.trace }

// Trace reads the spans of a ticket, archived or not.
func (s *Store) Trace(ctx context.Context, id int64, q tracing.Query) (tracing.Page, error) {
	t, err := readTicket(ctx, s.db, id)
	if err != nil {
		return tracing.Page{}, err
	}
	if err := checkProjectScope(ctx, t); err != nil {
		return tracing.Page{}, err
	}
	if !s.trace.Enabled() {
		return s.trace.Spans(ctx, id, q)
	}
	flush, cancel := context.WithTimeout(ctx, 2*1e9)
	defer cancel()
	_ = s.trace.Flush(flush)
	return s.trace.Spans(ctx, id, q)
}

// rootSpan starts a trace for a background step on a ticket.
func (s *Store) rootSpan(ctx context.Context, ticketID int64, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	return s.trace.Root(ctx, ticketID, name, opts...)
}

// continueSpan starts a span as a child of a queued row's stored traceparent.
func (s *Store) continueSpan(ctx context.Context, ticketID int64, parent, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	return s.trace.Continue(ctx, ticketID, parent, name, opts...)
}

func attrs(kv ...attribute.KeyValue) trace.SpanStartOption { return trace.WithAttributes(kv...) }

// tracedSnapshot inspects the worker's worktree inside a git.snapshot span.
func (s *Store) tracedSnapshot(ctx context.Context, t Ticket, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	ctx, span := tracing.Start(ctx, "git.snapshot", trace.WithAttributes(tracing.PaseoAgent(t.Agent.HostID, t.Agent.WorkspaceID, t.Agent.AgentID)...))
	snap, err := s.git.Snapshot(ctx, *t.Agent, req)
	if err == nil {
		span.SetAttributes(attribute.String("awf.git.head", snap.Head), attribute.Bool("awf.git.clean", snap.Clean))
	}
	tracing.End(span, err)
	return snap, err
}

// stampTraceParent stores the traceparent of the span in ctx on the row that
// res inserted. A failure only means the row's later work starts a new trace.
func stampTraceParent(ctx context.Context, db dbq, table string, res sql.Result) {
	tp := tracing.Traceparent(ctx)
	if tp == "" || res == nil {
		return
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return
	}
	rowid, err := res.LastInsertId()
	if err != nil {
		return
	}
	_, _ = db.ExecContext(ctx, `UPDATE `+table+` SET trace_parent = ? WHERE rowid = ?`, tp, rowid)
}

// stampHandoffQueue records the handoff.queue span of a queued handoff and
// stores its context on the row, so deliveries become its children.
func stampHandoffQueue(ctx context.Context, db dbq, res sql.Result, id, purpose, from, to, stage string) {
	qctx, span := tracing.Start(ctx, "handoff.queue", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(
		attribute.String(tracing.KeyHandoffID, id), attribute.String(tracing.KeyHandoffPurpose, purpose),
		attribute.String("awf.handoff.from", from), attribute.String("awf.handoff.to", to), attribute.String(tracing.KeyStage, stage)))
	stampTraceParent(qctx, db, "agent_handoffs", res)
	tracing.End(span, nil)
}

// stampLeadQueue is stampHandoffQueue for a lead notification.
func stampLeadQueue(ctx context.Context, db dbq, res sql.Result, id, kind string) {
	qctx, span := tracing.Start(ctx, "lead_notification.queue", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(
		attribute.String("awf.lead_notification.id", id), attribute.String("awf.lead_notification.kind", kind)))
	stampTraceParent(qctx, db, "lead_notifications", res)
	tracing.End(span, nil)
}

// maxChainedDeliveries is how many delivery attempts continue the trace of the
// operation that queued the work; later attempts start their own trace, linked
// to it, so work that retries forever does not make one trace grow forever.
const maxChainedDeliveries = 10

// deliverySpan starts the span of one delivery attempt of queued work.
func (s *Store) deliverySpan(ctx context.Context, ticketID int64, parent, name string, attempt int, kv ...attribute.KeyValue) (context.Context, trace.Span) {
	opts := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(kv...), trace.WithAttributes(attribute.Int(tracing.KeyDeliveryAttempt, attempt))}
	if attempt > maxChainedDeliveries {
		if sc, ok := tracing.ParseTraceparent(parent); ok {
			opts = append(opts, trace.WithLinks(trace.Link{SpanContext: sc, Attributes: []attribute.KeyValue{attribute.String(tracing.KeyLinkReason, "retry")}}))
		}
		parent = ""
	}
	return s.trace.Continue(ctx, ticketID, parent, name, opts...)
}

// endDelivery ends a delivery span with its outcome, the backoff of a retry and
// the error of an attempt that did not deliver.
func endDelivery(span trace.Span, outcome string, deliverErr error, backoff time.Duration, writeErr error) {
	span.SetAttributes(attribute.String(tracing.KeyDeliveryOutcome, outcome))
	if outcome == "retry" {
		span.SetAttributes(attribute.Int64(tracing.KeyDeliveryBackoff, backoff.Milliseconds()), attribute.String(tracing.KeyDeliveryNext, time.Now().Add(backoff).UTC().Format(time.RFC3339Nano)))
	}
	err := deliverErr
	if err == nil && writeErr != nil {
		err = writeErr
	}
	tracing.End(span, err)
}

// RecordAgentStates records each observed agent state change on the trace of
// every ticket that has the agent, released or not. Lead agents map to no
// ticket and record nothing.
func (s *Store) RecordAgentStates(ctx context.Context, changes []agentstate.Change) {
	if !s.trace.Enabled() {
		return
	}
	for _, c := range changes {
		rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT a.ticket_id, a.name, a.workspace_id FROM ticket_agents a WHERE a.agent_id = ?`, c.Observation.AgentID)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("record agent state", "agent", c.Observation.AgentID, "error", err)
			}
			continue
		}
		type target struct {
			id   int64
			name string
			ws   string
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
			o := c.Observation
			if o.ObservedAt.IsZero() {
				o.ObservedAt = time.Now()
			}
			kv := []attribute.KeyValue{
				attribute.String("awf.agent.state", string(o.State)), attribute.String(tracing.KeyAgentName, t.name),
				attribute.Bool("awf.agent.permissions_pending", len(o.PendingPermissions) > 0),
			}
			kv = append(kv, tracing.PaseoAgent(c.HostID, t.ws, o.AgentID)...)
			if c.Previous != nil {
				kv = append(kv, attribute.String("awf.agent.previous_state", string(c.Previous.State)))
			}
			if o.State == agentstate.Unknown && o.Detail != "" {
				kv = append(kv, attribute.String("awf.agent.state_detail", o.Detail))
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
}
