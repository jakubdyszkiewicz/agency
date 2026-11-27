package docsite

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func get(t *testing.T, h http.Handler, method, path string) *http.Response {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Result()
}

func TestHandlerServesSite(t *testing.T) {
	site := fstest.MapFS{
		"index.html": {Data: []byte("<h1>Agency</h1>")},
		"style.css":  {Data: []byte("body{}")},
	}
	h := handler("/docs/", site)
	for path, want := range map[string]string{"/docs/": "<h1>Agency</h1>", "/docs/style.css": "body{}"} {
		res := get(t, h, http.MethodGet, path)
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || string(body) != want {
			t.Fatalf("GET %s = %d %q, want 200 %q", path, res.StatusCode, body, want)
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("GET %s lacks nosniff", path)
		}
	}
	if res := get(t, h, http.MethodGet, "/docs/missing.html"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("missing page = %d, want 404", res.StatusCode)
	}
	if res := get(t, h, http.MethodPost, "/docs/"); res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d, want 405", res.StatusCode)
	}
}

func TestHandlerWithoutBuiltSite(t *testing.T) {
	res := get(t, handler("/docs/", fstest.MapFS{".gitkeep": {}}), http.MethodGet, "/docs/")
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "not built") {
		t.Fatalf("unbuilt site = %d %q, want 404 explaining the missing build", res.StatusCode, body)
	}
}
