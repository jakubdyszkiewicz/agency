package paseo_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
	"github.com/jakubdyszkiewicz/paseo-go-sdk/protocol"
)

func dial(t *testing.T, s *paseotest.Server, opts paseo.Options) *paseo.Client {
	t.Helper()
	opts.Endpoint = s.Endpoint()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := paseo.Dial(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestDialReportsServerInfoAndSendsHello(t *testing.T) {
	s := paseotest.New(t)
	s.ServerID = "srv_1"
	c := dial(t, s, paseo.Options{ClientID: "client-1", Password: "pw"})
	if c.ServerID() != "srv_1" {
		t.Fatalf("server ID %q", c.ServerID())
	}
	hello := s.Hellos()[0]
	auth, _ := hello["auth"].(map[string]any)
	if hello["clientId"] != "client-1" || hello["clientType"] != "cli" || hello["protocolVersion"] != float64(1) || auth["password"] != "pw" {
		t.Fatalf("hello: %v", hello)
	}
}

func TestDialReportsRejectedPassword(t *testing.T) {
	s := paseotest.New(t)
	s.Password = "secret"
	for password, reason := range map[string]protocol.WSHelloRejectedMessageReason{"": "password_required", "wrong": "incorrect_password"} {
		_, err := paseo.Dial(ctx(t), paseo.Options{Endpoint: s.Endpoint(), Password: password})
		var rejected *paseo.HelloRejectedError
		if !errors.As(err, &rejected) || rejected.Reason != reason {
			t.Fatalf("password %q: %v", password, err)
		}
	}
	// A password in the endpoint wins over Options.Password.
	if _, err := paseo.Dial(ctx(t), paseo.Options{Endpoint: "ws://:secret@" + s.Endpoint(), Password: "wrong"}); err != nil {
		t.Fatal(err)
	}
}

func TestDialFailsFast(t *testing.T) {
	short, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := paseo.Dial(short, paseo.Options{Endpoint: "127.0.0.1:1"}); err == nil {
		t.Fatal("dialed a closed port")
	}
	if _, err := paseo.Dial(short, paseo.Options{Endpoint: "http://example.com"}); err == nil {
		t.Fatal("accepted an http endpoint")
	}
}

func TestConcurrentCallsGetTheirOwnResponses(t *testing.T) {
	s := paseotest.New(t)
	s.Handle("fetch_agent_request", func(r paseotest.Request) paseotest.Response {
		id := r.Field("agentId").(string)
		return paseotest.Response{Type: "fetch_agent_response", Payload: map[string]any{"agent": map[string]any{"id": id, "provider": "mock", "cwd": "/w/" + id, "status": "idle"}, "error": nil}}
	})
	c := dial(t, s, paseo.Options{})
	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := range 50 {
		wg.Go(func() {
			id := fmt.Sprintf("agent-%d", i)
			a, err := c.FetchAgent(ctx(t), id)
			if err != nil || a.Id != id || a.Cwd != "/w/"+id {
				errs <- fmt.Errorf("%s: %+v %v", id, a, err)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestErrors(t *testing.T) {
	s := paseotest.New(t)
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": nil, "error": nil}))
	s.Handle("archive_workspace_request", paseotest.Reply("archive_workspace_response", map[string]any{"workspaceId": "w", "archivedAt": nil, "error": "workspace is busy"}))
	s.Handle("cancel_agent_request", paseotest.Error("Agent not found"))
	c := dial(t, s, paseo.Options{})
	if _, err := c.FetchAgent(ctx(t), "missing"); !errors.Is(err, paseo.ErrNotFound) {
		t.Fatalf("missing agent: %v", err)
	}
	var rpc *paseo.RPCError
	if err := c.ArchiveWorkspace(ctx(t), "w"); !errors.As(err, &rpc) || rpc.Message != "workspace is busy" {
		t.Fatalf("response error: %v", err)
	}
	if err := c.CancelAgent(ctx(t), "a"); !errors.As(err, &rpc) || rpc.Message != "Agent not found" || rpc.RequestType != "cancel_agent_request" {
		t.Fatalf("rpc_error: %v", err)
	}
	// A request the daemon never answers ends with its context.
	s.Handle("kill_terminal_request", paseotest.NoReply)
	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := c.KillTerminal(short, "t"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unanswered request: %v", err)
	}
}

func TestClosedClient(t *testing.T) {
	s := paseotest.New(t)
	c := dial(t, s, paseo.Options{})
	_ = c.Close()
	if _, err := c.ListProjects(ctx(t)); err == nil {
		t.Fatal("call on a closed client succeeded")
	}
}

func TestRequestShapes(t *testing.T) {
	s := paseotest.New(t)
	s.Handle("agent.create.request", func(r paseotest.Request) paseotest.Response {
		return paseotest.Response{Type: "agent.create.response", Payload: map[string]any{"agent": map[string]any{"id": "a1", "provider": "mock", "cwd": "/w", "status": "running"}, "error": nil}}
	})
	s.Handle("workspace.create.request", paseotest.Reply("workspace.create.response", map[string]any{"workspace": map[string]any{"id": "w1", "workspaceDirectory": "/w"}, "error": nil}))
	s.Handle("fetch_agents_request", paseotest.Reply("fetch_agents_response", map[string]any{"entries": []any{map[string]any{"agent": map[string]any{"id": "a1"}, "project": map[string]any{}}}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("send_agent_message_request", paseotest.Reply("send_agent_message_response", map[string]any{"agentId": "a1", "accepted": true, "error": nil}))
	s.Handle("terminal_input", paseotest.NoReply)
	s.Handle("capture_terminal_request", paseotest.Reply("capture_terminal_response", map[string]any{"terminalId": "t", "lines": []string{"x"}, "totalLines": 1}))
	c := dial(t, s, paseo.Options{})

	var create protocol.AgentCreateRequest
	create.Config.Provider, create.Config.Cwd = "mock", "/w"
	create.Labels = paseo.Ptr(map[string]string{"k": "v"})
	if a, err := c.CreateAgent(ctx(t), create); err != nil || a.Id != "a1" {
		t.Fatalf("create agent: %+v %v", a, err)
	}
	r := s.Requests("agent.create.request")[0]
	if r.Field("subscribe") != true || r.Field("idempotencyKey") == "" || r.Field("requestId") == "" {
		t.Fatalf("agent.create.request: %s", r.Raw)
	}
	keyed := create
	keyed.IdempotencyKey = paseo.Ptr("stable")
	if _, err := c.CreateAgent(ctx(t), keyed); err != nil || s.Requests("agent.create.request")[1].Field("idempotencyKey") != "stable" {
		t.Fatalf("idempotency key not kept: %v", err)
	}

	w, err := c.CreateWorkspace(ctx(t), protocol.WorkspaceCreateRequest{Source: paseo.WorktreeSource("/repo", "p1", "main", "feature")})
	if err != nil || paseo.Value(w.WorkspaceDirectory) != "/w" {
		t.Fatalf("create workspace: %+v %v", w, err)
	}
	source := s.Requests("workspace.create.request")[0].Field("source").(map[string]any)
	if source["kind"] != "worktree" || source["action"] != "branch-off" || source["cwd"] != "/repo" || source["baseBranch"] != "main" || source["branchName"] != "feature" || source["projectId"] != "p1" {
		t.Fatalf("worktree source: %v", source)
	}

	if agents, err := c.ListAgents(ctx(t), paseo.AgentFilter{Labels: map[string]string{"agency-handoff": "h"}}); err != nil || len(agents) != 1 {
		t.Fatalf("list agents: %v %v", agents, err)
	}
	filter := s.Requests("fetch_agents_request")[0].Field("filter").(map[string]any)
	if filter["labels"].(map[string]any)["agency-handoff"] != "h" {
		t.Fatalf("label filter: %v", filter)
	}

	if err := c.SendAgentMessage(ctx(t), "a1", "hi", protocol.SendAgentMessageRequestActiveTurnBehaviorSteer); err != nil {
		t.Fatal(err)
	}
	if r := s.Requests("send_agent_message_request")[0]; r.Field("text") != "hi" || r.Field("activeTurnBehavior") != "steer" {
		t.Fatalf("send: %s", r.Raw)
	}

	if err := c.SendTerminalInput("t", "echo hi\n"); err != nil {
		t.Fatal(err)
	}
	if capture, err := c.CaptureTerminal(ctx(t), "t", 0); err != nil || capture.Lines[0] != "x" {
		t.Fatalf("capture: %+v %v", capture, err)
	}
	input := s.Requests("terminal_input")[0].Field("message").(map[string]any)
	if input["type"] != "input" || input["data"] != "echo hi\n" {
		t.Fatalf("terminal input: %v", input)
	}
	if r := s.Requests("capture_terminal_request")[0]; r.Field("start") != float64(0) || r.Field("stripAnsi") != true {
		t.Fatalf("capture request: %s", r.Raw)
	}
}

func TestListWorkspacesFollowsPages(t *testing.T) {
	s := paseotest.New(t)
	s.Handle("fetch_workspaces_request", func(r paseotest.Request) paseotest.Response {
		page := r.Field("page").(map[string]any)
		if page["cursor"] == nil {
			return paseotest.Response{Type: "fetch_workspaces_response", Payload: map[string]any{"entries": []any{map[string]any{"id": "w1"}}, "pageInfo": map[string]any{"hasMore": true, "nextCursor": "c2"}}}
		}
		return paseotest.Response{Type: "fetch_workspaces_response", Payload: map[string]any{"entries": []any{map[string]any{"id": "w2"}}, "pageInfo": map[string]any{"hasMore": false}}}
	})
	c := dial(t, s, paseo.Options{})
	got, err := c.ListWorkspaces(ctx(t), paseo.WorkspaceFilter{IncludeBackground: true})
	if err != nil || len(got) != 2 || got[0].Id != "w1" || got[1].Id != "w2" {
		t.Fatalf("pages: %+v %v", got, err)
	}
	if f := s.Requests()[0].Field("filter").(map[string]any); f["includeBackground"] != true {
		t.Fatalf("filter: %v", f)
	}
}
