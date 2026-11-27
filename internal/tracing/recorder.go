// Package tracing records a trace of what Agency does for a ticket as
// OpenTelemetry spans stored in a separate SQLite file.
//
// Recording never fails the traced operation: no function here returns an
// error to a traced caller, and storage errors are logged and discarded.
package tracing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	_ "modernc.org/sqlite"
)

// ErrUnavailable is returned by reads when the trace database could not be opened.
var ErrUnavailable = errors.New("ticket trace unavailable")

const (
	queueSize = 16384
	batchSize = 512
)

// InterruptedMessage is the status message of a span left running by a stopped process.
const InterruptedMessage = "Agency stopped before the operation finished"

type record struct {
	seq       uint64
	end       bool
	durable   bool
	span      Span
	delete    int64 // ticket ID to delete when span is empty and delete != 0
	event     *eventRecord
	interrupt *SpanRef
}

type eventRecord struct {
	traceID, spanID string
	ev              Event
}

// maxEvents bounds the events of one span.
const maxEvents = 512

// Recorder owns the trace database, its writer and the TracerProvider.
// A nil or disabled Recorder records nothing.
type Recorder struct {
	provider *sdktrace.TracerProvider
	db       *sql.DB
	disabled error

	mu     sync.Mutex
	queued uint64
	ch     chan record
	done   atomic.Uint64
	closed bool

	deleted sync.Map
	dropped atomic.Int64
	logMu   sync.Mutex
	lastLog time.Time
	wg      sync.WaitGroup
}

// Open opens (creating or migrating) the trace database and starts the writer.
// It marks spans left running by a previous process as interrupted.
func Open(path string) (*Recorder, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := interruptRunning(db); err != nil {
		db.Close()
		return nil, err
	}
	r := &Recorder{db: db, ch: make(chan record, queueSize)}
	res := resource.NewSchemaless(attribute.String("service.name", "agency"))
	r.provider = sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
		sdktrace.WithResource(res),
		sdktrace.WithRawSpanLimits(sdktrace.SpanLimits{AttributeCountLimit: 128, EventCountLimit: 128, LinkCountLimit: 128, AttributeValueLengthLimit: 4096, AttributePerEventCountLimit: 128, AttributePerLinkCountLimit: 128}),
		sdktrace.WithSpanProcessor(&processor{r: r}),
	)
	r.wg.Add(1)
	go r.write()
	return r, nil
}

// Disabled returns a Recorder that records nothing and whose reads fail with
// ErrUnavailable wrapping reason.
func Disabled(reason error) *Recorder {
	if reason == nil {
		reason = errors.New("disabled")
	}
	return &Recorder{disabled: reason}
}

// Enabled reports whether r stores spans.
func (r *Recorder) Enabled() bool { return r != nil && r.disabled == nil && r.provider != nil }

