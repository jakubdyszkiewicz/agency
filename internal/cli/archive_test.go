package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agency/internal/cli"
	"agency/internal/tickets"
	"agency/internal/workflow"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

func archiveFixture(t *testing.T, done bool) verificationFixture {
	t.Helper()
	f := newVerificationFixture(t, "true")
	w := f.config.Spec.Workflows["feature"]
	for i := range w.Stages {
		if w.Stages[i].Name == "implement" {
			w.Stages[i].Verification = workflow.Verification{}
		}
	}
	f.config.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(context.Background(), f.config); err != nil {
		t.Fatal(err)
	}
	if done {
		if _, err := f.store.Transition(context.Background(), f.id, "done"); err != nil {
			t.Fatal(err)
		}
	}
	// The workspace is active until it is archived; "missing" starts without it.
	f.paseo.local.Handle("fetch_workspaces_request", func(paseotest.Request) paseotest.Response {
		entries := []any{}
		if _, err := os.Stat(filepath.Join(f.directory, "archived")); os.IsNotExist(err) && os.Getenv("ARCHIVE_CASE") != "missing" {
			entries = append(entries, map[string]any{"id": "workspace", "workspaceDirectory": f.root, "workspaceKind": "worktree"})
		}
		return paseotest.Response{Type: "fetch_workspaces_response", Payload: map[string]any{"entries": entries, "pageInfo": map[string]any{"hasMore": false}}}
	})
	f.paseo.local.Handle("archive_workspace_request", func(r paseotest.Request) paseotest.Response {
		calls, err := os.OpenFile(filepath.Join(f.directory, "archive-calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err == nil {
			fmt.Fprintf(calls, "archive %s\n", r.Field("workspaceId"))
			calls.Close()
		}
		_ = os.WriteFile(filepath.Join(f.directory, "archived"), nil, 0600)
		payload := map[string]any{"workspaceId": r.Field("workspaceId"), "archivedAt": "now", "error": nil}
		if os.Getenv("ARCHIVE_CASE") == "kept" {
			payload["directoryLeftBehind"] = map[string]any{"path": "/work/tree", "reason": "uncommitted_changes"}
		}
		return paseotest.Response{Type: "archive_workspace_response", Payload: payload}
	})
	// The agent thread is gone while its workspace still exists.
	f.paseo.local.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": nil, "error": "Agent thread not found; workspace still exists"}))
	t.Setenv("ARCHIVE_CASE", "")
	return f
}

func archiveCLI(f verificationFixture, flags ...string) (tickets.ArchiveResult, string, error) {
	var out bytes.Buffer
	args := append([]string{"ticket", "archive", strconv.FormatInt(f.id, 10), "-o", "json"}, flags...)
	err := cli.Run(context.Background(), args, &out, io.Discard)
	var result tickets.ArchiveResult
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &result)
	}
	return result, out.String(), err
}

func TestArchiveReportsADirectoryPaseoKept(t *testing.T) {
	f := archiveFixture(t, true)
	t.Setenv("ARCHIVE_CASE", "kept")
	result, output, err := archiveCLI(f)
	if err != nil || result.WorkspaceArchive.Status != "archived" || result.WorkspaceArchive.DirectoryLeftBehind != "/work/tree" || result.WorkspaceArchive.DirectoryLeftBehindReason != "uncommitted_changes" {
		t.Fatalf("receipt: %s %v", output, err)
	}
}

func TestArchiveMarkdownNamesADirectoryPaseoKept(t *testing.T) {
	f := archiveFixture(t, true)
	t.Setenv("ARCHIVE_CASE", "kept")
	var text bytes.Buffer
	if err := cli.Run(context.Background(), []string{"ticket", "archive", strconv.FormatInt(f.id, 10)}, &text, io.Discard); err != nil || !strings.Contains(text.String(), "Paseo kept the directory /work/tree (uncommitted_changes). It is not removed") {
		t.Fatalf("markdown: %s %v", text.String(), err)
	}
}

