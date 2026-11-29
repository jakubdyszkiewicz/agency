package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/api"
	"agency/internal/auth"
	"agency/internal/server"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

type leadHarness struct {
	t                  *testing.T
	ctx                context.Context
	store              *tickets.Store
	handler            http.Handler
	own, foreign       tickets.Ticket
	backlog, otherBack tickets.Ticket
	session            tickets.LeadSession
	leadToken          string
	workerToken        string
	adminToken         string
}

func newLeadHarness(t *testing.T) *leadHarness {
	t.Helper()
	ctx := context.Background()
	key := "01234567890123456789012345678901"
	t.Setenv("AGENCY_SIGNING_KEY", key)
	store, err := tickets.Open(filepath.Join(t.TempDir(), "lead.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	h := &leadHarness{t: t, ctx: ctx, store: store, handler: server.NewAuthenticated(store, "", []byte(key), nil)}
	for _, name := range []string{"example-project", "other"} {
		c, err := workflow.Parse(strings.NewReader(strings.Replace(string(data), "project: example-project", "project: "+name, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Apply(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(project string, claim bool) tickets.Ticket {
		v, err := store.Create(ctx, tickets.CreateInput{Title: "ticket in " + project, Project: project, Workflow: "feature"})
		if err != nil {
			t.Fatal(err)
		}
		if claim {
			if v, err = store.Claim(ctx, v.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws", AgentID: "dev-" + project, AuthSessionID: "binding-" + project}); err != nil {
				t.Fatal(err)
			}
			if v, err = store.TransitionAs(ctx, v.ID, "", "dev-"+project); err != nil {
				t.Fatal(err)
			}
		}
		return v
	}
	h.own, h.foreign, h.backlog, h.otherBack = mk("example-project", true), mk("other", true), mk("example-project", false), mk("other", false)
	h.session = h.startLead("lead-agent")
	// The other project has a lead too, so a token for it would be valid.
	if r, err := store.ReserveLead(ctx, "other", "admin/alice", "http://agency.test", false); err != nil {
		t.Fatal(err)
	} else if err := store.MarkLeadLaunching(ctx, r.Session.ID, "host", "ws"); err != nil {
		t.Fatal(err)
	} else if err := store.ActivateLead(ctx, r.Session.ID, "host", "ws", "lead-other"); err != nil {
		t.Fatal(err)
	}
	h.leadToken = h.leadTokenFor("example-project", h.session.ID)
	var err2 error
	if h.workerToken, err2 = tickets.AgentToken("example-project", h.own.ID, "developer", "binding-example-project"); err2 != nil {
		t.Fatal(err2)
	}
	now := time.Now().Unix()
	if h.adminToken, err2 = auth.Sign([]byte(key), auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("admin", "alice"), Role: "admin", Scope: auth.FullAdminScopes, IssuedAt: now, ExpiresAt: now + 3600, ID: "a"}); err2 != nil {
		t.Fatal(err2)
	}
	return h
}

func (h *leadHarness) startLead(agentID string) tickets.LeadSession {
	r, err := h.store.ReserveLead(h.ctx, "example-project", "admin/alice", "http://agency.test", true)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.store.MarkLeadLaunching(h.ctx, r.Session.ID, "host", "main"); err != nil {
		h.t.Fatal(err)
	}
	if err := h.store.ActivateLead(h.ctx, r.Session.ID, "host", "main", agentID); err != nil {
		h.t.Fatal(err)
	}
	return r.Session
}

func (h *leadHarness) leadTokenFor(project, session string) string {
	token, err := tickets.LeadToken(project, "lead", session)
	if err != nil {
		h.t.Fatal(err)
	}
	return token
}

func (h *leadHarness) do(token, method, path, body string, headers ...string) (int, []byte) {
	h.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func TestLeadTokenCarriesOnlyProjectScopes(t *testing.T) {
	h := newLeadHarness(t)
	claims, ok := auth.Peek(h.leadToken)
	if !ok || claims.Role != "project_lead" || claims.Subject != "project/example-project/lead/lead" || claims.Scope != "projects:read tickets:read tickets:manage workers:manage" || claims.SessionID != h.session.ID {
		t.Fatalf("claims: %+v", claims)
	}
	// Scopes the role may not hold, or a subject of another shape, are refused.
	key := []byte("01234567890123456789012345678901")
	sign := func(role, subject, scope string) string {
		now := time.Now().Unix()
		v, err := auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: subject, Role: role, Scope: scope, IssuedAt: now, ExpiresAt: now + 3600, ID: "x", SessionID: h.session.ID})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for name, token := range map[string]string{
		"guards scope":      sign("project_lead", "project/example-project/lead/lead", "tickets:read guards:approve"),
		"manage projects":   sign("project_lead", "project/example-project/lead/lead", "projects:manage"),
		"worker scope":      sign("project_lead", "project/example-project/lead/lead", "ticket:transition"),
		"ticket subject":    sign("project_lead", "project/example-project/ticket/1/agent/lead", "tickets:read"),
		"short subject":     sign("project_lead", "project/example-project/lead", "tickets:read"),
		"lead scope worker": sign("project_agent", "project/example-project/ticket/1/agent/developer", "tickets:read"),
	} {
		if code, _ := h.do(token, "GET", "/api/v1/board", ""); code != 401 {
			t.Errorf("%s: status %d", name, code)
		}
	}
}

func TestLeadAuthorizationTable(t *testing.T) {
	h := newLeadHarness(t)
	own, foreign, backlog, otherBack := h.own.ID, h.foreign.ID, h.backlog.ID, h.otherBack.ID
	t.Run("rows", func(t *testing.T) {
		for _, tc := range []struct {
			name, method, path, body string
			status                   int
		}{
			{"board", "GET", "/api/v1/board", "", 200},
			{"own project", "GET", "/api/v1/projects/example-project", "", 200},
			{"other project", "GET", "/api/v1/projects/other", "", 404},
			{"apply", "PUT", "/api/v1/projects", `{"apiVersion":"agency/v1","kind":"Project","metadata":{"project":"example-project"},"spec":{"repository":"github.com/a/b","workflows":{"f":{"stages":[{"name":"a"}]}}}}`, 403},
			{"own ticket", "GET", fmt.Sprintf("/api/v1/tickets/%d", own), "", 200},
			{"other ticket", "GET", fmt.Sprintf("/api/v1/tickets/%d", foreign), "", 404},
			{"missing ticket", "GET", "/api/v1/tickets/9999", "", 404},
			{"other verifications", "GET", fmt.Sprintf("/api/v1/tickets/%d/verifications", foreign), "", 404},
			{"other reviews", "GET", fmt.Sprintf("/api/v1/tickets/%d/reviews", foreign), "", 404},
			{"other pull requests", "GET", fmt.Sprintf("/api/v1/tickets/%d/pull-requests", foreign), "", 404},
			{"other attachments", "GET", fmt.Sprintf("/api/v1/tickets/%d/attachments", foreign), "", 404},
			{"own attachments", "GET", fmt.Sprintf("/api/v1/tickets/%d/attachments", own), "", 200},
			{"upload to other", "POST", fmt.Sprintf("/api/v1/tickets/%d/attachments?filename=a.md", otherBack), "x", 404},
			{"edit other", "PATCH", fmt.Sprintf("/api/v1/tickets/%d", otherBack), `{"title":"x"}`, 404},
			{"edit dispatched", "PATCH", fmt.Sprintf("/api/v1/tickets/%d", own), `{"title":"x"}`, 409},
			{"archive other", "POST", fmt.Sprintf("/api/v1/tickets/%d/archive", otherBack), "", 404},
			{"delete other", "DELETE", fmt.Sprintf("/api/v1/tickets/%d", otherBack), "", 404},
			{"delete foreign", "DELETE", fmt.Sprintf("/api/v1/tickets/%d", foreign), "", 404},
			{"delete missing", "DELETE", "/api/v1/tickets/9999", "", 404},
			{"accept", "POST", fmt.Sprintf("/api/v1/tickets/%d/accept", own), `{"approval_id":"x"}`, 403},
			{"claim", "POST", fmt.Sprintf("/api/v1/tickets/%d/claim", backlog), `{"runtime":"paseo","host_id":"h","agent_id":"a"}`, 403},
			{"begin dispatch", "POST", fmt.Sprintf("/api/v1/tickets/%d/dispatches", backlog), "", 403},
			{"transition", "POST", fmt.Sprintf("/api/v1/tickets/%d/transitions", own), "{}", 403},
			{"resume pr", "POST", fmt.Sprintf("/api/v1/tickets/%d/pull-requests/x/resume", own), "{}", 403},
			{"decide finding", "POST", fmt.Sprintf("/api/v1/tickets/%d/reviews/x/findings/1/decision", own), `{"decision":"dismiss"}`, 403},
			{"dispatch other", "POST", fmt.Sprintf("/api/v1/tickets/%d/dispatch", otherBack), `{"server_url":"http://x","base":"main"}`, 404},
			{"dispatch override provider", "POST", fmt.Sprintf("/api/v1/tickets/%d/dispatch", backlog), `{"server_url":"http://x","base":"main","provider":"codex"}`, 400},
			{"dispatch override mode", "POST", fmt.Sprintf("/api/v1/tickets/%d/dispatch", backlog), `{"server_url":"http://x","base":"main","mode":"bypass"}`, 400},
			{"dispatch override model", "POST", fmt.Sprintf("/api/v1/tickets/%d/dispatch", backlog), `{"server_url":"http://x","base":"main","model":"big"}`, 400},
			{"dispatch override thinking", "POST", fmt.Sprintf("/api/v1/tickets/%d/dispatch", backlog), `{"server_url":"http://x","base":"main","thinking":"max"}`, 400},
			{"get lead", "GET", "/api/v1/projects/example-project/lead", "", 200},
			{"get other lead", "GET", "/api/v1/projects/other/lead", "", 404},
			{"start lead", "POST", "/api/v1/projects/example-project/lead", `{"server_url":"http://x"}`, 403},
			{"stop lead", "DELETE", "/api/v1/projects/example-project/lead", "", 403},
			{"questions", "GET", "/api/v1/questions", "", 200},
			{"questions of another project", "GET", "/api/v1/questions?project=other", "", 403},
			{"ticket questions", "GET", fmt.Sprintf("/api/v1/tickets/%d/questions", own), "", 200},
			{"other ticket questions", "GET", fmt.Sprintf("/api/v1/tickets/%d/questions", foreign), "", 404},
			{"other ticket messages", "GET", fmt.Sprintf("/api/v1/tickets/%d/messages", foreign), "", 404},
			{"answer on other", "POST", fmt.Sprintf("/api/v1/tickets/%d/questions/Q1/answer", foreign), `{"body":"x"}`, 404},
			{"escalate on other", "POST", fmt.Sprintf("/api/v1/tickets/%d/questions/Q1/escalate", foreign), `{"body":"x"}`, 404},
			{"message to other", "POST", fmt.Sprintf("/api/v1/tickets/%d/messages", foreign), `{"body":"x"}`, 404},
			{"lead cannot ask", "POST", fmt.Sprintf("/api/v1/tickets/%d/questions", own), `{"body":"x"}`, 403},
			{"message to own worker", "POST", fmt.Sprintf("/api/v1/tickets/%d/messages", own), `{"body":"hello"}`, 201},
		} {
			t.Run(tc.name, func(t *testing.T) {
				code, body := h.do(h.leadToken, tc.method, tc.path, tc.body)
				if code != tc.status {
					t.Fatalf("status %d want %d: %s", code, tc.status, body)
				}
			})
		}
	})
	t.Run("board is filtered to the project", func(t *testing.T) {
		code, body := h.do(h.leadToken, "GET", "/api/v1/board", "")
		var board api.Board
		if code != 200 || json.Unmarshal(body, &board) != nil || board.Projects == nil || len(*board.Projects) != 1 || (*board.Projects)[0].Metadata.Project != "example-project" {
			t.Fatalf("board: %d %s", code, body)
		}
		for _, ticket := range *board.Tickets {
			if ticket.Project == nil || *ticket.Project != "example-project" {
				t.Fatalf("foreign ticket on the lead's board: %+v", ticket)
			}
		}
		if board.Leads == nil || len(*board.Leads) != 1 || (*board.Leads)[0].Project != "example-project" {
			t.Fatalf("leads: %+v", board.Leads)
		}
	})
	t.Run("create defaults to the project and records the author", func(t *testing.T) {
		code, body := h.do(h.leadToken, "POST", "/api/v1/tickets", `{"title":"From the lead","workflow":"feature"}`)
		var v api.Ticket
		if code != 201 || json.Unmarshal(body, &v) != nil || v.Project == nil || *v.Project != "example-project" || v.CreatedBy == nil || *v.CreatedBy != "project/example-project/lead/lead" {
			t.Fatalf("create: %d %s", code, body)
		}
		if code, body := h.do(h.leadToken, "POST", "/api/v1/tickets", `{"title":"x","project":"other","workflow":"feature"}`); code != 403 {
			t.Fatalf("create in another project: %d %s", code, body)
		}
		if code, body := h.do(h.leadToken, "PATCH", fmt.Sprintf("/api/v1/tickets/%d", v.Id), `{"title":"Edited"}`); code != 200 {
			t.Fatalf("edit: %d %s", code, body)
		}
		if code, body := h.do(h.leadToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/archive", v.Id), ""); code != 200 {
			t.Fatalf("archive: %d %s", code, body)
		}
		if code, body := h.do(h.leadToken, "DELETE", fmt.Sprintf("/api/v1/tickets/%d", v.Id), ""); code != 204 {
			t.Fatalf("delete archived: %d %s", code, body)
		}
		if code, body := h.do(h.adminToken, "GET", fmt.Sprintf("/api/v1/tickets/%d", v.Id), ""); code != 404 {
			t.Fatalf("deleted ticket still readable: %d %s", code, body)
		}
	})
	t.Run("lead deletes a backlog ticket of its project", func(t *testing.T) {
		code, body := h.do(h.leadToken, "POST", "/api/v1/tickets", `{"title":"Created by mistake","workflow":"feature"}`)
		var v api.Ticket
		if code != 201 || json.Unmarshal(body, &v) != nil {
			t.Fatalf("create: %d %s", code, body)
		}
		if code, body := h.do(h.leadToken, "DELETE", fmt.Sprintf("/api/v1/tickets/%d", v.Id), ""); code != 204 {
			t.Fatalf("delete backlog: %d %s", code, body)
		}
		if code, body := h.do(h.adminToken, "GET", fmt.Sprintf("/api/v1/tickets/%d", v.Id), ""); code != 404 {
			t.Fatalf("deleted ticket still readable: %d %s", code, body)
		}
	})
	t.Run("lead uploads and deletes its own attachment", func(t *testing.T) {
		code, body := h.do(h.leadToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/attachments?filename=spec.md", backlog), "# spec")
		var a api.Attachment
		if code != 201 || json.Unmarshal(body, &a) != nil {
			t.Fatalf("upload: %d %s", code, body)
		}
		path := fmt.Sprintf("/api/v1/tickets/%d/attachments/%d", backlog, a.Id)
		if code, body := h.do(h.leadToken, "GET", path, "", "Range", "bytes=2-"); code != 206 || string(body) != "spec" {
			t.Fatalf("range: %d %s", code, body)
		}
		if code, body := h.do(h.leadToken, "DELETE", path, ""); code != 204 {
			t.Fatalf("delete: %d %s", code, body)
		}
	})
}

func TestLeadTokenDiesWithItsSession(t *testing.T) {
	h := newLeadHarness(t)
	path := fmt.Sprintf("/api/v1/tickets/%d", h.own.ID)
	if code, _ := h.do(h.leadToken, "GET", path, ""); code != 200 {
		t.Fatalf("before: %d", code)
	}
	second := h.startLead("lead-agent-2")
	if code, _ := h.do(h.leadToken, "GET", path, ""); code != 401 {
		t.Fatalf("token of a replaced session: %d", code)
	}
	fresh := h.leadTokenFor("example-project", second.ID)
	if code, _ := h.do(fresh, "GET", path, ""); code != 200 {
		t.Fatalf("token of the new session: %d", code)
	}
	if _, err := h.store.StopLead(h.ctx, "example-project", "admin/alice"); err != nil {
		t.Fatal(err)
	}
	if code, _ := h.do(fresh, "GET", path, ""); code != 401 {
		t.Fatalf("token of a stopped session: %d", code)
	}
	// A token for another project's session name does not authenticate here.
	if code, _ := h.do(h.leadTokenFor("other", second.ID), "GET", path, ""); code != 401 {
		t.Fatalf("token with a foreign session: %d", code)
	}
}

func TestWorkerAndAdminRoles(t *testing.T) {
	h := newLeadHarness(t)
	own, foreign := h.own.ID, h.foreign.ID
	// The worker asks, cannot answer, cannot interrupt, cannot read the board.
	for _, tc := range []struct {
		name, token, method, path, body string
		status                          int
	}{
		{"worker board", h.workerToken, "GET", "/api/v1/board", "", 403},
		{"worker interrupt", h.workerToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/messages", own), `{"body":"stop","interrupt":true}`, 403},
		{"worker answers", h.workerToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions/Q1/answer", own), `{"body":"x"}`, 403},
		{"worker escalates", h.workerToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions/Q1/escalate", own), `{"body":"x"}`, 403},
		{"worker asks elsewhere", h.workerToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions", foreign), `{"body":"x"}`, 403},
		{"worker lists all questions", h.workerToken, "GET", "/api/v1/questions", "", 403},
		{"worker edits", h.workerToken, "PATCH", fmt.Sprintf("/api/v1/tickets/%d", own), `{"title":"x"}`, 403},
		{"worker starts a lead", h.workerToken, "POST", "/api/v1/projects/example-project/lead", `{"server_url":"http://x"}`, 403},
		{"admin asks", h.adminToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions", own), `{"body":"x"}`, 403},
		{"admin escalates", h.adminToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions/Q1/escalate", own), `{"body":"x"}`, 403},
		{"worker asks", h.workerToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions", own), `{"body":"Which wins?"}`, 201},
		{"worker reads its questions", h.workerToken, "GET", fmt.Sprintf("/api/v1/tickets/%d/questions", own), "", 200},
		{"worker transition is blocked", h.workerToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/transitions", own), "{}", 409},
		{"worker messages the lead", h.workerToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/messages", own), `{"body":"fyi"}`, 201},
		{"worker reads messages", h.workerToken, "GET", fmt.Sprintf("/api/v1/tickets/%d/messages", own), "", 200},
		{"admin lists questions", h.adminToken, "GET", "/api/v1/questions?status=open", "", 200},
		{"admin answers", h.adminToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions/Q1/answer", own), `{"body":"The design."}`, 200},
		{"admin messages the worker", h.adminToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/messages", own), `{"body":"hello","interrupt":true}`, 201},
		{"admin edits a backlog ticket", h.adminToken, "PATCH", fmt.Sprintf("/api/v1/tickets/%d", h.backlog.ID), `{"description":"d"}`, 200},
		{"admin reads the lead", h.adminToken, "GET", "/api/v1/projects/example-project/lead", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := h.do(tc.token, tc.method, tc.path, tc.body)
			if code != tc.status {
				t.Fatalf("status %d want %d: %s", code, tc.status, body)
			}
		})
	}
}

func TestGetLeadReportsNoRunningLeadAsState(t *testing.T) {
	h := newLeadHarness(t)
	if code, body := h.do(h.adminToken, "DELETE", "/api/v1/projects/example-project/lead", ""); code != 200 {
		t.Fatalf("stop: %d %s", code, body)
	}
	code, body := h.do(h.adminToken, "GET", "/api/v1/projects/example-project/lead", "")
	var state api.LeadState
	if code != 200 || json.Unmarshal(body, &state) != nil || !state.Configured || state.Session != nil || state.Recent == nil || len(*state.Recent) == 0 {
		t.Fatalf("lead without a session: %d %s", code, body)
	}
	code, body = h.do(h.adminToken, "DELETE", "/api/v1/projects/example-project/lead", "")
	if code != 404 || !strings.Contains(string(body), "no lead is running") || strings.Contains(string(body), "ticket") {
		t.Fatalf("second stop: %d %s", code, body)
	}
	if code, body := h.do(h.adminToken, "GET", "/api/v1/projects/missing/lead", ""); code != 404 {
		t.Fatalf("unknown project: %d %s", code, body)
	}
}

// A worker's credential belongs to one session: once the ticket's agent is
// replaced, the old credential can no longer ask, message or read.
func TestReplacedWorkerCredentialIsRefused(t *testing.T) {
	h := newLeadHarness(t)
	own := h.own.ID
	ask := func(token string) int {
		code, _ := h.do(token, "POST", fmt.Sprintf("/api/v1/tickets/%d/questions", own), `{"body":"Which wins?"}`)
		return code
	}
	send := func(token string) int {
		code, _ := h.do(token, "POST", fmt.Sprintf("/api/v1/tickets/%d/messages", own), `{"body":"FYI"}`)
		return code
	}
	list := func(token string) int {
		code, _ := h.do(token, "GET", fmt.Sprintf("/api/v1/tickets/%d/messages", own), "")
		return code
	}
	if code := send(h.workerToken); code != 201 && code != 200 {
		t.Fatalf("current worker sends: %d", code)
	}
	if _, err := h.store.Claim(h.ctx, own, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws", AgentID: "dev-2", Handoff: true, AuthSessionID: "binding-2"}); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func(string) int{"ask": ask, "send": send, "list": list} {
		if code := call(h.workerToken); code != 403 {
			t.Fatalf("%s with the replaced credential: %d", name, code)
		}
	}
	fresh, err := tickets.AgentToken("example-project", own, "developer", "binding-2")
	if err != nil {
		t.Fatal(err)
	}
	if code := list(fresh); code != 200 {
		t.Fatalf("the new session lists: %d", code)
	}
}

func TestRetroAuthorization(t *testing.T) {
	h := newLeadHarness(t)
	own, foreign := h.own.ID, h.foreign.ID
	ownPath := fmt.Sprintf("/api/v1/tickets/%d/retros", own)
	otherWorker, err := tickets.AgentToken("other", foreign, "developer", "binding-other")
	if err != nil {
		t.Fatal(err)
	}
	staleWorker, err := tickets.AgentToken("example-project", own, "developer", "binding-old")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token, method, path, body string
		status                          int
	}{
		{"lead cannot submit", h.leadToken, "POST", ownPath, `{"body":"x"}`, 403},
		{"worker of another ticket cannot submit", otherWorker, "POST", ownPath, `{"body":"x"}`, 403},
		{"released session cannot submit", staleWorker, "POST", ownPath, `{"body":"x"}`, 403},
		{"worker submits", h.workerToken, "POST", ownPath, `{"body":"The prompt was unclear."}`, 201},
		{"worker cannot list", h.workerToken, "GET", ownPath, "", 403},
		{"admin submits", h.adminToken, "POST", ownPath, `{"body":"Operator note."}`, 201},
		{"empty body is rejected", h.adminToken, "POST", ownPath, `{"body":""}`, 400},
		{"whitespace body is rejected", h.adminToken, "POST", ownPath, `{"body":"  \n "}`, 400},
		{"oversized body is rejected", h.adminToken, "POST", ownPath, `{"body":"` + strings.Repeat("x", tickets.MaxRetroText+1) + `"}`, 400},
		{"unknown field is rejected", h.adminToken, "POST", ownPath, `{"body":"x","stage":"done"}`, 400},
		{"admin lists", h.adminToken, "GET", ownPath, "", 200},
		{"lead lists its project", h.leadToken, "GET", ownPath, "", 200},
		{"lead gets not found for another project", h.leadToken, "GET", fmt.Sprintf("/api/v1/tickets/%d/retros", foreign), "", 404},
		{"admin submits on another project", h.adminToken, "POST", fmt.Sprintf("/api/v1/tickets/%d/retros", foreign), `{"body":"x"}`, 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := h.do(tc.token, tc.method, tc.path, tc.body)
			if code != tc.status {
				t.Fatalf("status %d want %d: %s", code, tc.status, body)
			}
		})
	}
	code, body := h.do(h.leadToken, "GET", ownPath, "")
	var list []api.TicketRetro
	if err := json.Unmarshal(body, &list); code != 200 || err != nil || len(list) != 2 || list[0].Label != "R1" || list[0].AgentName == nil || *list[0].AgentName != "developer" || list[1].Label != "R2" {
		t.Fatalf("list: %d %s %v", code, body, err)
	}
	count := func(token string) *int {
		code, body := h.do(token, "GET", fmt.Sprintf("/api/v1/tickets/%d", own), "")
		var v api.Ticket
		if code != 200 || json.Unmarshal(body, &v) != nil {
			t.Fatalf("get: %d %s", code, body)
		}
		return v.RetroCount
	}
	if n := count(h.adminToken); n == nil || *n != 2 {
		t.Fatalf("admin count: %v", n)
	}
	if n := count(h.leadToken); n == nil || *n != 2 {
		t.Fatalf("lead count: %v", n)
	}
	if n := count(h.workerToken); n != nil {
		t.Fatalf("worker count: %v", *n)
	}
}
