package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"agency/internal/tickets"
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
	w := do("POST", base+"?filename=report.md&commit=abc", "text/markdown", []byte("# report"))
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var a tickets.Attachment
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || a.Size != 8 || a.Stage != "" {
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

func attachmentFixture(t *testing.T) func(method, path, typ string, data []byte, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	store, err := tickets.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err := store.Create(t.Context(), tickets.CreateInput{Title: "test"}); err != nil {
		t.Fatal(err)
	}
	h := authenticatedTestHandler(t, store, "")
	return func(method, path, typ string, data []byte, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		if typ != "" {
			r.Header.Set("Content-Type", typ)
		}
		for i := 0; i+1 < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
}

var (
	webmBytes = append([]byte{0x1A, 0x45, 0xDF, 0xA3}, []byte("webm-body")...)
	mp4Bytes  = append([]byte{0, 0, 0, 0x18}, []byte("ftypmp42-body")...)
)

func TestVideoUploadTypesAndLimits(t *testing.T) {
	do := attachmentFixture(t)
	const base = "/api/v1/tickets/1/attachments"
	if w := do("POST", base+"?filename=a.webm", "video/webm", webmBytes); w.Code != 201 || !strings.Contains(w.Body.String(), `"video/webm"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := do("POST", base+"?filename=a.mp4", "video/mp4", mp4Bytes); w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := do("POST", base+"?filename=bad.webm", "video/webm", []byte("<html>")); w.Code != 400 || !strings.Contains(w.Body.String(), "not a WebM video") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := do("POST", base+"?filename=bad.mp4", "video/mp4; codecs=avc1", []byte("<html>not mp4")); w.Code != 400 || !strings.Contains(w.Body.String(), "not an MP4 video") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := do("POST", base+"?filename=a.mov", "video/quicktime", []byte("anything")); w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	big := append(append([]byte{}, webmBytes...), make([]byte, maxAttachmentSize+1-len(webmBytes))...)
	if w := do("POST", base+"?filename=big.webm", "video/webm", big); w.Code != 413 || !strings.Contains(w.Body.String(), "record a shorter flow") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := do("POST", base+"?filename=big.bin", "application/octet-stream", make([]byte, maxAttachmentSize+1)); w.Code != 413 || strings.Contains(w.Body.String(), "record a shorter flow") {
		t.Fatal(w.Code, w.Body.String())
	}
	exact := append(append([]byte{}, webmBytes...), make([]byte, maxAttachmentSize-len(webmBytes))...)
	if w := do("POST", base+"?filename=exact.webm", "video/webm", exact); w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAttachmentDownloadHeaders(t *testing.T) {
	do := attachmentFixture(t)
	const base = "/api/v1/tickets/1/attachments"
	cases := []struct {
		file, typ, disposition, csp string
		data                        []byte
	}{
		{"p.png", "image/png", "attachment", "default-src 'none'; sandbox", []byte("\x89PNG")},
		{"n.md", "text/markdown", "attachment", "default-src 'none'; sandbox", []byte("# n")},
		{"b.bin", "application/octet-stream", "attachment", "default-src 'none'; sandbox", []byte("bin")},
		{"q.mov", "video/quicktime", "attachment", "default-src 'none'; sandbox", []byte("mov")},
		{"v.webm", "video/webm", "inline", "default-src 'none'; media-src 'self'; sandbox allow-same-origin", webmBytes},
		{"v.mp4", "video/mp4", "inline", "default-src 'none'; media-src 'self'; sandbox allow-same-origin", mp4Bytes},
	}
	for i, c := range cases {
		if w := do("POST", base+"?filename="+c.file, c.typ, c.data); w.Code != 201 {
			t.Fatal(c.file, w.Code, w.Body.String())
		}
		w := do("GET", base+"/"+strconv.Itoa(i+1), "", nil)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), c.data) {
			t.Fatal(c.file, w.Code)
		}
		h := w.Header()
		if got := h.Get("Content-Disposition"); got != c.disposition+"; filename="+c.file {
			t.Errorf("%s: Content-Disposition %q", c.file, got)
		}
		if got := h.Get("Content-Security-Policy"); got != c.csp {
			t.Errorf("%s: Content-Security-Policy %q", c.file, got)
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Type") != c.typ {
			t.Errorf("%s: %v", c.file, h)
		}
		if h.Get("Accept-Ranges") != "bytes" || h.Get("ETag") != `"`+strconv.Itoa(i+1)+`"` {
			t.Errorf("%s: %v", c.file, h)
		}
	}
}

func TestAttachmentRanges(t *testing.T) {
	do := attachmentFixture(t)
	const base = "/api/v1/tickets/1/attachments"
	if w := do("POST", base+"?filename=ten.bin", "application/octet-stream", []byte("0123456789")); w.Code != 201 {
		t.Fatal(w.Code)
	}
	if w := do("POST", base+"?filename=empty.bin", "application/octet-stream", nil); w.Code != 201 {
		t.Fatal(w.Code)
	}
	ten := base + "/1"
	cases := []struct {
		name, header, ifRange string
		code                  int
		contentRange, body    string
	}{
		{"first byte", "bytes=0-0", "", 206, "bytes 0-0/10", "0"},
		{"middle", "bytes=2-5", "", 206, "bytes 2-5/10", "2345"},
		{"open end", "bytes=5-", "", 206, "bytes 5-9/10", "56789"},
		{"suffix", "bytes=-3", "", 206, "bytes 7-9/10", "789"},
		{"suffix longer than file", "bytes=-30", "", 206, "bytes 0-9/10", "0123456789"},
		{"end past size", "bytes=8-99", "", 206, "bytes 8-9/10", "89"},
		{"start at size", "bytes=10-", "", 416, "bytes */10", ""},
		{"start past size", "bytes=40-50", "", 416, "bytes */10", ""},
		{"suffix zero", "bytes=-0", "", 416, "bytes */10", ""},
		{"several ranges", "bytes=0-1,4-5", "", 200, "", "0123456789"},
		{"unknown unit", "items=0-1", "", 200, "", "0123456789"},
		{"garbage", "bytes=a-b", "", 200, "", "0123456789"},
		{"reversed", "bytes=5-2", "", 200, "", "0123456789"},
		{"matching If-Range", "bytes=0-1", `"1"`, 206, "bytes 0-1/10", "01"},
		{"other If-Range", "bytes=0-1", `"2"`, 200, "", "0123456789"},
	}
	for _, c := range cases {
		headers := []string{"Range", c.header}
		if c.ifRange != "" {
			headers = append(headers, "If-Range", c.ifRange)
		}
		w := do("GET", ten, "", nil, headers...)
		if w.Code != c.code || w.Header().Get("Content-Range") != c.contentRange {
			t.Errorf("%s: %d %q", c.name, w.Code, w.Header().Get("Content-Range"))
			continue
		}
		if c.code != 416 && w.Body.String() != c.body {
			t.Errorf("%s: body %q", c.name, w.Body.String())
		}
		if c.code == 206 && w.Header().Get("Content-Length") != strconv.Itoa(len(c.body)) {
			t.Errorf("%s: length %q", c.name, w.Header().Get("Content-Length"))
		}
		if c.code == 206 && (w.Header().Get("Accept-Ranges") != "bytes" || w.Header().Get("ETag") != `"1"`) {
			t.Errorf("%s: %v", c.name, w.Header())
		}
	}
	for _, header := range []string{"bytes=0-0", "bytes=-1", "bytes=0-"} {
		if w := do("GET", base+"/2", "", nil, "Range", header); w.Code != 416 || w.Header().Get("Content-Range") != "bytes */0" {
			t.Errorf("empty file %s: %d %q", header, w.Code, w.Header().Get("Content-Range"))
		}
	}
	if w := do("GET", base+"/2", "", nil); w.Code != 200 || w.Body.Len() != 0 {
		t.Error(w.Code)
	}
	if w := do("GET", base+"/9", "", nil, "Range", "bytes=0-1"); w.Code != 404 {
		t.Error(w.Code)
	}
	// A video range keeps the inline headers.
	if w := do("POST", base+"?filename=v.webm", "video/webm", webmBytes); w.Code != 201 {
		t.Fatal(w.Code)
	}
	w := do("GET", base+"/3", "", nil, "Range", "bytes=0-3")
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), webmBytes[:4]) || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline;") || w.Header().Get("Content-Security-Policy") != mediaCSP {
		t.Fatal(w.Code, w.Header())
	}
}
