package cli_test

import (
	"agency/internal/testenv"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agency/internal/cli"
	"agency/internal/tickets"
)

// Operator tests must not inherit the coding agent running this suite.
func TestMain(m *testing.M) {
	os.Exit(testenv.Run(m))
}

func TestServerEnvironment(t *testing.T) {
	t.Setenv("AGENCY_SIGNING_KEY", strings.Repeat("k", 32))
	dir := t.TempDir()
	envDB := filepath.Join(dir, "env.db")
	t.Setenv("AGENCY_SERVER_ADDR", "127.0.0.1:0")
	t.Setenv("AGENCY_SERVER_DB_PATH", envDB)
	t.Setenv("AGENCY_SERVER_ADVERTISED_URL", "http://agent.example:8080")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := cli.Run(ctx, []string{"serve"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(envDB); err != nil {
		t.Fatalf("database environment not used: %v", err)
	}
	for _, flag := range []string{"--addr", "--db"} {
		if err := cli.Run(ctx, []string{"serve", flag, "unused"}, io.Discard, io.Discard); err == nil {
			t.Fatalf("removed flag %s accepted", flag)
		}
	}
	t.Setenv("AGENCY_SERVER_ADDR", "invalid-address")
	if err := cli.Run(ctx, []string{"serve"}, io.Discard, io.Discard); err == nil {
		t.Fatal("invalid environment address was ignored")
	}
	t.Setenv("AGENCY_SERVER_ADVERTISED_URL", "invalid-url")
	if err := cli.Run(ctx, []string{"serve"}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "AGENCY_SERVER_ADVERTISED_URL") {
		t.Fatalf("invalid advertised URL: %v", err)
	}
}

// Exercise the complete CLI -> HTTP -> SQLite path, including restarts.
func TestTicketLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "tickets.db")
	start := func() (*httptest.Server, func()) {
		t.Helper()
		store, err := tickets.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(authenticatedTestHandler(t, store, ""))
		return srv, func() {
			srv.Close()
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		}
	}
	var output bytes.Buffer
	srv, stop := start()
	err := cli.Run(context.Background(), []string{
		"ticket", "create", "-o", "json", "--server", srv.URL,
		"--title", "  First ticket  ", "--description", "Persist this description",
	}, &output, io.Discard)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	var created tickets.Ticket
	if err := json.Unmarshal(output.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID <= 0 || created.Title != "First ticket" || created.Description != "Persist this description" || created.CreatedAt.IsZero() || !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("unexpected ticket: %+v", created)
	}

	// Inspect a separately opened database after the server has closed.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var title, description, createdAt, updatedAt string
	err = db.QueryRow(`SELECT title, description, created_at, updated_at FROM tickets WHERE id = ?`, created.ID).
		Scan(&title, &description, &createdAt, &updatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if title != created.Title || description != created.Description || createdAt == "" || createdAt != updatedAt {
		t.Fatalf("unexpected persisted values: %q %q %q %q", title, description, createdAt, updatedAt)
	}

	srv, stop = start()
	defer stop()
	id := strconv.FormatInt(created.ID, 10)
	output.Reset()
	t.Setenv("AGENCY_SERVER", srv.URL)
	if err := cli.Run(context.Background(), []string{"ticket", "delete", id}, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(output.String(), "---\n") || !strings.Contains(output.String(), "Deleted ticket "+id+".") {
		t.Fatalf("unexpected delete output: %q", output.String())
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM tickets`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("deleted ticket still exists: %d rows", count)
	}
	err = cli.Run(context.Background(), []string{"ticket", "delete", id}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "ticket not found") {
		t.Fatalf("expected missing-ticket error, got %v", err)
	}
	// A deleted ID must never identify a new ticket.
	output.Reset()
	if err := cli.Run(context.Background(), []string{"ticket", "create", "--title", "Second", "-o", "json"}, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	var second tickets.Ticket
	if err := json.Unmarshal(output.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if second.ID <= created.ID {
		t.Fatalf("reused ID: %d after %d", second.ID, created.ID)
	}
}

func TestInvalidCommands(t *testing.T) {
	t.Setenv("AGENCY_SERVER", "http://127.0.0.1:1")
	for _, args := range [][]string{
		{"ticket", "create"},
		{"ticket", "create", "--title", " \n "},
		{"ticket", "create", "--title", "test", "extra"},
		{"ticket", "create", "--title", "test", "--project", "test"},
		{"ticket", "create", "--title", "test", "--workflow", "feature"},
		{"ticket", "transition"},
		{"ticket", "show", "abc"},
		{"ticket", "dispatch"},
		{"ticket", "dispatch", "0"},
		{"ticket", "dispatch", "abc"},
		{"ticket", "dispatch", "1", "extra"},
		{"ticket", "dispatch", "1", "-o", "invalid"},
		{"ticket", "claim"},
		{"ticket", "claim", "0"},
		{"ticket", "claim", "abc"},
		{"ticket", "claim", "1", "--agent-id", "agent", "--runtime", "other"},
		{"apply"},
		{"project", "show"},
		{"ticket", "delete"},
		{"ticket", "delete", "0"},
		{"ticket", "delete", "abc"},
		{"ticket", "delete", "1", "extra"},
		{"ticket", "create", "--title", "test", "--server", "bad-url"},
		{"serve", "extra"},
		{"ticket", "create", "--title", "test", "-o", "yaml"},
		{"ticket", "delete", "1", "--output", "invalid"},
		{"apply", "-f", "../workflow/testdata/guidance.yaml", "-o", "invalid"},
		{"project", "show", "example-project", "-o", "invalid"},
		{"unknown"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			err := cli.Run(context.Background(), args, io.Discard, io.Discard)
			if err == nil || strings.Contains(err.Error(), "contact agency server") {
				t.Fatalf("expected local validation error, got %v", err)
			}
		})
	}
}

func TestWorkflowCLI(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	srv := httptest.NewServer(authenticatedTestHandler(t, store, ""))
	defer srv.Close()
	t.Setenv("AGENCY_SERVER", srv.URL)
	run := func(args ...string) string {
		t.Helper()
		var output bytes.Buffer
		if len(args) <= 1 || args[0] != "ticket" || args[1] != "delete" {
			args = append(args, "-o", "json")
		}
		if err := cli.Run(context.Background(), args, &output, io.Discard); err != nil {
			t.Fatal(err)
		}
		return output.String()
	}
	if output := run("apply", "-f", "../workflow/testdata/guidance.yaml"); !strings.Contains(output, `"changed":true`) {
		t.Fatal(output)
	}
	// Comments and whitespace do not change the applied definition.
	data, err := os.ReadFile("../workflow/testdata/guidance.yaml")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "same.yaml")
	if err := os.WriteFile(file, append([]byte("# unchanged\n\n"), data...), 0600); err != nil {
		t.Fatal(err)
	}
	if output := run("apply", "-f", file); !strings.Contains(output, `"changed":false`) {
		t.Fatal(output)
	}
	if output := run("project", "show", "example-project"); !strings.Contains(output, "Write the design") {
		t.Fatal(output)
	}
	var ticket tickets.Ticket
	if err := json.Unmarshal([]byte(run("ticket", "create", "--project", "example-project", "--workflow", "bugfix", "--title", "Bug")), &ticket); err != nil {
		t.Fatal(err)
	}
	if ticket.Stage != "backlog" || ticket.Workflow != "bugfix" {
		t.Fatalf("ticket: %+v", ticket)
	}
	id := strconv.FormatInt(ticket.ID, 10)
	run("ticket", "transition", id)
	run("ticket", "transition", id)
	if err := json.Unmarshal([]byte(run("ticket", "transition", id)), &ticket); err != nil {
		t.Fatal(err)
	}
	if ticket.Stage != "done" {
		t.Fatalf("transition: %+v", ticket)
	}
	if err := json.Unmarshal([]byte(run("ticket", "show", id)), &ticket); err != nil {
		t.Fatal(err)
	}
	if ticket.Stage != "done" {
		t.Fatalf("show: %+v", ticket)
	}
	if output := run("ticket", "delete", id); !strings.Contains(output, "Deleted ticket") {
		t.Fatal(output)
	}
}

func TestUnavailableServer(t *testing.T) {
	srv := httptest.NewServer(nil)
	srv.Close()
	err := cli.Run(context.Background(), []string{"ticket", "create", "--title", "test", "--server", srv.URL}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "contact agency server") {
		t.Fatalf("expected connection error, got %v", err)
	}
}

func TestStagePrompts(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	srv := httptest.NewServer(authenticatedTestHandler(t, store, ""))
	defer srv.Close()
	t.Setenv("AGENCY_SERVER", srv.URL)
	run := func(args ...string) map[string]any {
		t.Helper()
		var out bytes.Buffer
		if err := cli.Run(context.Background(), append(args, "-o", "json"), &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	run("apply", "-f", "../workflow/testdata/guidance.yaml")
	created := run("ticket", "create", "--project", "example-project", "--workflow", "feature", "--title", "Prompt test")
	if !strings.Contains(created["prompt"].(string), "backlog") {
		t.Fatalf("initial prompt: %+v", created)
	}
	id := strconv.FormatInt(int64(created["id"].(float64)), 10)
	expected := "Follow project conventions, add regression coverage, and address\nrecorded review findings.\n\nImplement the approved design and add tests.\nAddress findings from both reviewers before moving to done."
	run("ticket", "transition", id)
	moved := run("ticket", "transition", id)
	// Agency appends how to ask and message; without spec.lead it names the admin
	// and never a lead.
	withGuidance := func(prompt any) bool {
		text, _ := prompt.(string)
		rest, found := strings.CutPrefix(text, expected+"\n\n")
		return found && strings.Contains(rest, "agency ticket question ask "+id) && strings.Contains(rest, "Ask the admin") && !strings.Contains(strings.ToLower(rest), "lead")
	}
	if moved["stage"] != "implement" || !withGuidance(moved["prompt"]) {
		t.Fatalf("destination prompt: %+v", moved)
	}
	if shown := run("ticket", "show", id); !withGuidance(shown["prompt"]) {
		t.Fatalf("resume prompt: %+v", shown)
	}
	// Change the server's applied instructions, then resume and retry the same stage.
	data, err := os.ReadFile("../workflow/testdata/guidance.yaml")
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(data), "Implement the approved design and add tests.", "Follow the revised implementation plan.", 1)
	file := filepath.Join(t.TempDir(), "updated.yaml")
	if err := os.WriteFile(file, []byte(updated), 0600); err != nil {
		t.Fatal(err)
	}
	run("apply", "-f", file)
	expected = strings.Replace(expected, "Implement the approved design and add tests.", "Follow the revised implementation plan.", 1)
	if shown := run("ticket", "show", id); !withGuidance(shown["prompt"]) || !strings.HasPrefix(shown["prompt"].(string), expected) || shown["updated_at"] != moved["updated_at"] {
		t.Fatalf("updated guidance on resume: %+v", shown)
	}

	// Errors must not return instructions or change the ticket's current stage.
	var out bytes.Buffer
	err = cli.Run(context.Background(), []string{"ticket", "transition", "--to", "missing", id}, &out, io.Discard)
	if err == nil || out.Len() != 0 {
		t.Fatalf("failed transition output: %q, error: %v", out.String(), err)
	}
	if shown := run("ticket", "show", id); shown["stage"] != "implement" || !withGuidance(shown["prompt"]) {
		t.Fatalf("failed move changed guidance: %+v", shown)
	}
	// Prompt-less stages and unassigned tickets must not leak previous instructions.
	if done := run("ticket", "transition", id); done["stage"] != "done" || done["prompt"] != nil {
		t.Fatalf("stage without prompt: %+v", done)
	}
	if shown := run("ticket", "show", id); shown["prompt"] != nil {
		t.Fatalf("stale prompt on resume: %+v", shown)
	}
	if unassigned := run("ticket", "create", "--title", "Unassigned"); unassigned["prompt"] != nil {
		t.Fatalf("unassigned ticket prompt: %+v", unassigned)
	}
}

func TestVersion(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}} {
		var out bytes.Buffer
		if err := cli.Run(context.Background(), args, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(out.String(), "agency dev (commit ") {
			t.Fatalf("%v printed %q", args, out.String())
		}
	}
	if err := cli.Run(context.Background(), []string{"version", "extra"}, io.Discard, io.Discard); err == nil {
		t.Fatal("version accepted a positional argument")
	}
}
