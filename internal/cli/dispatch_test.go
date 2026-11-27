package cli_test

import (
	"agency/internal/agentruntime/agenttest"
	"bytes"
	"context"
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
	"agency/internal/workflow"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

func TestDispatchLaunchesIndependentWorktreeAndLinksAgent(t *testing.T) {
	t.Setenv("AGENCY_SIGNING_KEY", "test-only-signing-key-32-characters-long")
	dir := t.TempDir()
	store, err := tickets.Open(filepath.Join(dir, "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	data, err := os.ReadFile("../../examples/agency-workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Older applied workflows omit mode; they must also get automatic access.
	config.Spec.Agents[0].Provider.Codex.Mode = ""
	if _, err := store.Apply(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(authenticatedTestHandler(t, store, "http://127.0.0.1:4321"))
	defer srv.Close()
	t.Setenv("AGENCY_SERVER", srv.URL)
	daemon := paseotest.New(t)
	daemon.ServerID = "host-test"
	missingProject, duplicateProject, badLaunch := false, false, false
	(&agenttest.Terminals{Dir: agenttest.Repo(t), ProjectPath: "/paseo-only/project"}).Install(daemon)
	daemon.Handle("project.list.request", func(paseotest.Request) paseotest.Response {
		projects := []any{}
		if !missingProject {
			projects = append(projects, map[string]any{"projectId": "prj_local", "projectKey": "remote:github.com/example/project", "projectRootPath": "/paseo-only/project"})
			if duplicateProject {
				projects = append(projects, map[string]any{"projectId": "prj_local2", "projectKey": "remote:github.com/example/project", "projectRootPath": "/paseo-only/other"})
			}
		}
		return paseotest.Response{Type: "project.list.response", Payload: map[string]any{"projects": projects}}
	})
	daemon.Handle("workspace.create.request", paseotest.Reply("workspace.create.response", map[string]any{"workspace": map[string]any{"id": "workspace-test", "workspaceDirectory": dir, "workspaceKind": "worktree"}, "error": nil}))
	daemon.Handle("agent.create.request", func(paseotest.Request) paseotest.Response {
		if badLaunch {
			return paseotest.Response{Type: "agent.create.response", Payload: map[string]any{"agent": nil, "error": nil}}
		}
		return paseotest.Response{Type: "agent.create.response", Payload: map[string]any{"agent": map[string]any{"id": "agent-test", "cwd": dir, "provider": "codex", "status": "running"}, "error": nil}}
	})
	daemon.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": map[string]any{"id": "agent-test", "cwd": dir, "provider": "codex", "status": "running"}, "error": nil}))
	daemon.Handle("send_agent_message_request", paseotest.Reply("send_agent_message_response", map[string]any{"agentId": "agent-test", "accepted": true, "error": nil}))
	t.Setenv("AGENCY_SERVER_PASEO_HOST", daemon.Endpoint())
	create := func() tickets.Ticket {
		t.Helper()
		ticket, err := store.Create(context.Background(), tickets.CreateInput{Title: "Test dispatch", Project: "example-project", Workflow: "feature"})
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	run := func(id int64) (string, error) {
		var out bytes.Buffer
		err := cli.Run(context.Background(), []string{"ticket", "dispatch", strconv.FormatInt(id, 10), "--agent-runtime=paseo", "--paseo-provider=codex", "--paseo-thinking=high", "--base=main", "-o=json"}, &out, io.Discard)
		return out.String(), err
	}
	first := create()
	output, err := run(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	var receipt struct {
		DispatchID string `json:"dispatch_id"`
		AgentID    string `json:"agent_id"`
		Status     string `json:"status"`
		Workspace  struct {
			ID     string `json:"workspace_id"`
			Branch string `json:"branch"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal([]byte(output), &receipt); err != nil {
		t.Fatal(err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(filepath.Join(cache, "agency", "dispatch", receipt.DispatchID)) })
	if receipt.AgentID != "agent-test" || receipt.Status != "launched" || receipt.Workspace.ID != "workspace-test" || !strings.HasPrefix(receipt.Workspace.Branch, "agency/example-project-") {
		t.Fatalf("launch receipt: %s", output)
	}
	saved, err := store.Get(context.Background(), first.ID)
	if err != nil || saved.Stage != "design" || saved.Agent == nil || saved.Agent.AgentID != "agent-test" {
		t.Fatalf("launcher must link and enter the first stage: %+v %v", saved, err)
	}
	var workspace map[string]any
	if err := daemon.Requests("workspace.create.request")[0].Decode(&workspace); err != nil {
		t.Fatal(err)
	}
	source := workspace["source"].(map[string]any)
	if source["kind"] != "worktree" || source["action"] != "branch-off" || source["projectId"] != "prj_local" || source["cwd"] != "/paseo-only/project" || workspace["background"] != false {
		t.Fatalf("workspace.create.request: %v", workspace)
	}
	var launch map[string]any
	if err := daemon.Requests("agent.create.request")[0].Decode(&launch); err != nil {
		t.Fatal(err)
	}
	agentConfig, env := launch["config"].(map[string]any), launch["env"].(map[string]any)
	if agentConfig["thinkingOptionId"] != "high" || agentConfig["modeId"] != "auto-review" || agentConfig["cwd"] != dir || env["AGENCY_SERVER"] != "http://127.0.0.1:4321" ||
		env["AGENCY_DISPATCH_ID"] != receipt.DispatchID || env["AGENCY_PASEO_WORKSPACE_ID"] != "workspace-test" || launch["workspaceId"] != "workspace-test" {
		t.Fatalf("agent.create.request: %v", launch)
	}
	instructions := daemon.Requests("send_agent_message_request")[0].Field("text").(string)
	for _, want := range []string{"---\naction: instructions", "agency ticket transition"} {
		if !strings.Contains(instructions, want) {
			t.Fatalf("instructions missing %q:\n%s", want, instructions)
		}
	}
	before := len(daemon.Requests())
	if _, err := run(first.ID); err == nil {
		t.Fatal("redispatch launched a second agent")
	}
	if len(daemon.Requests()) != before {
		t.Fatal("redispatch contacted Paseo")
	}
	// Known preparation failures release the reservation for a safe retry.
	second := create()
	missingProject = true
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("preparation failure: %v", err)
	}
	missingProject, duplicateProject = false, true
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "multiple active projects") {
		t.Fatalf("ambiguous project: %v", err)
	}
	duplicateProject, badLaunch = false, true
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "outcome could not be confirmed") {
		t.Fatalf("uncertain launch: %v", err)
	}
	before = len(daemon.Requests())
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("uncertain launch allowed a retry: %v", err)
	}
	if len(daemon.Requests()) != before {
		t.Fatal("uncertain launch was retried")
	}
	// Remove only temporary CLI copies created by this test's dispatch attempts.
	for _, r := range daemon.Requests("agent.create.request") {
		var launched map[string]any
		if r.Decode(&launched) == nil {
			if id, ok := launched["env"].(map[string]any)["AGENCY_DISPATCH_ID"].(string); ok && id != "" {
				os.RemoveAll(filepath.Join(cache, "agency", "dispatch", id))
			}
		}
	}
}
