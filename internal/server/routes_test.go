package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRoutesPublishDocsWithoutAuthentication(t *testing.T) {
	docs := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("docs " + r.URL.Path)) })
	h := Routes(NewAuthenticated(nil, "", []byte("0123456789abcdef0123456789abcdef"), nil), docs)
	for _, tc := range []struct {
		path, location string
		status         int
	}{
		{"/docs/", "", http.StatusOK},
		{"/docs/cli.html", "", http.StatusOK},
		{"/docs", "/docs/", http.StatusTemporaryRedirect},
		{"/", "/docs/", http.StatusFound},
		{"/api/v1/board", "", http.StatusUnauthorized},
		{"/elsewhere", "", http.StatusUnauthorized},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.status || rec.Header().Get("Location") != tc.location {
			t.Errorf("GET %s = %d Location %q, want %d %q", tc.path, rec.Code, rec.Header().Get("Location"), tc.status, tc.location)
		}
	}
}