// Close ends the provider (flushing queued records) and closes the database.
func (r *Recorder) Close(ctx context.Context) error {
	if !r.Enabled() {
		return nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	close(r.ch)
	r.mu.Unlock()
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	return r.db.Close()
}

// enqueue adds a record without blocking; a full queue drops it.
func (r *Recorder) enqueue(rec record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	rec.seq = r.queued + 1
	select {
	case r.ch <- rec:
		r.queued = rec.seq
	default:
		r.dropped.Add(1)
	}
}

func (r *Recorder) logLimited(msg string, args ...any) {
	r.logMu.Lock()
	defer r.logMu.Unlock()
	if time.Since(r.lastLog) < time.Minute {
		return
	}
	r.lastLog = time.Now()
	if n := r.dropped.Swap(0); n > 0 {
		args = append(args, "dropped", n)
	}
	slog.Error(msg, args...)
}

func (r *Recorder) write() {
	defer r.wg.Done()
	for first := range r.ch {
		batch := []record{first}
	fill:
		for len(batch) < batchSize {
			select {
			case more, ok := <-r.ch:
				if !ok {
					break fill
				}
				batch = append(batch, more)
			default:
				break fill
			}
		}
		r.writeBatch(batch)
		r.done.Store(batch[len(batch)-1].seq)
	}
}

func (r *Recorder) writeBatch(batch []record) {
	defer func() {
		if p := recover(); p != nil {
			r.logLimited("record ticket trace", "error", fmt.Sprint("panic: ", p))
		}
	}()
	if err := r.store(batch); err != nil {
		r.logLimited("record ticket trace", "error", err)
	}
}

// Flush waits until every record queued before the call is written, or ctx ends.
func (r *Recorder) Flush(ctx context.Context) error {
	if !r.Enabled() {
		return nil
	}
	r.mu.Lock()
	target := r.queued
	r.mu.Unlock()
	for r.done.Load() < target {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
	return nil
}

// DeleteTicket removes a ticket's spans and drops later spans for it.
func (r *Recorder) DeleteTicket(ticketID int64) {
	if !r.Enabled() {
		return
	}
	r.deleted.Store(ticketID, true)
	r.enqueue(record{delete: ticketID})
}

// KeepTickets deletes spans of tickets that no longer exist.
func (r *Recorder) KeepTickets(ctx context.Context, exists func(ids []int64) (map[int64]bool, error)) error {
	if !r.Enabled() {
		return nil
	}
	ids, err := r.ticketIDs(ctx)
	if err != nil || len(ids) == 0 {
		return err
	}
	live, err := exists(ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !live[id] {
			r.DeleteTicket(id)
		}
	}
	return nil
}

// ---- starting spans ----

type tracerKey struct{}

func (r *Recorder) tracer() trace.Tracer {
	if !r.Enabled() {
		return noop.NewTracerProvider().Tracer("agency")
	}
	return r.provider.Tracer("agency")
}

// Root starts a new trace for a ticket.
func (r *Recorder) Root(ctx context.Context, ticketID int64, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	opts = append([]trace.SpanStartOption{trace.WithNewRoot()}, opts...)
	if ticketID != 0 {
		opts = append(opts, trace.WithAttributes(Ticket(ticketID)))
	}
	return r.tracer().Start(ctx, name, opts...)
}

// Continue starts a span as a child of a stored traceparent, or a new root
// when parent is empty or invalid.
func (r *Recorder) Continue(ctx context.Context, ticketID int64, parent, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	sc, ok := ParseTraceparent(parent)
	if !ok {
		return r.Root(ctx, ticketID, name, opts...)
	}
	ctx = trace.ContextWithRemoteSpanContext(ctx, sc)
	opts = append([]trace.SpanStartOption{trace.WithAttributes(Ticket(ticketID))}, opts...)
	return r.tracer().Start(ctx, name, opts...)
}

// ticketOf finds the ticket of the span in ctx.
func ticketOf(ctx context.Context) (int64, bool) {
	ro, ok := trace.SpanFromContext(ctx).(sdktrace.ReadOnlySpan)
	if !ok {
		return 0, false
	}
	for _, kv := range ro.Attributes() {
		if string(kv.Key) == KeyTicketID {
			return kv.Value.AsInt64(), true
		}
	}
	return 0, false
}

// Start starts a child of the span in ctx, using that span's provider. With no
// recording span in ctx it returns a non-recording span: nothing is stored.
func Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	parent := trace.SpanFromContext(ctx)
	if !parent.IsRecording() {
		return noop.NewTracerProvider().Tracer("agency").Start(ctx, name, opts...)
	}
	if id, ok := ticketOf(ctx); ok {
		opts = append([]trace.SpanStartOption{trace.WithAttributes(Ticket(id))}, opts...)
	}
	return parent.TracerProvider().Tracer("agency").Start(ctx, name, opts...)
}

// Traceparent is the W3C traceparent of the span in ctx, for storing on a
// queued row; empty when ctx has no recording span.
func Traceparent(ctx context.Context) string {
	sc := trace.SpanFromContext(ctx).SpanContext()
	if !sc.IsValid() || !trace.SpanFromContext(ctx).IsRecording() {
		return ""
	}
	return fmt.Sprintf("00-%s-%s-01", sc.TraceID(), sc.SpanID())
}

// ParseTraceparent parses a W3C traceparent into a remote span context.
func ParseTraceparent(s string) (trace.SpanContext, bool) {
	if len(s) != 55 || s[:3] != "00-" || s[35] != '-' || s[52] != '-' {
		return trace.SpanContext{}, false
	}
	tid, err := trace.TraceIDFromHex(s[3:35])
	if err != nil {
		return trace.SpanContext{}, false
	}
	sid, err := trace.SpanIDFromHex(s[36:52])
	if err != nil {
		return trace.SpanContext{}, false
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, Remote: true})
	return sc, sc.IsValid()
}

