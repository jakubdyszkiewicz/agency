package cli_test

import (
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

	"golang.org/x/net/websocket"

	"awf/internal/cli"
	"awf/internal/tickets"
	"awf/internal/workflow"
)

func TestDispatchLaunchesIndependentWorktreeAndLinksAgent(t *testing.T) {
	t.Setenv("AWF_SIGNING_KEY", "test-only-signing-key-32-characters-long")
	dir := t.TempDir()
	store, err := tickets.Open(filepath.Join(dir, "awf.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	data, err := os.ReadFile("../../examples/awf-workflow.yaml")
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
	t.Setenv("AWF_SERVER", srv.URL)
	t.Setenv("PASEO_AGENT_ID", "must-not-become-parent")
	t.Setenv("PASEO_AGENT_CWD", "must-not-be-inherited")
	t.Setenv("FAKE_PASEO_PATH", dir)
	paseoAPI := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		var hello, request map[string]any
		if websocket.JSON.Receive(ws, &hello) != nil {
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{"type": "session", "message": map[string]any{"type": "status", "payload": map[string]any{"status": "server_info", "serverId": "host-test"}}})
		if websocket.JSON.Receive(ws, &request) != nil {
			return
		}
		projects := []map[string]string{}
		if os.Getenv("FAKE_MISSING_PROJECT") != "1" {
			projects = append(projects, map[string]string{"projectId": "prj_local", "projectKey": "remote:github.com/example/project", "projectRootPath": "/paseo-only/project"})
			if os.Getenv("FAKE_DUPLICATE_PROJECT") == "1" {
				projects = append(projects, map[string]string{"projectId": "prj_local2", "projectKey": "remote:github.com/example/project", "projectRootPath": "/paseo-only/other"})
			}
		}
		_ = websocket.JSON.Send(ws, map[string]any{"type": "session", "message": map[string]any{"type": "project.list.response", "payload": map[string]any{"requestId": "awf-project-list", "projects": projects}}})
	}))
	defer paseoAPI.Close()
	t.Setenv("AWF_SERVER_PASEO_HOST", strings.TrimPrefix(paseoAPI.URL, "http://"))
	log := filepath.Join(dir, "calls")
	t.Setenv("FAKE_PASEO_LOG", log)
	script := `#!/bin/sh
if [ -n "$PASEO_AGENT_ID" ] || [ -n "$PASEO_AGENT_CWD" ]; then echo 'inherited parent' >&2; exit 9; fi
printf '%s\n' "$@" >> "$FAKE_PASEO_LOG"
case "$1/$2" in
  status/--json) printf '{"serverId":"host-test","home":"%s"}' "$FAKE_PASEO_PATH" ;;
  project/ls) if [ "$FAKE_MISSING_PROJECT" = 1 ]; then printf '[]'; elif [ "$FAKE_DUPLICATE_PROJECT" = 1 ]; then printf '[{"projectId":"prj_local","path":"%s"},{"projectId":"prj_local2","path":"%s"}]' "$FAKE_PASEO_PATH" "$FAKE_PASEO_PATH"; else printf '[{"projectId":"prj_local","path":"%s"}]' "$FAKE_PASEO_PATH"; fi ;;
  workspace/create) printf '{"workspaceId":"workspace-test","cwd":"%s"}' "$FAKE_PASEO_PATH" ;;
  run/*) if [ "$FAKE_BAD_LAUNCH" = 1 ]; then printf 'unconfirmed'; else printf '{"agentId":"agent-test","status":"running"}'; fi ;;
  inspect/*) printf '{"Id":"agent-test","Archived":false}' ;;
  send/*) printf '{}' ;;
  *) echo 'unexpected command' >&2; exit 8 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "paseo"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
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
	t.Cleanup(func() { os.RemoveAll(filepath.Join(cache, "awf", "dispatch", receipt.DispatchID)) })
	if receipt.AgentID != "agent-test" || receipt.Status != "launched" || receipt.Workspace.ID != "workspace-test" || !strings.HasPrefix(receipt.Workspace.Branch, "awf/example-project-") {
		t.Fatalf("launch receipt: %s", output)
	}
	saved, err := store.Get(context.Background(), first.ID)
	if err != nil || saved.Stage != "backlog" || saved.Agent == nil || saved.Agent.AgentID != "agent-test" {
		t.Fatalf("launcher must link without transitioning: %+v %v", saved, err)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--project\nprj_local", "--isolation\nworktree", "--no-background", "--thinking\nhigh", "--mode\nauto-review", "AWF_SERVER=http://127.0.0.1:4321", "AWF_DISPATCH_ID=" + receipt.DispatchID, "AWF_PASEO_WORKSPACE_ID=workspace-test", "--no-wait", "---\naction: instructions", "awf ticket transition --to design"} {
		if !strings.Contains(string(calls), want) {
			t.Fatalf("launch missing %q:\n%s", want, calls)
		}
	}
	if _, err := run(first.ID); err == nil {
		t.Fatal("redispatch launched a second agent")
	}
	after, _ := os.ReadFile(log)
	if !bytes.Equal(calls, after) {
		t.Fatal("redispatch contacted Paseo")
	}
	// Known preparation failures release the reservation for a safe retry.
	second := create()
	t.Setenv("FAKE_MISSING_PROJECT", "1")
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("preparation failure: %v", err)
	}
	t.Setenv("FAKE_MISSING_PROJECT", "")
	t.Setenv("FAKE_DUPLICATE_PROJECT", "1")
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "multiple active projects") {
		t.Fatalf("ambiguous project: %v", err)
	}
	t.Setenv("FAKE_DUPLICATE_PROJECT", "")
	t.Setenv("FAKE_BAD_LAUNCH", "1")
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "outcome could not be confirmed") {
		t.Fatalf("uncertain launch: %v", err)
	}
	calls, _ = os.ReadFile(log)
	if _, err := run(second.ID); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("uncertain launch allowed a retry: %v", err)
	}
	after, _ = os.ReadFile(log)
	if !bytes.Equal(calls, after) {
		t.Fatal("uncertain launch was retried")
	}
	// Remove only temporary CLI copies created by this test's dispatch attempts.
	entries, _ := os.ReadDir(filepath.Join(cache, "awf", "dispatch"))
	for _, entry := range entries {
		if strings.Contains(string(calls), "AWF_DISPATCH_ID="+entry.Name()+"\n") {
			os.RemoveAll(filepath.Join(cache, "awf", "dispatch", entry.Name()))
		}
	}
}
