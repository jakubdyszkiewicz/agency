package server_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"awf/internal/tickets"
	"awf/internal/workflow"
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
		handler.ServeHTTP(response, httptest.NewRequest("GET", "/api/v1/board", nil))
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
