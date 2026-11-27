package tickets

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// SetTrace sets where the store records spans of what Agency does for tickets.
// It also drops spans of tickets that no longer exist. Without it nothing is traced.
func (s *Store) SetTrace(rec *tracing.Recorder) {
	s.trace = rec
	if !rec.Enabled() {
		return
	}
	ctx := context.Background()
	_ = rec.KeepTickets(ctx, func(ids []int64) (map[int64]bool, error) {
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
	if err := s.repairTraceSpans(ctx); err != nil {
		slog.Error("repair ticket trace", "error", err)
	}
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
		span.SetAttributes(attribute.String("agency.git.head", snap.Head), attribute.Bool("agency.git.clean", snap.Clean))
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
		attribute.String("agency.handoff.from", from), attribute.String("agency.handoff.to", to), attribute.String(tracing.KeyStage, stage)))
	stampTraceParent(qctx, db, "agent_handoffs", res)
	tracing.End(span, nil)
}

// stampLeadQueue is stampHandoffQueue for a lead notification.
func stampLeadQueue(ctx context.Context, db dbq, res sql.Result, id, kind string) {
	qctx, span := tracing.Start(ctx, "lead_notification.queue", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(
		attribute.String("agency.lead_notification.id", id), attribute.String("agency.lead_notification.kind", kind)))
	stampTraceParent(qctx, db, "lead_notifications", res)
	tracing.End(span, nil)
}

// maxChainedDeliveries is how many delivery attempts are always recorded.
// Later attempts of work that retries forever (questions, messages and approval
// wake-ups, with a backoff capped at 64 s) are recorded only when they differ
// from the previous attempt, so a failure that repeats for an hour adds one
// span, not fifty.
const maxChainedDeliveries = 10

// deliverySpan starts the span of one delivery attempt of queued work, a child
// of the span that queued it. An attempt after the tenth is a deferred span.
func (s *Store) deliverySpan(ctx context.Context, ticketID int64, parent, name string, attempt int, kv ...attribute.KeyValue) (context.Context, trace.Span) {
	opts := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(kv...), trace.WithAttributes(attribute.Int(tracing.KeyDeliveryAttempt, attempt))}
	if attempt > maxChainedDeliveries {
		opts = append(opts, trace.WithAttributes(attribute.String(tracing.KeyPrevError, s.lastDeliveryError(ctx, kv))))
		return s.trace.StartDeferred(ctx, ticketID, parent, name, opts...)
	}
	return s.trace.Continue(ctx, ticketID, parent, name, opts...)
}

// lastDeliveryError reads the error the queued row recorded for its previous attempt.
func (s *Store) lastDeliveryError(ctx context.Context, kv []attribute.KeyValue) string {
	var query, id string
	for _, a := range kv {
		switch string(a.Key) {
		case tracing.KeyHandoffID:
			query, id = `SELECT last_error FROM agent_handoffs WHERE id = ?`, a.Value.AsString()
		case "agency.approval.id":
			query, id = `SELECT last_error FROM approval_notifications WHERE approval_id = ?`, a.Value.AsString()
		case "agency.lead_notification.id":
			query, id = `SELECT last_error FROM lead_notifications WHERE id = ?`, a.Value.AsString()
		}
	}
	var prev string
	if query != "" {
		_ = s.db.QueryRowContext(ctx, query, id).Scan(&prev)
	}
	return strings.TrimSpace(prev)
}

// endDelivery ends a delivery span with its outcome, the backoff of a retry and
// the error of an attempt that did not deliver. A late attempt that fails like
// the one before it is discarded.
func endDelivery(span trace.Span, outcome string, deliverErr error, backoff time.Duration, writeErr error) {
	span.SetAttributes(attribute.String(tracing.KeyDeliveryOutcome, outcome))
	if outcome == "retry" {
		span.SetAttributes(attribute.Int64(tracing.KeyDeliveryBackoff, backoff.Milliseconds()), attribute.String(tracing.KeyDeliveryNext, time.Now().Add(backoff).UTC().Format(time.RFC3339Nano)))
	}
	err := deliverErr
	if err == nil && writeErr != nil {
		err = writeErr
	}
	if ro, ok := span.(sdktrace.ReadOnlySpan); ok && outcome == "retry" && deliverErr != nil {
		for _, a := range ro.Attributes() {
			if string(a.Key) == tracing.KeyPrevError {
				msg := deliverErr.Error()
				if len(msg) > 2000 {
					msg = msg[:2000]
				}
				if strings.TrimSpace(msg) == a.Value.AsString() {
					tracing.Discard(span)
				}
			}
		}
	}
	tracing.End(span, err)
}
