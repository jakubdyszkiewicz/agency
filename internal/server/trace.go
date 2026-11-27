package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
	"agency/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// WithTrace records a server span for every authorized API request that changes
// a ticket, and serves the ticket trace.
func WithTrace(rec *tracing.Recorder) Option { return func(h *handler) { h.trace = rec } }

type requestTraceKey struct{}

// requestTrace carries the span of one request from the strict middleware,
// which knows the principal, to the outer handler, which knows the status.
type requestTrace struct {
	span trace.Span
	err  error
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}
func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

type spanOutcome int

const (
	spanOK spanOutcome = iota
	spanUnset
	spanError
)

// requestSpanStatus follows the OpenTelemetry HTTP server conventions: 5xx
// answers are errors, 4xx answers (including 400, 403, 404, 409 and the 422 of a
// transition waiting for review, a human or a pull request) leave the status
// unset because they are routine outcomes the caller must act on.
func requestSpanStatus(status int) spanOutcome {
	switch {
	case status >= 500:
		return spanError
	case status >= 400:
		return spanUnset
	}
	return spanOK
}

// traceRequests ends the request spans started by startRequestSpan.
func traceRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		holder := &requestTrace{}
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), requestTraceKey{}, holder)))
		if holder.span == nil {
			return
		}
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		holder.span.SetAttributes(attribute.Int(tracing.KeyHTTPStatus, status))
		msg := fmt.Sprintf("HTTP %d", status)
		if holder.err != nil {
			msg = holder.err.Error()
		}
		switch requestSpanStatus(status) {
		case spanError:
			tracing.End(holder.span, tracing.ErrorType(errors.New(msg), strconv.Itoa(status)))
		case spanUnset:
			tracing.EndRefused(holder.span, msg)
		default:
			tracing.End(holder.span, nil)
		}
	})
}

// startRequestSpan starts the server span of a mutating ticket request after
// authorization, and returns the context the handler runs in.
func (s *handler) startRequestSpan(ctx context.Context, r *http.Request, operation string, p principal, ok bool) (context.Context, *requestTrace) {
	holder, _ := ctx.Value(requestTraceKey{}).(*requestTrace)
	if holder == nil || !ok || !s.trace.Enabled() || r.Method == http.MethodGet || r.Method == http.MethodHead {
		return ctx, nil
	}
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(path) < 3 || path[0] != "api" || path[1] != "v1" || path[2] != "tickets" {
		return ctx, nil
	}
	var ticket int64
	if len(path) >= 4 {
		ticket, _ = strconv.ParseInt(path[3], 10, 64)
		if ticket <= 0 {
			return ctx, nil
		}
	}
	name := r.Method + " " + r.URL.Path
	if r.Pattern != "" {
		name = r.Pattern
	}
	route := name
	if i := strings.IndexByte(name, ' '); i >= 0 {
		route = name[i+1:]
	}
	kv := []attribute.KeyValue{
		attribute.String(tracing.KeyHTTPMethod, r.Method), attribute.String(tracing.KeyHTTPRoute, route), attribute.String(tracing.KeyURLPath, r.URL.Path),
		attribute.String(tracing.KeyOperation, strings.ToLower(operation[:1])+operation[1:]),
		attribute.String(tracing.KeyActor, p.claims.Subject), attribute.String(tracing.KeyActorRole, p.claims.Role),
	}
	if p.claims.Role == "project_agent" && len(p.parts) > 5 {
		kv = append(kv, attribute.String(tracing.KeyAgentName, p.parts[5]))
	}
	arrival := time.Now()
	parent := ""
	if ticket != 0 {
		// From dispatch on, a ticket has one trace: the first dispatch or claim of
		// a backlog ticket opens it, and every request hangs under the caller's
		// open turn or the stage. Without a root the request starts its own trace.
		switch operation {
		case "LaunchDispatch", "BeginDispatch", "ClaimTicket", "TransitionTicket":
			s.store.OpenTicketTrace(ctx, ticket, arrival)
		}
		who := tickets.TraceCaller{}
		if p.claims.Role == "project_agent" && len(p.parts) > 5 {
			who = tickets.TraceCaller{Agent: p.parts[5], Session: p.claims.SessionID}
		}
		parent = s.store.TraceParent(ctx, ticket, who)
	}
	ctx, span := s.trace.Continue(ctx, ticket, parent, name, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(kv...), trace.WithTimestamp(arrival))
	holder.span = span
	return ctx, holder
}

func (s *handler) GetTicketTrace(ctx context.Context, r api.GetTicketTraceRequestObject) (api.GetTicketTraceResponseObject, error) {
	id, e := ticketID(r.Id)
	if e != nil {
		return nil, e
	}
	q := tracing.Query{}
	if r.Params.Since != nil {
		q.Since = r.Params.Since.UnixNano()
	}
	if r.Params.Limit != nil {
		if *r.Params.Limit < 1 || *r.Params.Limit > 5000 {
			return nil, fmt.Errorf("%w: limit must be between 1 and 5000", tickets.ErrInvalid)
		}
		q.Limit = *r.Params.Limit
	}
	if r.Params.TraceId != nil {
		q.TraceID = *r.Params.TraceId
	}
	if r.Params.PageToken != nil {
		q.PageToken = *r.Params.PageToken
	}
	page, e := s.store.Trace(ctx, id, q)
	if errors.Is(e, tracing.ErrBadPageToken) {
		return nil, fmt.Errorf("%w: invalid page token", tickets.ErrInvalid)
	}
	if e != nil {
		return nil, e
	}
	out := api.TicketTrace{TicketId: id, Spans: make([]api.TraceSpan, 0, len(page.Spans))}
	for _, sp := range page.Spans {
		out.Spans = append(out.Spans, apimapping.ToTraceSpan(sp))
	}
	if page.NextPageToken != "" {
		out.NextPageToken = &page.NextPageToken
	}
	return api.GetTicketTrace200JSONResponse(out), nil
}
