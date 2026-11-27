package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agency/internal/api"
	"agency/internal/cli"
)

func span(trace, id, parent, name, status string, start time.Time, dur time.Duration, attrs ...api.TraceAttribute) api.TraceSpan {
	s := api.TraceSpan{TraceId: trace, SpanId: id, Name: name, Kind: "internal", StartTime: start, Status: api.TraceSpanStatus(status), Attributes: attrs}
	if attrs == nil {
		s.Attributes = []api.TraceAttribute{}
	}
	if parent != "" {
		s.ParentSpanId = &parent
	}
	if dur >= 0 {
		end := start.Add(dur)
		s.EndTime = &end
	}
	if status == "error" {
		m := "check \"integration\" failed: exit code 1"
		s.StatusMessage = &m
	}
	return s
}

func str(k, v string) api.TraceAttribute { return api.TraceAttribute{Key: k, Type: "string", Value: v} }

type traceStub struct {
	mu       sync.Mutex
	spans    []api.TraceSpan
	requests []string
	pageSize int
}

func (s *traceStub) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, r.URL.RawQuery)
		if r.URL.Path != "/api/v1/tickets/35/trace" {
			t.Errorf("path %s", r.URL.Path)
		}
		q := r.URL.Query()
		var out []api.TraceSpan
		for _, sp := range s.spans {
			if tr := q.Get("trace_id"); tr != "" && sp.TraceId != tr {
				continue
			}
			if since := q.Get("since"); since != "" {
				st, _ := time.Parse(time.RFC3339Nano, since)
				if sp.EndTime != nil && sp.EndTime.Before(st) {
					continue
				}
			}
			out = append(out, sp)
		}
		offset := 0
		fmt.Sscanf(q.Get("page_token"), "%d", &offset)
		res := api.TicketTrace{TicketId: 35, Spans: []api.TraceSpan{}}
		end := len(out)
		if s.pageSize > 0 && offset+s.pageSize < end {
			end = offset + s.pageSize
			next := fmt.Sprint(end)
			res.NextPageToken = &next
		}
		res.Spans = append(res.Spans, out[offset:end]...)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
}

