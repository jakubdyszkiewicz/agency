package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/agentstate"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

func TestBoardSnapshot(t *testing.T) {
	ctx := context.Background()
	store, err := tickets.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler := authenticatedTestHandler(t, store, "")
	read := func() tickets.Board {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/board", nil))
		if response.Code != 200 {
			t.Fatalf("board: %d %s", response.Code, response.Body)
		}
		var board tickets.Board
		if err := json.Unmarshal(response.Body.Bytes(), &board); err != nil {
			t.Fatal(err)
		}
		if board.Projects == nil || board.Tickets == nil {
			t.Fatal("empty collections must be arrays")
		}
		return board
	}
	if board := read(); len(board.Projects) != 0 || len(board.Tickets) != 0 {
		t.Fatalf("nonempty initial board: %+v", board)
	}
	data, err := os.ReadFile("../workflow/testdata/guidance.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(ctx, config); err != nil {
		t.Fatal(err)
	}
	assigned, err := store.Create(ctx, tickets.CreateInput{Title: "Assigned", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	unassigned, err := store.Create(ctx, tickets.CreateInput{Title: "Unassigned"})
	if err != nil {
		t.Fatal(err)
	}
	board := read()
	if len(board.Projects) != 1 || len(board.Projects[0].Spec.Workflows) != 2 || len(board.Tickets) != 2 {
		t.Fatalf("board: %+v", board)
	}
	if board.Tickets[0].ID != unassigned.ID || board.Tickets[1].ID != assigned.ID || board.Tickets[1].Stage != "backlog" || board.Tickets[1].Prompt == "" {
		t.Fatalf("ticket order or guidance: %+v", board.Tickets)
	}
	for _, stage := range []string{"design", "implement"} {
		if _, err := store.Transition(ctx, assigned.ID, stage); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Transition(ctx, assigned.ID, "done"); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, unassigned.ID); err != nil {
		t.Fatal(err)
	}
	board = read()
	if len(board.Tickets) != 1 || board.Tickets[0].Stage != "done" || !board.Tickets[0].Terminal {
		t.Fatalf("board did not reflect live changes: %+v", board)
	}
}

func TestTicketStatusUsesObservedAgentState(t *testing.T) {
	ctx := context.Background()
	store, err := tickets.Open(filepath.Join(t.TempDir(), "status.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	data, err := os.ReadFile("../workflow/testdata/guidance.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(ctx, config); err != nil {
		t.Fatal(err)
	}
	queued, err := store.Create(ctx, tickets.CreateInput{Title: "Queued", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	stalled, err := store.Create(ctx, tickets.CreateInput{Title: "Stalled", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, stalled.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Transition(ctx, stalled.ID, "design"); err != nil {
		t.Fatal(err)
	}
	idleSince := time.Now().Add(-time.Minute).UTC()
	handler := authenticatedTestHandler(t, store, "", func(id string) (agentstate.Observation, bool) {
		return agentstate.Observation{AgentID: id, State: agentstate.Idle, Since: idleSince, ObservedAt: time.Now()}, id == "agent"
	})
	get := func(path string, into any) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != 200 {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
		if err := json.Unmarshal(response.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	var board tickets.Board
	get("/api/v1/board", &board)
	statuses := map[int64]tickets.Status{}
	for _, ticket := range board.Tickets {
		statuses[ticket.ID] = ticket.Status
	}
	if statuses[queued.ID] != tickets.StatusBacklog || statuses[stalled.ID] != tickets.StatusAwaitingInput {
		t.Fatalf("board statuses: %+v", statuses)
	}
	var ticket tickets.Ticket
	get(fmt.Sprintf("/api/v1/tickets/%d", stalled.ID), &ticket)
	if ticket.Status != tickets.StatusAwaitingInput || ticket.StatusReason == "" || ticket.AgentState == nil || ticket.AgentState.State != agentstate.Idle || !ticket.AgentState.Since.Equal(idleSince) {
		t.Fatalf("ticket: %s %q %+v", ticket.Status, ticket.StatusReason, ticket.AgentState)
	}
}
