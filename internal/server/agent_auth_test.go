package server_test

import (
	"context"
	"fmt"
	"net/http"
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

func TestAgentTokenCannotCrossAssignmentOrUseReplacedSession(t *testing.T) {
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
	in := tickets.ClaimInput{Runtime: "paseo", HostID: "host", AgentID: "runtime-a", AuthSessionID: "binding-a"}
	if _, err := s.Claim(ctx, ticket.ID, in); err != nil {
		t.Fatal(err)
	}
	mk := func(name, binding string, id int64) string {
		now := time.Now().Unix()
		token, e := auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("project", c.Metadata.Project, "ticket", fmt.Sprint(id), "agent", name), Role: "project_agent", Scope: "ticket:read", IssuedAt: now, ExpiresAt: now + 3600, ID: "test", SessionID: binding})
		if e != nil {
			t.Fatal(e)
		}
		return token
	}
	h := server.NewAuthenticated(s, "", key, nil)
	request := func(token, path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	path := fmt.Sprintf("/api/v1/tickets/%d", ticket.ID)
	token := mk("developer", "binding-a", ticket.ID)
	if code := request(token, path); code != 200 {
		t.Fatalf("current agent: %d", code)
	}
	if code := request(token, fmt.Sprintf("/api/v1/tickets/%d", ticket.ID+1)); code != 403 {
		t.Fatalf("cross-ticket: %d", code)
	}
	if code := request(mk("tester", "binding-a", ticket.ID), path); code != 403 {
		t.Fatalf("wrong named agent: %d", code)
	}
	in.AgentID, in.AuthSessionID, in.Handoff = "runtime-b", "binding-b", true
	if _, err := s.Claim(ctx, ticket.ID, in); err != nil {
		t.Fatal(err)
	}
	if code := request(token, path); code != 403 {
		t.Fatalf("replaced session: %d", code)
	}
	if code := request(mk("developer", "binding-b", ticket.ID), path); code != 200 {
		t.Fatalf("replacement session: %d", code)
	}
}