func TestArchiveCompletedTicketAndPaseoWorkspace(t *testing.T) {
	f := archiveFixture(t, true)
	ctx := context.Background()
	result, output, err := archiveCLI(f)
	if err != nil || !result.Changed || result.Ticket.ArchivedAt == nil || result.Ticket.Stage != "done" || result.WorkspaceArchive.Status != "archived" {
		t.Fatalf("archive: %s %v", output, err)
	}
	board, err := f.store.Board(ctx)
	if err != nil || len(board.Tickets) != 0 {
		t.Fatalf("archived ticket remained on board: %+v %v", board, err)
	}
	response, err := http.Get(os.Getenv("AGENCY_SERVER") + "/api/v1/board?include_archived=true")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var all tickets.Board
	if err := json.NewDecoder(response.Body).Decode(&all); err != nil || response.StatusCode != http.StatusOK || len(all.Tickets) != 1 || all.Tickets[0].ArchivedAt == nil {
		t.Fatalf("archive history: %+v %v", all, err)
	}
	saved, err := f.store.Get(ctx, f.id)
	if err != nil || saved.ArchivedAt == nil || saved.Agent == nil {
		t.Fatalf("lost ticket history: %+v %v", saved, err)
	}
	again, _, err := archiveCLI(f)
	if err != nil || again.Changed || !again.Ticket.ArchivedAt.Equal(*result.Ticket.ArchivedAt) || again.WorkspaceArchive.Status != "not_active" {
		t.Fatalf("repeated archive: %+v %v", again, err)
	}
	calls, err := os.ReadFile(filepath.Join(f.directory, "archive-calls"))
	if err != nil {
		t.Fatal(err)
	}
	if string(calls) != "archive workspace\n" {
		t.Fatalf("wrong or duplicated runtime archive: %s", calls)
	}
	if _, err := f.store.Transition(ctx, f.id, "done"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("archived transition: %v", err)
	}
	if _, err := f.store.Claim(ctx, f.id, tickets.ClaimInput{Runtime: "paseo", HostID: "local-host", AgentID: "replacement", Handoff: true}); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("archived handoff: %v", err)
	}
	for _, action := range []string{"archive", "show"} {
		var markdown bytes.Buffer
		if err := cli.Run(ctx, []string{"ticket", action, strconv.FormatInt(f.id, 10)}, &markdown, io.Discard); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(markdown.String(), "archived_at:") {
			t.Fatalf("missing archive timestamp: %s", markdown.String())
		}
	}
}

