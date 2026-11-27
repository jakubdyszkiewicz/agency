package server_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/auth"
	"agency/internal/server"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

func TestPullRequestOperationAuthorization(t *testing.T) {
	ctx := context.Background()
	key := []byte("01234567890123456789012345678901")
	s, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data, err := os.ReadFile("../../examples/agency-workflow-pull-request.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "test", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", AgentID: "runtime-a", AuthSessionID: "binding-a"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	agent := func(scope string) string {
		token, e := auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("project", c.Metadata.Project, "ticket", fmt.Sprint(ticket.ID), "agent", "developer"), Role: "project_agent", Scope: scope, IssuedAt: now, ExpiresAt: now + 3600, ID: "t", SessionID: "binding-a"})
		if e != nil {
			t.Fatal(e)
		}
		return token
	}
	admin := func(scope string) string {
		token, e := auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("admin", "ops"), Role: "admin", Scope: scope, IssuedAt: now, ExpiresAt: now + 3600, ID: "t"})
		if e != nil {
			t.Fatal(e)
		}
		return token
	}
	h := server.NewAuthenticated(s, "", key, nil)
	call := func(token, method, suffix, body string) int {
		req := httptest.NewRequest(method, fmt.Sprintf("/api/v1/tickets/%d/pull-requests%s", ticket.ID, suffix), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	// 404 means the caller passed authorization and the watch does not exist.
	for name, tc := range map[string]struct {
		token, method, suffix, body string
		want                        int
	}{
		"agent lists":                   {agent("ticket:read"), "GET", "", "", 200},
		"admin lists":                   {admin("tickets:read"), "GET", "", "", 200},
		"agent without scope lists":     {agent("attachments:read"), "GET", "", "", 403},
		"admin without scope lists":     {admin("projects:read"), "GET", "", "", 403},
		"agent gets":                    {agent("ticket:read"), "GET", "/p1", "", 404},
		"admin gets":                    {admin("tickets:read"), "GET", "/p1", "", 404},
		"agent escalates":               {agent("ticket:transition"), "POST", "/p1/escalate", `{"message":"help"}`, 404},
		"agent needs ticket:transition": {agent("ticket:read ticket:review"), "POST", "/p1/escalate", `{"message":"help"}`, 403},
		"admin cannot escalate":         {admin("tickets:manage guards:approve tickets:read"), "POST", "/p1/escalate", `{"message":"help"}`, 403},
		"escalation needs a message":    {agent("ticket:transition"), "POST", "/p1/escalate", `{}`, 400},
		"admin resumes":                 {admin("guards:approve"), "POST", "/p1/resume", `{"rounds":2,"message":"go"}`, 404},
		"admin needs guards:approve":    {admin("tickets:manage"), "POST", "/p1/resume", `{}`, 403},
		"agent cannot resume":           {agent("ticket:read ticket:transition ticket:review"), "POST", "/p1/resume", `{}`, 403},
		"invalid rounds are rejected":   {admin("guards:approve"), "POST", "/p1/resume", `{"rounds":0}`, 400},
		"too many rounds":               {admin("guards:approve"), "POST", "/p1/resume", `{"rounds":101}`, 400},
	} {
		if got := call(tc.token, tc.method, tc.suffix, tc.body); got != tc.want {
			t.Errorf("%s: got %d, want %d", name, got, tc.want)
		}
	}
}
