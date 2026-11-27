package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agency/internal/api"
	"agency/internal/cli"
)

const verificationBody = `[{"id":"ATT1","ticket_id":7,"from":"implement","to":"testing","status":"failed","workflow_digest":"d","definition":{"checks":[{"name":"test","kind":"command","command":{"run":"mise run test"}}]},"checks":[{"name":"test","kind":"command","status":"failed","command":"mise run test","working_directory":".","exit_code":2,"stdout":"FAIL here\n","stderr":"","duration_ms":3400}],"error":"check \"test\" failed: exit status 2","started_at":"2026-11-12T18:40:00Z","finished_at":"2026-11-12T18:40:04Z"},{"id":"ATT2","ticket_id":7,"from":"implement","to":"testing","status":"passed","workflow_digest":"d","definition":{"checks":[{"name":"test","kind":"command","command":{"run":"mise run test"}}]},"checks":[],"checks_from":"ATT1","started_at":"2026-11-12T19:40:00Z"}]`

func verificationStub(t *testing.T, status int, body string) *string {
	t.Helper()
	var token string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/tickets/7/verifications" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		token = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGENCY_SERVER", srv.URL)
	t.Setenv("AGENCY_TOKEN", "worker-token")
	return &token
}

func runVerification(args ...string) (string, error) {
	var out bytes.Buffer
	err := cli.Run(context.Background(), append([]string{"ticket", "verification"}, args...), &out, io.Discard)
	return out.String(), err
}

func TestVerificationListMarkdown(t *testing.T) {
	token := verificationStub(t, 200, verificationBody)
	out, err := runVerification("list", "7")
	if err != nil {
		t.Fatal(err)
	}
	if *token != "Bearer worker-token" {
		t.Fatalf("token %q", *token)
	}
	for _, want := range []string{"kind: verification_list", "count: 2", "## Attempt 1 · implement → testing · failed", "- test: **failed** · exit 2 · 3.4s · `mise run test`", "FAIL here", "Checks not rerun; they passed in attempt 1 (ATT1)."} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	// Options may follow the ID.
	if out2, err := runVerification("list", "7", "-o", "markdown"); err != nil || out2 != out {
		t.Fatalf("flag after ID: %v", err)
	}
}

func TestVerificationListJSON(t *testing.T) {
	verificationStub(t, 200, verificationBody)
	out, err := runVerification("list", "-o", "json", "7")
	if err != nil {
		t.Fatal(err)
	}
	var list api.VerificationList
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 2 || list[1].ChecksFrom == nil || *list[1].ChecksFrom != "ATT1" || list[0].Checks == nil || (*list[0].Checks)[0].Stdout != "FAIL here\n" {
		t.Fatalf("decoded %+v %v\n%s", list, err, out)
	}
}

func TestVerificationListEmpty(t *testing.T) {
	verificationStub(t, 200, `[]`)
	if out, err := runVerification("list", "7", "-o", "json"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("json: %q %v", out, err)
	}
	verificationStub(t, 200, `null`)
	if out, err := runVerification("list", "7", "-o", "json"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("null json: %q %v", out, err)
	}
	if out, err := runVerification("list", "7"); err != nil || !strings.Contains(out, "No transition has been verified yet.") || !strings.Contains(out, "count: 0") {
		t.Fatalf("markdown: %q %v", out, err)
	}
}

func TestVerificationListServerErrors(t *testing.T) {
	for _, status := range []int{403, 404} {
		verificationStub(t, status, `{"error":"nope"}`)
		if _, err := runVerification("list", "7"); err == nil || !strings.Contains(err.Error(), "nope") {
			t.Fatalf("status %d: %v", status, err)
		}
	}
}

func TestVerificationListUsage(t *testing.T) {
	verificationStub(t, 200, `[]`)
	for name, args := range map[string][]string{
		"no subcommand":   {},
		"unknown":         {"show", "7"},
		"missing ID":      {"list"},
		"extra ID":        {"list", "7", "8"},
		"non-numeric ID":  {"list", "abc"},
		"negative ID":     {"list", "-5"},
		"bad output type": {"list", "-o", "yaml", "7"},
	} {
		if out, err := runVerification(args...); err == nil || out != "" {
			t.Errorf("%s: expected an error, got %q %v", name, out, err)
		}
	}
	if _, err := runVerification("list"); err == nil || !strings.Contains(err.Error(), "usage: agency ticket verification list [--server URL] [-o json] ID") {
		t.Fatalf("usage text: %v", err)
	}
	if _, err := runVerification(); err == nil || !strings.Contains(err.Error(), "expected ticket verification list") {
		t.Fatalf("subcommand text: %v", err)
	}
}
