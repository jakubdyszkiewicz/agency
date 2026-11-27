package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agency/internal/cli"
)

// retroStub answers retro requests and records submitted bodies.
func retroStub(t *testing.T) *[]string {
	t.Helper()
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			var in struct{ Body string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			bodies = append(bodies, in.Body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ticket_id":7,"number":1,"label":"R1","stage":"design","author":"project/p/ticket/7/agent/developer","agent_name":"developer","body":"b","created_at":"2026-11-12T18:40:00Z"}`))
			return
		}
		_, _ = w.Write([]byte(`[{"ticket_id":7,"number":1,"label":"R1","stage":"design","author":"project/p/ticket/7/agent/developer","agent_name":"developer","body":"First line\nsecond","created_at":"2026-11-12T18:40:00Z"},{"ticket_id":7,"number":2,"label":"R2","stage":"done","author":"admin/alice","body":"Operator","created_at":"2026-11-12T18:41:00Z"}]`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGENCY_SERVER", srv.URL)
	t.Setenv("AGENCY_TOKEN", "token")
	return &bodies
}

func runRetro(args ...string) (string, error) {
	var out bytes.Buffer
	err := cli.Run(context.Background(), append([]string{"ticket", "retro"}, args...), &out, io.Discard)
	return out.String(), err
}

func TestRetroSubmitValidatesFlags(t *testing.T) {
	sent := retroStub(t)
	dir := t.TempDir()
	blank := filepath.Join(dir, "blank.txt")
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(blank, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, []byte(strings.Repeat("x", 16385)), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"neither":      {"submit", "7"},
		"both":         {"submit", "-m", "x", "--file", blank, "7"},
		"empty text":   {"submit", "-m", "  ", "7"},
		"blank file":   {"submit", "--file", blank, "7"},
		"missing file": {"submit", "--file", filepath.Join(dir, "none"), "7"},
		"too big":      {"submit", "--file", big, "7"},
		"no id":        {"submit", "-m", "x"},
		"bad id":       {"submit", "-m", "x", "abc"},
		"unknown":      {"edit", "7"},
	} {
		if _, err := runRetro(args...); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if len(*sent) != 0 {
		t.Fatalf("invalid input reached the server: %q", *sent)
	}
}

func TestRetroSubmitFromTextFileAndStdin(t *testing.T) {
	sent := retroStub(t)
	file := filepath.Join(t.TempDir(), "retro.md")
	if err := os.WriteFile(file, []byte("\nFrom a file\nwith lines\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runRetro("submit", "-m", " inline ", "7")
	if err != nil || !strings.Contains(out, "kind: retro") || !strings.Contains(out, "retro: R1") || !strings.Contains(out, "# Ticket 7: retro R1 recorded") || !strings.Contains(out, "the developer agent") {
		t.Fatalf("-m: %v\n%s", err, out)
	}
	if _, err := runRetro("submit", "--file", file, "7"); err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	r, w, _ := os.Pipe()
	_, _ = w.WriteString("From stdin\n")
	w.Close()
	os.Stdin = r
	defer func() { os.Stdin = stdin }()
	if _, err := runRetro("submit", "--file", "-", "7"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*sent, "|"); got != "inline|From a file\nwith lines|From stdin" {
		t.Fatalf("sent %q", got)
	}
	out, err = runRetro("submit", "-o", "json", "-m", "x", "7")
	var parsed map[string]any
	if err != nil || json.Unmarshal([]byte(out), &parsed) != nil || parsed["label"] != "R1" {
		t.Fatalf("json: %v %s", err, out)
	}
}

func TestRetroList(t *testing.T) {
	retroStub(t)
	out, err := runRetro("list", "7")
	if err != nil || !strings.Contains(out, "kind: retro_list") || !strings.Contains(out, "count: 2") ||
		!strings.Contains(out, "## R1 · stage design · the developer agent · 2026-11-12T18:40:00Z") || !strings.Contains(out, "> First line\n> second") ||
		!strings.Contains(out, "## R2 · stage done · admin alice · ") || strings.Index(out, "R1 ·") > strings.Index(out, "R2 ·") {
		t.Fatalf("markdown: %v\n%s", err, out)
	}
	out, err = runRetro("list", "-o", "json", "7")
	var list []map[string]any
	if err != nil || json.Unmarshal([]byte(out), &list) != nil || len(list) != 2 || list[1]["stage"] != "done" {
		t.Fatalf("json: %v %s", err, out)
	}
	if _, err := runRetro("list"); err == nil {
		t.Fatal("missing ID accepted")
	}
}

func TestRetroRequestPrintsTheRequests(t *testing.T) {
	var method, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"A","agent_name":"developer","agent_id":"s1","status":"sent","attempts":1,"retros":["R1"],"created_at":"2026-11-12T18:40:00Z"},{"id":"B","agent_name":"tester","agent_id":"s2","status":"failed","attempts":3,"error":"paseo: agent not found","retros":[],"created_at":"2026-11-12T18:40:00Z"}]`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGENCY_SERVER", srv.URL)
	t.Setenv("AGENCY_TOKEN", "token")
	out, err := runRetro("request", "7")
	if err != nil || method != "POST" || path != "/api/v1/tickets/7/retros/requests" {
		t.Fatalf("%s %s %v", method, path, err)
	}
	for _, want := range []string{"kind: retro_request_list", "count: 2", "# Ticket 7: retro requests", "the developer agent: sent, answered with R1", "the tester agent: failed after 3 attempts: paseo: agent not found", "agency ticket retro request 7"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	js, err := runRetro("request", "-o", "json", "7")
	var list []map[string]any
	if err != nil || json.Unmarshal([]byte(js), &list) != nil || len(list) != 2 {
		t.Fatalf("json: %s %v", js, err)
	}
	for _, args := range [][]string{{"request"}, {"request", "abc"}, {"request", "-m", "x", "7"}} {
		if _, err := runRetro(args...); err == nil {
			t.Fatalf("%v: expected an error", args)
		}
	}
}
