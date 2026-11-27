package server

import (
	"agency/internal/agentruntime/agenttest"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"agency/internal/api"
	"agency/internal/tickets"
	"agency/internal/workflow"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

// A client that goes away while Paseo creates the agent must not leave the
// dispatch reserved and unconfirmed: once Agency has reserved it, Agency finishes the
// launch, records the agent and delivers its instructions on its own.
func TestDispatchFinishesWhenTheClientGoesAwayDuringLaunch(t *testing.T) {
	t.Setenv("AGENCY_SIGNING_KEY", "test-only-signing-key-32-characters-long")
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "")
	dir := t.TempDir()
	store, err := tickets.Open(filepath.Join(dir, "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	data, err := os.ReadFile("../../examples/agency-workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	ticket, err := store.Create(context.Background(), tickets.CreateInput{Title: "Interrupted dispatch", Project: config.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}

	// The HTTP request context, cancelled when the client disconnects.
	request, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	daemon := paseotest.New(t)
	daemon.ServerID = "host"
	t.Setenv("AGENCY_SERVER_PASEO_HOST", daemon.Endpoint())
	(&agenttest.Terminals{Dir: agenttest.Repo(t), ProjectPath: "/repo"}).Install(daemon)
	daemon.Handle("project.list.request", paseotest.Reply("project.list.response", map[string]any{"projects": []any{
		map[string]any{"projectId": "prj", "projectKey": config.PaseoProjectKey(), "projectRootPath": "/repo"},
	}}))
	daemon.Handle("workspace.create.request", paseotest.Reply("workspace.create.response", map[string]any{"workspace": map[string]any{"id": "workspace", "workspaceDirectory": dir, "workspaceKind": "worktree"}, "error": nil}))
	agent := map[string]any{"id": "agent", "cwd": dir, "provider": "codex", "status": "idle"}
	daemon.Handle("agent.create.request", func(paseotest.Request) paseotest.Response {
		// Paseo creates the agent; the client goes away before the reply.
		disconnect()
		time.Sleep(300 * time.Millisecond)
		return paseotest.Response{Type: "agent.create.response", Payload: map[string]any{"agent": agent, "error": nil}}
	})
	daemon.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agent, "error": nil}))
	daemon.Handle("send_agent_message_request", paseotest.Reply("send_agent_message_response", map[string]any{"agentId": "agent", "accepted": true, "error": nil}))

	h := &handler{store: store}
	response, err := h.LaunchDispatch(request, api.LaunchDispatchRequestObject{
		Id:   strconv.FormatInt(ticket.ID, 10),
		Body: &api.LaunchDispatchRequest{Base: "main", ServerUrl: "http://agency.internal:8080"},
	})
	if err != nil {
		t.Fatalf("the dispatch failed after the client went away: %v", err)
	}
	if receipt, ok := response.(api.LaunchDispatch200JSONResponse); !ok || receipt.AgentId != "agent" || receipt.Status != "launched" {
		t.Fatalf("receipt: %#v", response)
	}
	saved, err := store.Get(context.Background(), ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Agent == nil || saved.Agent.AgentID != "agent" || saved.Agent.WorkspaceID != "workspace" {
		t.Fatalf("Agency did not record the agent it launched: %+v", saved.Agent)
	}
	if sends := daemon.Requests("send_agent_message_request"); len(sends) != 1 {
		t.Fatalf("instructions were sent %d times", len(sends))
	}
}
