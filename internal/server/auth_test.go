package server_test

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/auth"
	"agency/internal/server"
	"agency/internal/tickets"
)

func TestAuthenticatedScopes(t *testing.T) {
	key := []byte("01234567890123456789012345678901")
	store, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := server.NewAuthenticated(store, "", key, nil)
	token := func(role, subject, scope string) string {
		t.Helper()
		now := time.Now().Unix()
		v, e := auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: subject, Role: role, Scope: scope, IssuedAt: now, ExpiresAt: now + 3600, ID: "test"})
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	for _, tc := range []struct {
		name, method, path, body, token string
		status                          int
	}{
		{"missing", "GET", "/api/v1/board", "", "", 401},
		{"invalid", "GET", "/api/v1/board", "", "not-a-jwt", 401},
		{"admin allowed", "GET", "/api/v1/board", "", token("admin", "admin/alice", "tickets:read projects:read"), 200},
		{"admin missing scope", "GET", "/api/v1/board", "", token("admin", "admin/alice", "tickets:read"), 403},
		{"read cannot write", "POST", "/api/v1/tickets", `{"title":"x"}`, token("admin", "admin/alice", "tickets:read"), 403},
		{"lead without a session", "GET", "/api/v1/board", "", token("project_lead", "project/p/lead/a", "tickets:read projects:read"), 401},
		{"role subject mismatch", "GET", "/api/v1/board", "", token("admin", "project/p/ticket/1/agent/a", "tickets:read projects:read"), 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status %d want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
		})
	}
}