func runTrace(t *testing.T, stub *traceStub, args ...string) string {
	t.Helper()
	srv := httptest.NewServer(stub.handler(t))
	t.Cleanup(srv.Close)
	t.Setenv("AGENCY_SERVER", srv.URL)
	t.Setenv("AGENCY_TOKEN", "t")
	var out bytes.Buffer
	if err := cli.Run(context.Background(), append([]string{"ticket", "trace"}, args...), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func sampleSpans(now time.Time) []api.TraceSpan {
	t0 := now.Add(-2 * time.Hour).Truncate(time.Second)
	spans := []api.TraceSpan{
		span("a1", "r1", "", "POST /api/v1/tickets/{id}/transitions", "error", t0, 4*time.Minute, str("agency.operation", "transitionTicket"), str("agency.actor", "project/agency/ticket/35/agent/developer"), str("agency.actor.role", "project_agent")),
		span("a1", "r2", "r1", "ticket.transition", "error", t0.Add(time.Millisecond), 4*time.Minute),
		span("a1", "r3", "r2", "transition.attempt", "error", t0.Add(2*time.Millisecond), 4*time.Minute),
		span("a1", "r4", "r3", "transition.check", "ok", t0.Add(time.Second), 3*time.Second, str("agency.check.name", "test")),
		span("a1", "r5", "r3", "transition.check", "error", t0.Add(5*time.Second), 3*time.Minute, str("agency.check.name", "integration")),
		span("b1", "r6", "", "agent.state", "ok", t0.Add(10*time.Minute), 0, str("agency.agent.state", "idle")),
		span("c1", "r7", "", "transition.check", "unset", t0.Add(time.Hour), -1, str("agency.check.name", "slow")),
	}
	for i := 0; i < 3; i++ {
		spans = append(spans, span(fmt.Sprintf("p%d", i), fmt.Sprintf("poll%d", i), "", "pull_request.poll", "ok", t0.Add(80*time.Minute+time.Duration(i)*time.Minute), time.Second,
			str("agency.pull_request.repository", "example/repo"), str("agency.pull_request.outcome", "unchanged")))
	}
	return spans
}

func TestTraceTree(t *testing.T) {
	stub := &traceStub{spans: sampleSpans(time.Now()), pageSize: 3}
	out := runTrace(t, stub, "35")
	for _, want := range []string{
		"kind: ticket_trace", "ticket_id: 35", "running: 1", "errors: 4",
		"POST /api/v1/tickets/{id}/transitions · transitionTicket · project/agency/ticket/35/agent/developer (project_agent)",
		"└─ ticket.transition", "   └─ transition.attempt", "├─ transition.check · check=test", "└─ transition.check · check=integration",
		`✗ check "integration" failed: exit code 1`, "agent.state · state=idle", "▶", "running for", "×3", "pull_request.poll",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "pull_request.poll") != 1 {
		t.Fatalf("polls should fold into one line:\n%s", out)
	}
	if len(stub.requests) < 3 {
		t.Fatalf("expected several pages, got %v", stub.requests)
	}
	// --all prints every poll.
	all := runTrace(t, &traceStub{spans: sampleSpans(time.Now())}, "35", "--all")
	if strings.Count(all, "pull_request.poll") != 3 || strings.Contains(all, "×3") {
		t.Fatalf("--all:\n%s", all)
	}
}

func TestTraceErrorsOnlyKeepsAncestors(t *testing.T) {
	out := runTrace(t, &traceStub{spans: sampleSpans(time.Now())}, "35", "--errors")
	if !strings.Contains(out, "transition.attempt") || !strings.Contains(out, "integration") || strings.Contains(out, "agent.state") || strings.Contains(out, "check=test") {
		t.Fatalf("--errors:\n%s", out)
	}
}

func TestTraceErrorsWithSinceFetchesAncestorsByTraceID(t *testing.T) {
	now := time.Now()
	spans := sampleSpans(now)
	stub := &traceStub{spans: spans}
	// The window excludes the request, ticket.transition and attempt, which ended before it.
	// Move the failing check so that it ends inside the window while its ancestors ended before.
	spans[0].EndTime, spans[1].EndTime, spans[2].EndTime = ptr(now.Add(-100*time.Minute)), ptr(now.Add(-100*time.Minute)), ptr(now.Add(-100*time.Minute))
	spans[4].EndTime = ptr(now.Add(-30 * time.Minute))
	out := runTrace(t, stub, "35", "--errors", "--since", "1h")
	if !strings.Contains(out, "transition.attempt") || strings.Contains(out, "outside the selection") {
		t.Fatalf("ancestors should be fetched by trace ID:\n%s", out)
	}
	var byTrace int
	for _, r := range stub.requests {
		if strings.Contains(r, "trace_id=a1") && !strings.Contains(r, "since=") {
			byTrace++
		}
	}
	if byTrace != 1 {
		t.Fatalf("the trace should be fetched once: %v", stub.requests)
	}
}

func ptr(t time.Time) *time.Time { return &t }

func TestTraceJSONAndOrphans(t *testing.T) {
	stub := &traceStub{spans: sampleSpans(time.Now())[:5], pageSize: 2}
	out := runTrace(t, stub, "35", "-o", "json")
	var got api.TicketTrace
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Spans) != 5 || got.NextPageToken != nil {
		t.Fatalf("json: %v %s", err, out)
	}
	// A span whose parent is not in the list is a root, marked as such.
	orphan := []api.TraceSpan{span("z", "o1", "gone", "transition.check", "ok", time.Now(), time.Second)}
	if out := runTrace(t, &traceStub{spans: orphan}, "35"); !strings.Contains(out, "(parent outside the selection)") {
		t.Fatalf("orphan:\n%s", out)
	}
}

func TestTraceUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"x"}, {"--since", "nonsense", "35"}} {
		var out bytes.Buffer
		if err := cli.Run(context.Background(), append([]string{"ticket", "trace"}, args...), &out, io.Discard); err == nil {
			t.Fatalf("expected an error for %v", args)
		}
	}
}

func event(name string, at time.Time, attrs ...api.TraceAttribute) api.TraceEvent {
	return api.TraceEvent{Name: name, Time: at, Attributes: &attrs}
}

