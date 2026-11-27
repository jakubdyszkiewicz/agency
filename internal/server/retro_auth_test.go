package server_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"

	"agency/internal/api"
	"agency/internal/auth"
	"agency/internal/tickets"
)

// The project-wide retro list is for admins and the project's own lead.
func TestProjectRetroListAuthorization(t *testing.T) {
	h := newLeadHarness(t)
	if _, err := h.store.SubmitRetro(h.ctx, h.own.ID, tickets.Caller{Role: tickets.RoleAdmin, Subject: "admin/alice"}, "Own project retro."); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SubmitRetro(h.ctx, h.foreign.ID, tickets.Caller{Role: tickets.RoleAdmin, Subject: "admin/alice"}, "Other project retro."); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	noRead, err := auth.Sign([]byte("01234567890123456789012345678901"), auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("admin", "bob"), Role: "admin", Scope: "projects:read", IssuedAt: now, ExpiresAt: now + 3600, ID: "b"})
	if err != nil {
		t.Fatal(err)
	}
	own := "/api/v1/projects/example-project/retros"
	for _, tc := range []struct {
		name, token, path string
		status, count     int
	}{
		{"admin lists", h.adminToken, own, 200, 1},
		{"admin lists another project", h.adminToken, "/api/v1/projects/other/retros", 200, 1},
		{"admin without tickets:read", noRead, own, 403, 0},
		{"admin unknown project", h.adminToken, "/api/v1/projects/missing/retros", 404, 0},
		{"lead lists its project", h.leadToken, own, 200, 1},
		{"lead for another project reads as not found", h.leadToken, "/api/v1/projects/other/retros", 404, 0},
		{"worker is refused", h.workerToken, own, 403, 0},
		{"since filters", h.adminToken, own + "?since=" + url.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339)), 200, 0},
		{"since in the past keeps them", h.leadToken, own + "?since=2000-01-01T00:00:00Z", 200, 1},
		{"malformed since", h.adminToken, own + "?since=yesterday", 400, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := h.do(tc.token, "GET", tc.path, "")
			if code != tc.status {
				t.Fatalf("status %d want %d: %s", code, tc.status, body)
			}
			if tc.status != 200 {
				return
			}
			var list []api.ProjectRetro
			if err := json.Unmarshal(body, &list); err != nil || len(list) != tc.count {
				t.Fatalf("list: %s %v", body, err)
			}
			for _, r := range list {
				if r.TicketTitle == "" || r.TicketWorkflow != "feature" || r.Body == "" {
					t.Fatal(fmt.Sprintf("incomplete: %+v", r))
				}
			}
		})
	}
}
