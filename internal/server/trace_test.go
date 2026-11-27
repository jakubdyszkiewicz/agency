package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agency/internal/api"
	"agency/internal/server"
	"agency/internal/tracing"
	"agency/internal/workflow"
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

// traceAttr returns the value of an attribute of s, or nil.
func traceAttr(s api.TraceSpan, key string) any {
	for _, a := range s.Attributes {
		if a.Key == key {
			return a.Value
		}
	}
	return nil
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
	if !strings.HasPrefix(req.Name, "PATCH ") || req.Kind != "server" || req.Status != "ok" || traceAttr(req, "agency.actor") != "project/example-project/lead/lead" || traceAttr(req, "agency.actor.role") != "project_lead" || traceAttr(req, "http.response.status_code") != float64(200) || traceAttr(req, "agency.operation") != "editTicket" {
		t.Fatalf("request span: %+v", req)
	}
	if edit.ParentSpanId == nil || *edit.ParentSpanId != req.SpanId || edit.TraceId != req.TraceId {
		t.Fatalf("edit is not a child of the request: %+v", edit)
	}
	// A refused request (4xx) is not an error of Agency: per the OpenTelemetry
	// HTTP semantic conventions its server span leaves the status unset, and
	// the reason stays visible in agency.response.message.
	refused := readTrace(t, h, h.adminToken, fmt.Sprintf("/api/v1/tickets/%d/trace", h.own.ID)).Spans
	if len(refused) != 2 {
		t.Fatalf("refused spans: %d", len(refused))
	}
	for _, s := range refused {
		if s.Kind != "server" {
			continue
		}
		msg, _ := traceAttr(s, "agency.response.message").(string)
		if s.Status != "unset" || traceAttr(s, "http.response.status_code") != float64(409) || traceAttr(s, "error.type") != nil || !strings.Contains(msg, "backlog") {
			t.Fatalf("refused request span should be unset with the message: %+v", s)
		}
	}
}

// TestTraceTransitionRefusedForDeliveryIsNotAnError is the regression test
// for a worker's transition answered 409 because Agency is delivering a message
// to it: an expected refusal that tells the agent what to do, not a failure.
// Neither the request span nor ticket.transition may end with status error.
func TestTraceTransitionRefusedForDeliveryIsNotAnError(t *testing.T) {
	h, _ := traceHarness(t)
	own := fmt.Sprintf("/api/v1/tickets/%d", h.own.ID)
	if code, body := h.do(h.leadToken, "POST", own+"/messages", `{"body":"Also handle empty input."}`); code != 201 {
		t.Fatalf("message: %d %s", code, body)
	}
	code, body := h.do(h.workerToken, "POST", own+"/transitions", `{}`)
	if code != 409 || !strings.Contains(string(body), "delivering a message") {
		t.Fatalf("transition while a message is delivered: %d %s", code, body)
	}
	var req, transition *api.TraceSpan
	spans := readTrace(t, h, h.adminToken, own+"/trace").Spans
	for i, s := range spans {
		switch {
		case s.Name == "POST /api/v1/tickets/{id}/transitions":
			req = &spans[i]
		case s.Name == "ticket.transition":
			transition = &spans[i]
		}
	}
	if req == nil || transition == nil {
		t.Fatalf("spans: %+v", spans)
	}
	for _, s := range spans {
		if s.Status == "error" {
			t.Errorf("span %s ended with status error: %s", s.Name, *s.StatusMessage)
		}
	}
	if msg, _ := traceAttr(*req, "agency.response.message").(string); traceAttr(*req, "http.response.status_code") != float64(409) || !strings.Contains(msg, "delivering a message") {
		t.Errorf("request span keeps the status code and the message: %+v", *req)
	}
	if traceAttr(*transition, "agency.transition.outcome") != "refused" || traceAttr(*transition, "error.type") != nil || traceAttr(*req, "error.type") != nil {
		t.Errorf("ticket.transition records the outcome: %+v", *transition)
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

// TestTraceTransitionWaitingForHumanIsNotAnError covers a transition answered
// 422 because it waits for a human gate, a routine workflow outcome like a
// transition handed to the reviewer or a pull request Agency now watches (all are
// VerificationFailure waiting_for_* answers). No span of it is an error.
func TestTraceTransitionWaitingForHumanIsNotAnError(t *testing.T) {
	h, _ := traceHarness(t)
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	w := c.Spec.Workflows["feature"]
	w.Stages[0].Verification = workflow.Verification{Gates: []workflow.Gate{{Name: "design-approved"}}}
	c.Spec.Workflows["feature"] = w
	if _, err := h.store.Apply(h.ctx, c); err != nil {
		t.Fatal(err)
	}
	own := fmt.Sprintf("/api/v1/tickets/%d", h.own.ID)
	code, body := h.do(h.workerToken, "POST", own+"/transitions", `{}`)
	if code != 422 || !strings.Contains(string(body), "waiting_for_human") {
		t.Fatalf("transition to a gated stage: %d %s", code, body)
	}
	spans := readTrace(t, h, h.adminToken, own+"/trace").Spans
	var req *api.TraceSpan
	for i, s := range spans {
		if s.Status == "error" {
			t.Errorf("span %s ended with status error: %s", s.Name, *s.StatusMessage)
		}
		if s.Name == "POST /api/v1/tickets/{id}/transitions" {
			req = &spans[i]
		}
	}
	if req == nil {
		t.Fatalf("no request span: %+v", spans)
	}
	if msg, _ := traceAttr(*req, "agency.response.message").(string); traceAttr(*req, "error.type") != nil || traceAttr(*req, "http.response.status_code") != float64(422) || !strings.Contains(msg, "human approval required") {
		t.Errorf("request span keeps the status code and the message: %+v", *req)
	}
	for _, s := range spans {
		if s.Name == "ticket.transition" && (traceAttr(s, "agency.transition.outcome") != "waiting_for_human" || traceAttr(s, "error.type") != nil) {
			t.Errorf("ticket.transition records the outcome: %+v", s)
		}
	}
}

// TestTraceServerErrorIsAnError guards the other side of the status rule: a
// 5xx answer is a failure of Agency and its request span ends with status error.
func TestTraceServerErrorIsAnError(t *testing.T) {
	h, rec := traceHarness(t)
	path := fmt.Sprintf("/api/v1/tickets/%d", h.backlog.ID)
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	code, body := h.do(h.adminToken, "PATCH", path, `{"title":"Renamed"}`)
	if code < 500 {
		t.Fatalf("edit with the ticket database closed: %d %s", code, body)
	}
	if err := rec.Flush(h.ctx); err != nil {
		t.Fatal(err)
	}
	page, err := rec.Spans(h.ctx, h.backlog.ID, tracing.Query{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range page.Spans {
		if s.Kind != "server" {
			continue
		}
		found = true
		if s.Status != "error" || s.StatusMessage == "" {
			t.Errorf("5xx request span should be an error: %+v", s)
		}
		if v, _ := s.Attr("error.type"); v.String() != fmt.Sprint(code) {
			t.Errorf("error.type is the status code: %+v", s)
		}
	}
	if !found {
		t.Fatalf("no request span: %+v", page.Spans)
	}
}
