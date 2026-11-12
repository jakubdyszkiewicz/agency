package paseo_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
	"github.com/jakubdyszkiewicz/paseo-go-sdk/protocol"
)

// TestLiveDaemon drives a real daemon through every operation the SDK offers.
// It runs only when PASEO_SDK_TEST_ENDPOINT names a disposable daemon with a
// registered Git project at PASEO_SDK_TEST_PROJECT (default /test/project) and
// the mock provider enabled.
func TestLiveDaemon(t *testing.T) {
	endpoint := os.Getenv("PASEO_SDK_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("set PASEO_SDK_TEST_ENDPOINT to run against a disposable daemon")
	}
	projectDir := os.Getenv("PASEO_SDK_TEST_PROJECT")
	if projectDir == "" {
		projectDir = "/test/project"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, err := paseo.Dial(ctx, paseo.Options{Endpoint: endpoint, Password: os.Getenv("PASEO_SDK_TEST_PASSWORD")})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.ServerID() == "" {
		t.Fatal("no server ID")
	}

	projects, err := c.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var projectID string
	for _, p := range projects {
		if p.ProjectRootPath == projectDir {
			projectID = p.ProjectId
		}
	}
	if projectID == "" {
		t.Fatalf("project %s is not registered: %+v", projectDir, projects)
	}

	branch := "sdk-" + strings.ToLower(time.Now().Format("150405.000000"))
	branch = strings.ReplaceAll(branch, ".", "-")
	workspace, err := c.CreateWorkspace(ctx, protocol.WorkspaceCreateRequest{
		Title: paseo.Ptr("SDK live test"), Background: paseo.Ptr(false),
		Source: paseo.WorktreeSource(projectDir, projectID, "main", branch),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.ArchiveWorkspace(context.Background(), workspace.Id) })
	dir := paseo.Value(workspace.WorkspaceDirectory)
	if !strings.HasPrefix(dir, "/") {
		t.Fatalf("workspace directory: %+v", workspace)
	}
	workspaces, err := c.ListWorkspaces(ctx, paseo.WorkspaceFilter{IncludeBackground: true})
	if err != nil || !containsWorkspace(workspaces, workspace.Id) {
		t.Fatalf("list workspaces: %v", err)
	}

	label := "sdk-" + branch
	var create protocol.AgentCreateRequest
	create.Config.Provider, create.Config.Cwd = "mock", dir
	create.Config.Model, create.Config.ModeId, create.Config.Title = paseo.Ptr("e2e-fast-stream"), paseo.Ptr("load-test"), paseo.Ptr("SDK agent")
	create.WorkspaceId = paseo.Ptr(workspace.Id)
	create.Env = paseo.Ptr(map[string]string{"SDK_TEST": "1"})
	create.Labels = paseo.Ptr(map[string]string{"sdk-test": label})
	create.InitialPrompt = paseo.Ptr("Hello from the SDK")
	agent, err := c.CreateAgent(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	fetched, err := c.FetchAgent(ctx, agent.Id)
	if err != nil || fetched.Cwd != dir || paseo.Value(fetched.Labels)["sdk-test"] != label {
		t.Fatalf("fetch agent: %+v %v", fetched, err)
	}
	if _, err := c.FetchAgent(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, paseo.ErrNotFound) {
		t.Fatalf("missing agent: %v", err)
	}
	listed, err := c.ListAgents(ctx, paseo.AgentFilter{Labels: map[string]string{"sdk-test": label}})
	if err != nil || len(listed) != 1 || listed[0].Id != agent.Id {
		t.Fatalf("list agents by label: %+v %v", listed, err)
	}
	if err := c.SendAgentMessage(ctx, agent.Id, "A follow-up", protocol.SendAgentMessageRequestActiveTurnBehaviorSteer); err != nil {
		t.Fatal(err)
	}
	timeline, err := c.FetchAgentTimeline(ctx, protocol.FetchAgentTimelineRequestMessage{
		AgentId: agent.Id, Direction: paseo.Ptr(protocol.FetchAgentTimelineRequestMessageDirectionTail), Limit: paseo.Ptr(0),
		Projection: paseo.Ptr(protocol.FetchAgentTimelineRequestMessageProjectionProjected),
	})
	if err != nil || timeline.Payload.AgentId != agent.Id {
		t.Fatalf("timeline: %v", err)
	}

	terminal, err := c.CreateTerminal(ctx, workspace.Id, dir, "sdk-check")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SendTerminalInput(terminal.ID, "echo SDK_$((6*7))\n"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		capture, err := c.CaptureTerminal(ctx, terminal.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(capture.Lines, "\n"), "SDK_42") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal output: %q", capture.Lines)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := c.KillTerminal(ctx, terminal.ID); err != nil {
		t.Fatal(err)
	}

	if err := c.CancelAgent(ctx, agent.Id); err != nil {
		t.Fatal(err)
	}
	if err := c.ArchiveAgent(ctx, agent.Id); err != nil {
		t.Fatal(err)
	}
	archived, err := c.FetchAgent(ctx, agent.Id)
	if err != nil || archived.ArchivedAt == nil {
		t.Fatalf("archived agent: %+v %v", archived, err)
	}
	if err := c.ArchiveWorkspace(ctx, workspace.Id); err != nil {
		t.Fatal(err)
	}

	if dir := os.Getenv("PASEO_SDK_TEST_NEW_PROJECT"); dir != "" {
		project, err := c.AddProject(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.RemoveProject(ctx, project.ProjectId); err != nil {
			t.Fatal(err)
		}
	}
}

func containsWorkspace(workspaces []protocol.WorkspaceDescriptorPayload, id string) bool {
	for _, w := range workspaces {
		if w.Id == id {
			return true
		}
	}
	return false
}
