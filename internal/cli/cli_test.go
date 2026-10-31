package cli_test

import (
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

	"awf/internal/cli"
	"awf/internal/server"
	"awf/internal/tickets"
)

// Exercise the complete CLI -> HTTP -> SQLite path, including restarts.
func TestTicketLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "tickets.db")
	start := func() (*httptest.Server, func()) {
		t.Helper()
		store, err := tickets.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(server.New(store))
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
		"ticket", "create", "--server", srv.URL,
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
	t.Setenv("AWF_SERVER", srv.URL)
	if err := cli.Run(context.Background(), []string{"ticket", "delete", id}, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	if output.String() != "Deleted ticket "+id+"\n" {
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
	if err := cli.Run(context.Background(), []string{"ticket", "create", "--title", "Second"}, &output, io.Discard); err != nil {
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
	t.Setenv("AWF_SERVER", "http://127.0.0.1:1")
	for _, args := range [][]string{
		{"ticket", "create"},
		{"ticket", "create", "--title", " \n "},
		{"ticket", "create", "--title", "test", "extra"},
		{"ticket", "create", "--title", "test", "--project", "test"},
		{"ticket", "create", "--title", "test", "--workflow", "feature"},
		{"ticket", "transition", "1"},
		{"ticket", "transition", "--to", "done"},
		{"ticket", "show", "abc"},
		{"apply"},
		{"project", "show"},
		{"ticket", "delete"},
		{"ticket", "delete", "0"},
		{"ticket", "delete", "abc"},
		{"ticket", "delete", "1", "extra"},
		{"ticket", "create", "--title", "test", "--server", "bad-url"},
		{"serve", "extra"},
		{"unknown"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			err := cli.Run(context.Background(), args, io.Discard, io.Discard)
			if err == nil || strings.Contains(err.Error(), "contact awf server") {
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
	srv := httptest.NewServer(server.New(store))
	defer srv.Close()
	t.Setenv("AWF_SERVER", srv.URL)
	run := func(args ...string) string {
		t.Helper()
		var output bytes.Buffer
		if err := cli.Run(context.Background(), args, &output, io.Discard); err != nil {
			t.Fatal(err)
		}
		return output.String()
	}
	if output := run("apply", "-f", "../../examples/awf-workflow.yaml"); !strings.Contains(output, `"changed":true`) {
		t.Fatal(output)
	}
	// Comments and whitespace do not change the applied definition.
	data, err := os.ReadFile("../../examples/awf-workflow.yaml")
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
	if ticket.Stage != "triage" || ticket.Workflow != "bugfix" {
		t.Fatalf("ticket: %+v", ticket)
	}
	id := strconv.FormatInt(ticket.ID, 10)
	if err := json.Unmarshal([]byte(run("ticket", "transition", "--to", "done", id)), &ticket); err != nil {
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
	if err == nil || !strings.Contains(err.Error(), "contact awf server") {
		t.Fatalf("expected connection error, got %v", err)
	}
}