func TestArchiveMissingAndAlreadyArchivedWorkspaces(t *testing.T) {
	for _, mode := range []string{"missing", "already_archived"} {
		t.Run(mode, func(t *testing.T) {
			f := archiveFixture(t, true)
			if mode == "missing" {
				t.Setenv("ARCHIVE_CASE", "missing")
			} else {
				if err := os.WriteFile(filepath.Join(f.directory, "archived"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			result, output, err := archiveCLI(f)
			if err != nil || !result.Changed || result.Ticket.ArchivedAt == nil || result.WorkspaceArchive.Status != "not_active" {
				t.Fatalf("fallback: %s %v", output, err)
			}
			if _, err := os.Stat(filepath.Join(f.directory, "archive-calls")); !os.IsNotExist(err) {
				t.Fatal("runtime archive called unnecessarily")
			}
		})
	}
}

func TestArchivePreviouslyArchivedTicketStillArchivesActiveWorkspace(t *testing.T) {
	f := archiveFixture(t, true)
	// Simulate a previous Agency version that saved the ticket archive but left its
	// workspace active. Agent inspection fails in this fixture and is unnecessary.
	f.paseo.use("unavailable")
	old, _, err := archiveCLI(f)
	if err != nil || old.Ticket.ArchivedAt == nil {
		t.Fatal(err)
	}
	f.paseo.use("")
	result, output, err := archiveCLI(f)
	if err != nil || result.Changed || result.WorkspaceArchive.Status != "archived" || !result.Ticket.ArchivedAt.Equal(*old.Ticket.ArchivedAt) {
		t.Fatalf("legacy archive cleanup: %s %v", output, err)
	}
}

func TestArchiveCompletedTicketWithoutAgent(t *testing.T) {
	f := archiveFixture(t, false)
	ctx := context.Background()
	manual, err := f.store.Create(ctx, tickets.CreateInput{Title: "Manual task", Project: "example-project", Workflow: "bugfix"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"triage", "fix"} {
		if _, err := f.store.Transition(ctx, manual.ID, stage); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.store.Transition(ctx, manual.ID, "done"); err != nil {
		t.Fatal(err)
	}
	result, err := f.store.Archive(ctx, manual.ID, true)
	if err != nil || result.WorkspaceArchive.Status != "not_linked" || result.Ticket.ArchivedAt == nil {
		t.Fatalf("unlinked archive: %+v %v", result, err)
	}
}

func TestArchiveUnfinishedTicketWithItsPaseoWorkspace(t *testing.T) {
	f := archiveFixture(t, false)
	result, output, err := archiveCLI(f)
	if err != nil || !result.Changed || result.Ticket.ArchivedAt == nil || result.Ticket.Stage == "done" || result.WorkspaceArchive.Status != "archived" {
		t.Fatalf("archive unfinished: %s %v", output, err)
	}
	var out bytes.Buffer
	if err := cli.Run(context.Background(), []string{"ticket", "delete", strconv.FormatInt(f.id, 10)}, &out, io.Discard); err != nil {
		t.Fatalf("delete archived: %s %v", out.String(), err)
	}
	if _, err := f.store.Get(context.Background(), f.id); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("deleted ticket remains: %v", err)
	}
}

func TestArchiveKeepsTicketOnRuntimeFailure(t *testing.T) {
	f := archiveFixture(t, false)
	// Reach done first, then test an offline daemon.
	w := f.config.Spec.Workflows["feature"]
	for i := range w.Stages {
		w.Stages[i].Verification = workflow.Verification{}
	}
	f.config.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(context.Background(), f.config); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Transition(context.Background(), f.id, "done"); err != nil {
		t.Fatal(err)
	}
	f.paseo.use("unavailable")
	result, output, err := archiveCLI(f)
	if err != nil || result.Ticket.ArchivedAt == nil || result.WorkspaceArchive.Status != "unavailable" || result.WorkspaceArchive.Error == "" {
		t.Fatalf("runtime failure blocked ticket archive: %s %v", output, err)
	}
	f.paseo.use("wrong-host")
	wrong, _, err := archiveCLI(f)
	if err != nil || wrong.WorkspaceArchive.Status != "unavailable" {
		t.Fatalf("host mismatch: %+v %v", wrong, err)
	}
	if _, err := os.Stat(filepath.Join(f.directory, "archive-calls")); !os.IsNotExist(err) {
		t.Fatal("archived an agent on the wrong host")
	}
	f.paseo.use("")
	retry, output, err := archiveCLI(f)
	if err != nil || retry.Changed || retry.WorkspaceArchive.Status != "archived" || !retry.Ticket.ArchivedAt.Equal(*result.Ticket.ArchivedAt) {
		t.Fatalf("retry cleanup: %s %v", output, err)
	}
}

func TestArchiveWaitsForRetrosUnlessForced(t *testing.T) {
	f := archiveFixture(t, false)
	ctx := context.Background()
	f.config.Spec.Retro = &workflow.Retro{Enabled: true}
	if _, err := f.store.Apply(ctx, f.config); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Transition(ctx, f.id, "done"); err != nil {
		t.Fatal(err)
	}
	if current, err := f.store.Get(ctx, f.id); err != nil || current.RetroPending == nil {
		t.Fatalf("no retro request was queued: %+v %v", current.RetroRequests, err)
	}
	_, output, err := archiveCLI(f)
	if err == nil || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "outstanding retro request") {
		t.Fatalf("archive without force: %s %v", output, err)
	}
	if current, _ := f.store.Get(ctx, f.id); current.ArchivedAt != nil {
		t.Fatal("refused archive changed the ticket")
	}
	result, output, err := archiveCLI(f, "--force")
	if err != nil || !result.Changed || result.Ticket.ArchivedAt == nil || result.WorkspaceArchive.Status != "archived" {
		t.Fatalf("forced archive: %s %v", output, err)
	}
}