// SpanContext returns the span context of the span in ctx, for links.
func SpanContext(ctx context.Context) trace.SpanContext {
	return trace.SpanFromContext(ctx).SpanContext()
}

// SetTicket assigns the ticket to the span in ctx after it started.
func SetTicket(ctx context.Context, ticketID int64) {
	trace.SpanFromContext(ctx).SetAttributes(Ticket(ticketID))
}

// End ends span with status ok, or error with err's message and error.type.
func End(span trace.Span, err error, opts ...trace.SpanEndOption) {
	if span == nil {
		return
	}
	if err != nil {
		msg := err.Error()
		if len(msg) > 4096 {
			msg = msg[:4096]
		}
		span.SetAttributes(attribute.String(KeyErrorType, errorClass(err)))
		span.SetStatus(codes.Error, msg)
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.End(opts...)
}

// EndRefused ends span without a status: a routine refusal such as a 4xx answer
// is the caller's problem, not a failure of Agency. msg stays visible as
// agency.response.message.
func EndRefused(span trace.Span, msg string, opts ...trace.SpanEndOption) {
	if span == nil {
		return
	}
	if len(msg) > 4096 {
		msg = msg[:4096]
	}
	span.SetAttributes(attribute.String(KeyResponseMessage, msg))
	span.End(opts...)
}

// Fail marks span as an error without ending it.
func Fail(span trace.Span, class, msg string) {
	span.SetAttributes(attribute.String(KeyErrorType, class))
	span.SetStatus(codes.Error, msg)
}

// ---- span processor ----

type processor struct{ r *Recorder }

func ticketFromAttrs(kvs []attribute.KeyValue) (int64, bool) {
	for _, kv := range kvs {
		if string(kv.Key) == KeyTicketID && kv.Value.Type() == attribute.INT64 {
			return kv.Value.AsInt64(), true
		}
	}
	return 0, false
}

func toSpan(s sdktrace.ReadOnlySpan, ticket int64, ended bool) Span {
	sc := s.SpanContext()
	out := Span{
		TraceID: sc.TraceID().String(), SpanID: sc.SpanID().String(), TicketID: ticket,
		Name: s.Name(), Kind: kindName(int(s.SpanKind())), StartTime: s.StartTime().UnixNano(), Status: "unset",
		Attributes: attrsFrom(s.Attributes()),
	}
	if p := s.Parent(); p.IsValid() {
		out.ParentSpanID = p.SpanID().String()
	}
	if ended {
		e := s.EndTime().UnixNano()
		out.EndTime = &e
		switch s.Status().Code {
		case codes.Ok:
			out.Status = "ok"
		case codes.Error:
			out.Status = "error"
			out.StatusMessage = s.Status().Description
		}
	}
	for _, ev := range s.Events() {
		out.Events = append(out.Events, Event{Name: ev.Name, Time: ev.Time.UnixNano(), Attributes: attrsFrom(ev.Attributes)})
	}
	for _, l := range s.Links() {
		out.Links = append(out.Links, Link{TraceID: l.SpanContext.TraceID().String(), SpanID: l.SpanContext.SpanID().String(), Attributes: attrsFrom(l.Attributes)})
	}
	return out
}

func hasAttr(kvs []attribute.KeyValue, key string) bool {
	for _, kv := range kvs {
		if string(kv.Key) == key {
			return true
		}
	}
	return false
}

func (p *processor) OnStart(_ context.Context, s sdktrace.ReadWriteSpan) {
	ticket, ok := ticketFromAttrs(s.Attributes())
	if !ok || hasAttr(s.Attributes(), KeyDeferred) {
		return
	}
	if _, gone := p.r.deleted.Load(ticket); gone {
		return
	}
	p.r.enqueue(record{span: toSpan(s, ticket, false)})
}

func (p *processor) OnEnd(s sdktrace.ReadOnlySpan) {
	ticket, ok := ticketFromAttrs(s.Attributes())
	if !ok || hasAttr(s.Attributes(), KeyDiscard) {
		return
	}
	if _, gone := p.r.deleted.Load(ticket); gone {
		return
	}
	p.r.enqueue(record{end: true, span: toSpan(s, ticket, true)})
}

func (p *processor) Shutdown(ctx context.Context) error   { return nil }
func (p *processor) ForceFlush(ctx context.Context) error { return p.r.Flush(ctx) }
