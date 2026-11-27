package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agency/internal/api"
	"agency/internal/tickets"
)

func TestContractValidationAndBinaryMediaTypes(t *testing.T) {
	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.Validate(t.Context()); err != nil {
		t.Fatalf("invalid OpenAPI contract: %v", err)
	}
	store, err := tickets.Open(t.TempDir() + "/agency.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ticket, err := store.Create(t.Context(), tickets.CreateInput{Title: "test"})
	if err != nil {
		t.Fatal(err)
	}
	h := authenticatedTestHandler(t, store, "")
	r := httptest.NewRequest(http.MethodPost, "/api/v1/tickets", bytes.NewBufferString(`{"title":"test","extra":1}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("unknown property: got %d: %s", w.Code, w.Body.String())
	}
	if ticket.ID != 1 {
		t.Fatal(ticket.ID)
	}
	r = httptest.NewRequest(http.MethodPost, "/api/v1/tickets/1/attachments?filename=data.json", bytes.NewBufferString("not-json"))
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("binary upload: got %d: %s", w.Code, w.Body.String())
	}
	r = httptest.NewRequest(http.MethodGet, "/api/v1/tickets/1/attachments/1", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != "not-json" {
		t.Fatalf("download: %d %s %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	huge := `{"title":"` + strings.Repeat("x", 1<<20) + `"}`
	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		path := "/api/v1/tickets/1"
		if method == http.MethodPut {
			path = "/api/v1/projects"
		}
		r = httptest.NewRequest(method, path, strings.NewReader(huge))
		r.Header.Set("Content-Type", "application/json")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "size limit") {
			t.Fatalf("%s body over the limit: got %d: %s", method, w.Code, w.Body.String())
		}
	}
}
