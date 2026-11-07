package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"awf/internal/tickets"
)

func TestAttachmentLifecycle(t *testing.T) {
	store, err := tickets.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ticket, err := store.Create(t.Context(), tickets.CreateInput{Title: "test"})
	if err != nil {
		t.Fatal(err)
	}
	h := authenticatedTestHandler(t, store, "")
	do := func(method, path, typ string, data []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		if typ != "" {
			r.Header.Set("Content-Type", typ)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	base := "/api/v1/tickets/1/attachments"
	if ticket.ID != 1 {
		t.Fatal(ticket.ID)
	}
	w := do("POST", base+"?filename=report.md&stage=test&commit=abc", "text/markdown", []byte("# report"))
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var a tickets.Attachment
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || a.Size != 8 || a.Stage != "test" {
		t.Fatal(a, err)
	}
	w = do("GET", base, "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "report.md") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = do("GET", base+"/1", "", nil)
	if w.Code != 200 || w.Body.String() != "# report" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w)
	}
	if w = do("POST", base+"?filename=x", "text/plain", make([]byte, maxAttachmentSize+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatal(w.Code)
	}
	if w = do("POST", "/api/v1/tickets/999/attachments?filename=x", "text/plain", nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w = do("POST", base+"?filename=..%2Fx", "text/plain", nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w = do("DELETE", base+"/1", "", nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w = do("GET", base+"/1", "", nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
