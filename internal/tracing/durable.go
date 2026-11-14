package tracing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// DurableSpan is a long-lived span whose identity the caller keeps in its own
// database, so that another process can end it. The fields are those of Span.
// Durable spans end with status ok.
type DurableSpan struct {
	TraceID, SpanID, ParentSpanID string
	TicketID                      int64
	Name                          string
	StartTime                     int64  // Unix ns
	EndTime                       *int64 // nil while open
	Attributes                    []Attr
	Links                         []Link
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// NewTicketTrace returns the root of a new trace for a ticket, with random IDs.
func NewTicketTrace(ticketID int64, name string, start time.Time, kv ...attribute.KeyValue) DurableSpan {
	return DurableSpan{TraceID: randomHex(16), SpanID: randomHex(8), TicketID: ticketID, Name: name, StartTime: start.UnixNano(), Attributes: attrsFrom(kv)}
}

// Child returns a durable child of d with a new random span ID.
func (d DurableSpan) Child(name string, start time.Time, kv ...attribute.KeyValue) DurableSpan {
	return DurableSpan{TraceID: d.TraceID, SpanID: randomHex(8), ParentSpanID: d.SpanID, TicketID: d.TicketID, Name: name, StartTime: start.UnixNano(), Attributes: attrsFrom(kv)}
}

// Traceparent is d's W3C traceparent, for Continue and for queued rows.
func (d DurableSpan) Traceparent() string { return fmt.Sprintf("00-%s-%s-01", d.TraceID, d.SpanID) }

// SpanContext is d's span context, for links.
func (d DurableSpan) SpanContext() trace.SpanContext {
	sc, _ := ParseTraceparent(d.Traceparent())
	return sc
}

// Ended returns d ended at end with the attributes added.
func (d DurableSpan) Ended(end time.Time, kv ...attribute.KeyValue) DurableSpan {
	e := end.UnixNano()
	d.EndTime = &e
	d.Attributes = append(append([]Attr(nil), d.Attributes...), attrsFrom(kv)...)
	return d
}

// LinkTo returns d with a link to sc.
func (d DurableSpan) LinkTo(sc trace.SpanContext, kv ...attribute.KeyValue) DurableSpan {
	if !sc.IsValid() {
		return d
	}
	d.Links = append(append([]Link(nil), d.Links...), Link{TraceID: sc.TraceID().String(), SpanID: sc.SpanID().String(), Attributes: attrsFrom(kv)})
	return d
}

func (d DurableSpan) span() Span {
	s := Span{TraceID: d.TraceID, SpanID: d.SpanID, ParentSpanID: d.ParentSpanID, TicketID: d.TicketID, Name: d.Name, Kind: "internal",
		StartTime: d.StartTime, EndTime: d.EndTime, Status: "unset", Attributes: d.Attributes, Links: d.Links}
	if d.EndTime != nil {
		s.Status = "ok"
	}
	return s
}

// Publish writes the current state of durable spans to the trace: running
// ones as started (an insert that keeps an existing row), ended ones as ended
// (an upsert of everything but the events). It never blocks or fails.
func (r *Recorder) Publish(spans ...DurableSpan) {
	if !r.Enabled() {
		return
	}
	for _, d := range spans {
		if _, gone := r.deleted.Load(d.TicketID); gone {
			continue
		}
		r.enqueue(record{durable: true, end: d.EndTime != nil, span: d.span()})
	}
}

// AddEvent appends an event to a durable span. It is dropped when the span
// ended before the event's time or already holds 512 events.
func (r *Recorder) AddEvent(ticketID int64, traceID, spanID string, ev Event) {
	if !r.Enabled() {
		return
	}
	if _, gone := r.deleted.Load(ticketID); gone {
		return
	}
	r.enqueue(record{event: &eventRecord{traceID: traceID, spanID: spanID, ev: ev}})
}

// SpanRef identifies a stored span.
type SpanRef struct {
	TicketID        int64
	TraceID, SpanID string
}

// Interrupt ends running spans that no longer exist in the caller's database,
// as interrupted.
func (r *Recorder) Interrupt(refs ...SpanRef) {
	if !r.Enabled() {
		return
	}
	for _, ref := range refs {
		ref := ref
		r.enqueue(record{interrupt: &ref})
	}
}

// StartDeferred starts a span like Continue (a new trace when parent is empty
// or invalid) whose start is not written. Its end is written unless Discard
// was called first. Use it for operations worth recording only when they turn
// out to matter, such as a GitHub poll.
func (r *Recorder) StartDeferred(ctx context.Context, ticketID int64, parent, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	opts = append(opts, trace.WithAttributes(attribute.Bool(KeyDeferred, true)))
	return r.Continue(ctx, ticketID, parent, name, opts...)
}

// Discard marks a deferred span so that ending it writes nothing. Callers
// discard a span only when nothing below it was recorded.
func Discard(span trace.Span) {
	if span != nil {
		span.SetAttributes(attribute.Bool(KeyDiscard, true))
	}
}
