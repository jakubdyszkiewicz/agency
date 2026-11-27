package cli_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agency/internal/cli"
)

func leadToken() string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"agency","aud":"agency-api","sub":"project/example-project/lead/lead","role":"project_lead","scope":"tickets:read","iat":1,"exp":9999999999,"jti":"s"}`))
	return base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + payload + ".c2ln"
}

func projectRetroStub(t *testing.T, body string) *[]string {
	t.Helper()
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGENCY_SERVER", srv.URL)
	t.Setenv("AGENCY_TOKEN", "token")
	return &requests
}

func runProjectRetro(args ...string) (string, error) {
	var out bytes.Buffer
	err := cli.Run(context.Background(), append([]string{"project", "retro", "list"}, args...), &out, io.Discard)
	return out.String(), err
}

const projectRetros = `[{"ticket_id":42,"ticket_title":"Add CSV export","ticket_workflow":"feature","ticket_archived":false,"number":1,"label":"R1","stage":"done","author":"project/p/ticket/42/agent/developer","agent_name":"developer","body":"Docs location unclear.\nSecond line","created_at":"2026-11-12T18:40:00Z"},
{"ticket_id":42,"ticket_title":"Add CSV export","ticket_workflow":"feature","ticket_archived":false,"number":2,"label":"R2","stage":"done","author":"admin/alice","body":"Operator view","created_at":"2026-11-12T18:41:00Z"},
{"ticket_id":43,"ticket_title":"Fix flaky board test","ticket_workflow":"bug","ticket_archived":true,"number":1,"label":"R1","stage":"implement","author":"admin/alice","body":"Retried five times","created_at":"2026-11-12T19:02:11Z"}]`

func TestProjectRetroListGroupsByTicket(t *testing.T) {
	requests := projectRetroStub(t, projectRetros)
	out, err := runProjectRetro("example-project")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"kind: project_retro_list", "project: example-project", "count: 3",
		"# Project example-project: retros", "3 retros on 2 tickets.",
		"## Ticket 42: Add CSV export\n", "### R1 · stage done · the developer agent · 2026-11-12T18:40:00Z", "> Docs location unclear.\n> Second line",
		"### R2 · stage done · admin alice ·", "## Ticket 43: Fix flaky board test (archived)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "Ticket 42") > strings.Index(out, "Ticket 43") || strings.Contains(out, "since") {
		t.Fatalf("order or since:\n%s", out)
	}
	if len(*requests) != 1 || (*requests)[0] != "/api/v1/projects/example-project/retros" {
		t.Fatalf("requests: %v", *requests)
	}
}

func TestProjectRetroListEmptyAndJSON(t *testing.T) {
	requests := projectRetroStub(t, `[]`)
	out, err := runProjectRetro("--since", "2026-11-12T18:40:00Z", "example-project")
	if err != nil || !strings.Contains(out, "No retros recorded since 2026-11-12T18:40:00Z.") || !strings.Contains(out, "since: ") {
		t.Fatalf("empty: %q %v", out, err)
	}
	if len(*requests) != 1 || (*requests)[0] != "/api/v1/projects/example-project/retros?since=2026-11-12T18%3A40%3A00Z" {
		t.Fatalf("requests: %v", *requests)
	}
	if out, err := runProjectRetro("-o", "json", "example-project"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("json: %q %v", out, err)
	}
	projectRetroStub(t, projectRetros)
	out, err = runProjectRetro("-o", "json", "example-project")
	if err != nil || !strings.Contains(out, `"ticket_title":"Add CSV export"`) || !strings.Contains(out, `"ticket_archived":true`) {
		t.Fatalf("json: %q %v", out, err)
	}
}

func TestProjectRetroListProjectDefaultsToTheLeadsAndAdminsMustName(t *testing.T) {
	requests := projectRetroStub(t, `[]`)
	if _, err := runProjectRetro(); err == nil || !strings.Contains(err.Error(), "usage: agency project retro list") {
		t.Fatalf("admin without project: %v", err)
	}
	t.Setenv("AGENCY_TOKEN", leadToken())
	if _, err := runProjectRetro(); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 1 || (*requests)[0] != "/api/v1/projects/example-project/retros" {
		t.Fatalf("requests: %v", *requests)
	}
	if _, err := runProjectRetro("a", "b"); err == nil {
		t.Fatal("two projects accepted")
	}
}

func TestProjectRetroListRejectsBadSince(t *testing.T) {
	projectRetroStub(t, `[]`)
	for _, v := range []string{"0d", "-1h", "yesterday", "0s", "d", "1.5d"} {
		if _, err := runProjectRetro("--since", v, "p"); err == nil || !strings.Contains(err.Error(), "--since must be an RFC 3339 time or a duration such as 24h or 7d") {
			t.Fatalf("%q: %v", v, err)
		}
	}
	for _, v := range []string{"2026-11-12T18:40:00Z", "2026-11-12T18:40:00.123456789Z", "36h", "90m", "7d"} {
		if _, err := runProjectRetro("--since", v, "p"); err != nil {
			t.Fatalf("%q: %v", v, err)
		}
	}
}

func TestProjectRetroUsage(t *testing.T) {
	var out bytes.Buffer
	if err := cli.Run(context.Background(), []string{"project", "bogus"}, &out, io.Discard); err == nil || !strings.Contains(err.Error(), "project retro") {
		t.Fatalf("%v", err)
	}
}