// ticketSpans is one ticket's trace: a root, a finished stage and a running one
// with a turn that has agent states, a wake-up, a request with an error below
// it and repeated failed polls.
func ticketSpans(now time.Time) []api.TraceSpan {
	t0 := now.Add(-3 * time.Hour).Truncate(time.Second)
	root := span("t1", "root", "", "ticket", "unset", t0, -1, str("agency.ticket.title", "Trace everything"))
	backlog := span("t1", "st0", "root", "ticket.stage", "ok", t0, time.Minute, str("agency.stage", "backlog"), str("agency.stage.end_reason", "transition"), str("agency.transition.to", "implement"))
	stage := span("t1", "st1", "root", "ticket.stage", "unset", t0.Add(time.Minute), -1, str("agency.stage", "implement"))
	turn := span("t1", "turn1", "st1", "agent.turn", "unset", t0.Add(time.Minute), -1, str("agency.agent.name", "developer"), str("agency.turn.start_reason", "stage"), str("agency.stage", "implement"), str("agency.paseo.agent.id", "619ca22d-1111-2222"))
	turn.Events = &[]api.TraceEvent{
		event("agent.state", t0.Add(time.Minute), str("agency.agent.state", "running")),
		event("agent.state", t0.Add(11*time.Minute), str("agency.agent.state", "idle")),
		event("agent.state", t0.Add(12*time.Minute), str("agency.agent.state", "running")),
		event("turn.wake", t0.Add(13*time.Minute), str("agency.handoff.purpose", "question")),
	}
	closed := span("t1", "turn0", "st0", "agent.turn", "ok", t0, time.Minute, str("agency.agent.name", "developer"), str("agency.turn.start_reason", "dispatch"), str("agency.turn.end_reason", "stage_ended"))
	request := span("t1", "req", "turn1", "POST /api/v1/tickets/{id}/transitions", "error", t0.Add(30*time.Minute), time.Minute, str("agency.operation", "transitionTicket"))
	check := span("t1", "chk", "req", "transition.check", "error", t0.Add(31*time.Minute), time.Second, str("agency.check.name", "integration"))
	spans := []api.TraceSpan{span("c1", "create", "", "POST /api/v1/tickets", "ok", t0.Add(-time.Hour), time.Millisecond), root, backlog, closed, stage, turn, request, check}
	for i := 0; i < 3; i++ {
		p := span(fmt.Sprintf("t1"), fmt.Sprintf("poll%d", i), "turn1", "pull_request.poll", "error", t0.Add(time.Hour+time.Duration(i)*time.Minute), time.Second,
			str("agency.pull_request.repository", "example/repo"), str("agency.pull_request.number", "7"))
		msg := "gh: rate limited"
		p.StatusMessage = &msg
		spans = append(spans, p)
	}
	return spans
}

func TestTraceTreeOfOneTicketTrace(t *testing.T) {
	out := runTrace(t, &traceStub{spans: ticketSpans(time.Now())}, "35")
	for _, want := range []string{
		"ticket · #35 Trace everything", "├─ ticket.stage · stage=backlog end=transition to=implement", "└─ ticket.stage · stage=implement",
		"agent.turn · agent=developer start=dispatch end=stage_ended", "agent.turn · agent=developer start=stage",
		"states: running 10m0s · idle 1m0s · running ▶ ", "woken: question",
		"POST /api/v1/tickets/{id}/transitions · transitionTicket", "transition.check · check=integration",
		"×3", "pull_request.poll", "gh: rate limited",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	// The turn names its agent and what started it, not its stage or Paseo IDs.
	if strings.Contains(out, "paseo_agent=") || strings.Contains(out, "agent.turn · stage=") {
		t.Fatalf("turn details:\n%s", out)
	}
	// The pre-dispatch request and the ticket root both print, in start order.
	if strings.Index(out, "POST /api/v1/tickets") > strings.Index(out, "ticket · #35") {
		t.Fatalf("roots out of order:\n%s", out)
	}
	// Repeated failed polls fold under the turn; --all prints each.
	if strings.Count(out, "pull_request.poll") != 1 {
		t.Fatalf("failed polls should fold into one line:\n%s", out)
	}
	if all := runTrace(t, &traceStub{spans: ticketSpans(time.Now())}, "35", "--all"); strings.Count(all, "pull_request.poll") != 3 {
		t.Fatalf("--all:\n%s", all)
	}
}

func TestTraceErrorsKeepTicketStageAndTurn(t *testing.T) {
	out := runTrace(t, &traceStub{spans: ticketSpans(time.Now())}, "35", "--errors")
	for _, want := range []string{"ticket · #35", "ticket.stage · stage=implement", "agent.turn · agent=developer start=stage", "transition.check · check=integration"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "stage=backlog") || strings.Contains(out, "createTicket") {
		t.Fatalf("--errors kept spans without an error:\n%s", out)
	}
	// A turn whose agent was observed in state error is an error line.
	spans := ticketSpans(time.Now())
	for i := range spans {
		if spans[i].Name == "agent.turn" && spans[i].SpanId == "turn0" {
			spans[i].Events = &[]api.TraceEvent{event("agent.state", spans[i].StartTime, str("agency.agent.state", "missing"))}
		}
	}
	out = runTrace(t, &traceStub{spans: spans}, "35", "--errors")
	if !strings.Contains(out, "start=dispatch") || !strings.Contains(out, "states: missing") || !strings.Contains(out, "stage=backlog") {
		t.Fatalf("--errors should keep a turn with an error state and its ancestors:\n%s", out)
	}
}
