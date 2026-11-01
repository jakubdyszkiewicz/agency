package server_test

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"awf/internal/server"
	"awf/internal/tickets"
)

func TestInvalidRequests(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := server.New(store)
	for _, tt := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"empty title", "POST", "/api/v1/tickets", `{"title":"  "}`, 400},
		{"missing title", "POST", "/api/v1/tickets", `{}`, 400},
		{"invalid JSON", "POST", "/api/v1/tickets", `{`, 400},
		{"null", "POST", "/api/v1/tickets", `null`, 400},
		{"unknown field", "POST", "/api/v1/tickets", `{"title":"test","typo":true}`, 400},
		{"multiple objects", "POST", "/api/v1/tickets", `{"title":"test"} {}`, 400},
		{"oversized", "POST", "/api/v1/tickets", `{"title":"` + strings.Repeat("a", 1<<20) + `"}`, 400},
		{"invalid ID", "DELETE", "/api/v1/tickets/abc", "", 400},
		{"negative ID", "DELETE", "/api/v1/tickets/-1", "", 400},
		{"missing ticket", "DELETE", "/api/v1/tickets/1", "", 404},
		{"show invalid ID", "GET", "/api/v1/tickets/abc", "", 400},
		{"show missing", "GET", "/api/v1/tickets/1", "", 404},
		{"transition invalid ID", "POST", "/api/v1/tickets/0/transitions", `{"to":"done"}`, 400},
		{"transition missing ticket", "POST", "/api/v1/tickets/1/transitions", `{"to":"done"}`, 404},
		{"transition malformed body", "POST", "/api/v1/tickets/1/transitions", `{`, 400},
		{"apply invalid config", "PUT", "/api/v1/projects", `{}`, 400},
		{"apply unknown fields", "PUT", "/api/v1/projects", `{"unknown":true}`, 400},
		{"missing project", "GET", "/api/v1/projects/missing", "", 404},
		{"create unknown project", "POST", "/api/v1/tickets", `{"title":"test","project":"missing","workflow":"feature"}`, 404},
		{"create partial assignment", "POST", "/api/v1/tickets", `{"title":"test","project":"test"}`, 400},
		{"empty claim", "POST", "/api/v1/tickets/1/claim", `{}`, 400},
		{"unsupported runtime", "POST", "/api/v1/tickets/1/claim", `{"runtime":"other","host_id":"host","agent_id":"agent"}`, 400},
		{"missing claimed ticket", "POST", "/api/v1/tickets/1/claim", `{"runtime":"paseo","host_id":"host","agent_id":"agent"}`, 404},
		{"unsupported method", "PUT", "/api/v1/tickets", `{}`, 405},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body)))
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tt.status, rec.Body)
			}
		})
	}
}
