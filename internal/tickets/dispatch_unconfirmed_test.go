package tickets_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/tickets"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

// A server that stops while Paseo launches a dispatch's agent leaves the
// dispatch reserved with an outcome nobody can confirm, as with ticket 15:
// Paseo has an agent labelled with the dispatch that Agency never recorded. The
// ticket must say so instead of looking like an ordinary backlog ticket, and
// archiving it must succeed and archive the agent the dispatch created.
func TestUnconfirmedDispatchIsShownAndArchivingAbandonsItsAgent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "dispatch.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, definition(t)); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Interrupted", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.BeginDispatch(ctx, ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDispatch(ctx, ticket.ID, d.ID, "launching", ""); err != nil {
		t.Fatal(err)
	}
	// The server stops before Paseo answers the launch.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	daemon := paseotest.New(t)
	daemon.ServerID = "host"
	t.Setenv("AGENCY_SERVER_PASEO_HOST", daemon.Endpoint())
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "")
	agent := map[string]any{"id": "orphan", "cwd": "/worktrees/orphan", "provider": "codex", "status": "idle", "labels": map[string]string{"agency-dispatch": d.ID, "agency-ticket": "1"}}
	daemon.Handle("fetch_agents_request", func(r paseotest.Request) paseotest.Response {
		var entries []any
		filter, _ := r.Field("filter").(map[string]any)
		labels, _ := filter["labels"].(map[string]any)
		if labels["agency-dispatch"] == d.ID || labels["agency-ticket"] != nil {
			entries = append(entries, map[string]any{"agent": agent, "project": map[string]any{}})
		}
		return paseotest.Response{Type: "fetch_agents_response", Payload: map[string]any{"entries": entries, "pageInfo": map[string]any{"hasMore": false}}}
	})
	daemon.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agent, "error": nil}))
	daemon.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{
		"entries": []any{map[string]any{"id": "orphan-workspace", "workspaceDirectory": "/worktrees/orphan", "workspaceKind": "worktree"}}, "pageInfo": map[string]any{"hasMore": false},
	}))
	daemon.Handle("archive_workspace_request", func(r paseotest.Request) paseotest.Response {
		return paseotest.Response{Type: "archive_workspace_response", Payload: map[string]any{"workspaceId": r.Field("workspaceId"), "archivedAt": nil, "error": nil}}
	})
	daemon.Handle("archive_agent_request", func(r paseotest.Request) paseotest.Response {
		return paseotest.Response{Type: "agent_archived", Payload: map[string]any{"agentId": r.Field("agentId")}}
	})
	daemon.Handle("cancel_agent_request", paseotest.Reply("cancel_agent_response", map[string]any{"error": nil}))

	// The restarted server.
	s, err = tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stuck, err := s.Get(ctx, ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	stuck.ApplyStatus(nil, time.Now())
	if stuck.Status == tickets.StatusBacklog || !strings.Contains(stuck.StatusReason, d.ID) {
		t.Fatalf("a ticket with an unconfirmed dispatch looks like an ordinary backlog ticket: %s %q", stuck.Status, stuck.StatusReason)
	}
	result, err := s.Archive(ctx, ticket.ID, false)
	if err != nil {
		t.Fatalf("archive with an unconfirmed dispatch: %v", err)
	}
	if result.Ticket.ArchivedAt == nil {
		t.Fatalf("archive: %+v", result)
	}
	archivedWorkspace := false
	for _, r := range daemon.Requests("archive_workspace_request") {
		archivedWorkspace = archivedWorkspace || r.Field("workspaceId") == "orphan-workspace"
	}
	archivedAgent := false
	for _, r := range daemon.Requests("archive_agent_request") {
		archivedAgent = archivedAgent || r.Field("agentId") == "orphan"
	}
	if !archivedWorkspace && !archivedAgent {
		t.Fatalf("archive left the dispatch's agent running; Paseo requests: %d", len(daemon.Requests()))
	}
}
