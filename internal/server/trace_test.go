package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"awf/internal/api"
	"awf/internal/server"
	"awf/internal/tracing"
)

func traceHarness(t *testing.T) (*leadHarness, *tracing.Recorder) {
	t.Helper()
	h := newLeadHarness(t)
	rec, err := tracing.Open(filepath.Join(t.TempDir(), "trace.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rec.Close(context.Background()) })
	h.store.SetTrace(rec)
	h.handler = server.NewAuthenticated(h.store, "", []byte("01234567890123456789012345678901"), nil, server.WithTrace(rec))
	return h, rec
}

func readTrace(t *testing.T, h *leadHarness, token, path string) api.TicketTrace {
	t.Helper()
	code, body := h.do(token, "GET", path, "")
	if code != 200 {
		t.Fatalf("GET %s: %d %s", path, code, body)
	}
	var trace api.TicketTrace
	if err := json.Unmarshal(body, &trace); err != nil {
		t.Fatal(err)
	}
	return trace
}

func TestTraceEndpointAuthorization(t *testing.T) {
	h, _ := traceHarness(t)
	own := fmt.Sprintf("/api/v1/tickets/%d/trace", h.own.ID)
	foreign := fmt.Sprintf("/api/v1/tickets/%d/trace", h.foreign.ID)
	for _, tc := range []struct {
		name, token, path string
		status            int
	}{
		{"admin reads", h.adminToken, own, 200},
		{"admin reads another project", h.adminToken, foreign, 200},
		{"lead reads its project", h.leadToken, own, 200},
		{"lead gets 404 for another project", h.leadToken, foreign, 404},
		{"worker reads its ticket", h.workerToken, own, 200},
		{"worker gets 403 for another ticket", h.workerToken, foreign, 403},
		{"missing ticket", h.adminToken, "/api/v1/tickets/9999/trace", 404},
		{"bad limit", h.adminToken, own + "?limit=0", 400},
		{"bad page token", h.adminToken, own + "?page_token=%21%21", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, body := h.do(tc.token, "GET", tc.path, ""); code != tc.status {
				t.Fatalf("status %d want %d: %s", code, tc.status, body)
			}
		})
	}
}

func TestTraceEndpointUnavailableWhenDisabled(t *testing.T) {
	h := newLeadHarness(t)
	h.store.SetTrace(tracing.Disabled(errors.New("no trace file")))
	h.handler = server.NewAuthenticated(h.store, "", []byte("01234567890123456789012345678901"), nil, server.WithTrace(h.store.Tracer()))
	code, body := h.do(h.adminToken, "GET", fmt.Sprintf("/api/v1/tickets/%d/trace", h.own.ID), "")
	if code != http.StatusServiceUnavailable || !strings.Contains(string(body), "unavailable") {
		t.Fatalf("%d %s", code, body)
	}
	// Ticket operations are unaffected.
	if code, body := h.do(h.adminToken, "GET", fmt.Sprintf("/api/v1/tickets/%d", h.own.ID), ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
}

func TestTraceRecordsMutationsOnly(t *testing.T) {
	h, _ := traceHarness(t)
	path := fmt.Sprintf("/api/v1/tickets/%d", h.backlog.ID)
	// A GET and a denied request record nothing.
	h.do(h.adminToken, "GET", path, "")
	h.do(h.workerToken, "PATCH", path, `{"title":"x"}`)
	if n := len(readTrace(t, h, h.adminToken, path+"/trace").Spans); n != 0 {
		t.Fatalf("reads and denied requests recorded %d spans", n)
	}
	// An authorized edit records the request with its actor, then ticket.edit under it.
	if code, body := h.do(h.leadToken, "PATCH", path, `{"title":"Renamed"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	// A refused request ends in error with the message.
	if code, _ := h.do(h.leadToken, "PATCH", fmt.Sprintf("/api/v1/tickets/%d", h.own.ID), `{"title":"Renamed"}`); code != 409 {
		t.Fatalf("edit of a claimed ticket: %d", code)
	}
	spans := readTrace(t, h, h.adminToken, path+"/trace").Spans
	if len(spans) != 2 {
		t.Fatalf("spans: %d", len(spans))
	}
	var req, edit api.TraceSpan
	for _, s := range spans {
		if s.Name == "ticket.edit" {
			edit = s
		} else {
			req = s
		}
	}
	attr := func(s api.TraceSpan, key string) any {
		for _, a := range s.Attributes {
			if a.Key == key {
				return a.Value
			}
		}
		return nil
	}
	if !strings.HasPrefix(req.Name, "PATCH ") || req.Kind != "server" || req.Status != "ok" || attr(req, "awf.actor") != "project/example-project/lead/lead" || attr(req, "awf.actor.role") != "project_lead" || attr(req, "http.response.status_code") != float64(200) || attr(req, "awf.operation") != "editTicket" {
		t.Fatalf("request span: %+v", req)
	}
	if edit.ParentSpanId == nil || *edit.ParentSpanId != req.SpanId || edit.TraceId != req.TraceId {
		t.Fatalf("edit is not a child of the request: %+v", edit)
	}
	refused := readTrace(t, h, h.adminToken, fmt.Sprintf("/api/v1/tickets/%d/trace", h.own.ID)).Spans
	if len(refused) != 2 {
		t.Fatalf("refused spans: %d", len(refused))
	}
	for _, s := range refused {
		if s.Status != "error" || s.StatusMessage == nil || !strings.Contains(*s.StatusMessage, "backlog") {
			t.Fatalf("refused span should carry the error: %+v", s)
		}
	}
}

func TestTraceCreateTicketGetsNewID(t *testing.T) {
	h, _ := traceHarness(t)
	code, body := h.do(h.adminToken, "POST", "/api/v1/tickets", `{"title":"New"}`)
	if code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	var created api.Ticket
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	spans := readTrace(t, h, h.adminToken, fmt.Sprintf("/api/v1/tickets/%d/trace", created.Id)).Spans
	names := map[string]bool{}
	for _, s := range spans {
		names[s.Name] = true
	}
	if !names["POST /api/v1/tickets"] || !names["ticket.create"] {
		t.Fatalf("spans: %v", names)
	}
}

func TestTraceOpensTheTicketTraceAndParentsRequests(t *testing.T) {
	h, _ := traceHarness(t)
	path := fmt.Sprintf("/api/v1/tickets/%d", h.backlog.ID)
	// Before the first dispatch or transition a ticket has no root: the edit starts its own small trace.
	if code, body := h.do(h.leadToken, "PATCH", path, `{"title":"Renamed"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	// The lead moves the undispatched ticket out of the backlog: that request opens the ticket's trace.
	if code, body := h.do(h.adminToken, "POST", path+"/transitions", `{}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	spans := readTrace(t, h, h.adminToken, path+"/trace").Spans
	var root, backlog, next api.TraceSpan
	for _, s := range spans {
		switch s.Name {
		case "ticket":
			root = s
		case "ticket.stage":
			if backlog.SpanId == "" {
				backlog = s
			} else {
				next = s
			}
		}
	}
	if root.SpanId == "" || root.ParentSpanId != nil || backlog.SpanId == "" || next.SpanId == "" {
		t.Fatalf("expected a root and two stages: %+v", spans)
	}
	if backlog.ParentSpanId == nil || *backlog.ParentSpanId != root.SpanId || next.ParentSpanId == nil || *next.ParentSpanId != root.SpanId || backlog.EndTime == nil {
		t.Fatalf("backlog %+v next %+v", backlog, next)
	}
	var edit, transition api.TraceSpan
	for _, s := range spans {
		if strings.HasPrefix(s.Name, "PATCH ") {
			edit = s
		}
		if strings.HasSuffix(s.Name, "/transitions") {
			transition = s
		}
	}
	if edit.TraceId == root.TraceId {
		t.Fatal("the edit before dispatch keeps its own trace")
	}
	if transition.ParentSpanId == nil || *transition.ParentSpanId != backlog.SpanId || transition.TraceId != root.TraceId {
		t.Fatalf("the transition must hang under the backlog stage that was open when it arrived: %+v", transition)
	}
}
