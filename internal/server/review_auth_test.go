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

func TestReviewOperationAuthorization(t *testing.T) {
	ctx := context.Background()
	key := []byte("01234567890123456789012345678901")
	s, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data, err := os.ReadFile("../workflow/testdata/guidance.yaml")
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
		req := httptest.NewRequest(method, fmt.Sprintf("/api/v1/tickets/%d/reviews%s", ticket.ID, suffix), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	finding := `{"severity":"blocking","title":"t","body":"b"}`
	// 404 means the caller passed authorization and the review does not exist.
	for name, tc := range map[string]struct {
		token, method, suffix, body string
		want                        int
	}{
		"agent lists reviews":             {agent("ticket:read"), "GET", "", "", 200},
		"admin lists reviews":             {admin("tickets:read"), "GET", "", "", 200},
		"agent without scope lists":       {agent("attachments:read"), "GET", "", "", 403},
		"reviewer scope creates findings": {agent("ticket:review"), "POST", "/r1/findings", finding, 404},
		"old token cannot add findings":   {agent("ticket:read ticket:transition"), "POST", "/r1/findings", finding, 403},
		"admin cannot add findings":       {admin("tickets:manage guards:approve"), "POST", "/r1/findings", finding, 403},
		"agent cannot edit":               {agent("ticket:read"), "PATCH", "/r1/findings/1", `{"title":"x"}`, 403},
		"agent can edit with scope":       {agent("ticket:review"), "PATCH", "/r1/findings/1", `{"title":"x"}`, 404},
		"agent cannot reply without":      {agent("ticket:transition"), "POST", "/r1/findings/1/replies", `{"action":"fixed"}`, 403},
		"admin cannot reply":              {admin("tickets:manage"), "POST", "/r1/findings/1/replies", `{"action":"fixed"}`, 403},
		"agent cannot submit without":     {agent("ticket:read"), "POST", "/r1/submit", `{}`, 403},
		"agent submit passes auth":        {agent("ticket:review"), "POST", "/r1/submit", `{}`, 404},
		"agent cannot decide":             {agent("ticket:review ticket:read"), "POST", "/r1/findings/1/decision", `{"decision":"dismiss"}`, 403},
		"admin needs guards:approve":      {admin("tickets:manage"), "POST", "/r1/findings/1/decision", `{"decision":"dismiss"}`, 403},
		"admin decides":                   {admin("guards:approve"), "POST", "/r1/findings/1/decision", `{"decision":"dismiss"}`, 404},
		"invalid decision is rejected":    {admin("guards:approve"), "POST", "/r1/findings/1/decision", `{"decision":"maybe"}`, 400},
		"agent cannot delete":             {agent("ticket:read"), "DELETE", "/r1/findings/1", "", 403},
	} {
		if got := call(tc.token, tc.method, tc.suffix, tc.body); got != tc.want {
			t.Errorf("%s: got %d, want %d", name, got, tc.want)
		}
	}
	if call(agent("ticket:read"), "GET", "", "") != 200 || call(agent("ticket:read"), "GET", "/r1", "") != 404 {
		t.Fatal("review reads")
	}
}
