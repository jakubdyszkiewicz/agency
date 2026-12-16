package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/agentruntime/agenttest"
	"agency/internal/workflow"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

// fakeDaemon starts a fake Paseo daemon that the runtime reaches through
// AGENCY_SERVER_PASEO_HOST, as host "host".
func fakeDaemon(t *testing.T) *paseotest.Server {
	t.Helper()
	s := paseotest.New(t)
	s.ServerID = "host"
	t.Setenv("AGENCY_SERVER_PASEO_HOST", s.Endpoint())
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "")
	return s
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func agentPayload(id, cwd string) map[string]any {
	return map[string]any{"id": id, "provider": "mock", "cwd": cwd, "status": "idle", "labels": map[string]string{}}
}

func workspacePayload(id, dir, kind string) map[string]any {
	return map[string]any{"id": id, "workspaceDirectory": dir, "workspaceKind": kind, "name": id}
}

func decode(t *testing.T, r paseotest.Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDaemonConnectionUsesServerSettingsOnly(t *testing.T) {
	s := fakeDaemon(t)
	s.Password = "server-password"
	// An agent session's own Paseo settings must not redirect or authenticate Agency.
	t.Setenv("PASEO_HOST", "wrong:1")
	t.Setenv("PASEO_PASSWORD", "wrong-password")
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("target", "/w"), "error": nil}))
	s.Handle("send_agent_message_request", paseotest.Reply("send_agent_message_response", map[string]any{"agentId": "target", "accepted": true, "error": nil}))
	if err := (Paseo{}).Notify(testContext(t), "host", "target", "x"); err == nil || !strings.Contains(err.Error(), "AGENCY_SERVER_PASEO_PASSWORD") {
		t.Fatalf("connected without the server password: %v", err)
	}
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "server-password")
	if err := (Paseo{}).Notify(testContext(t), "host", "target", "x"); err != nil {
		t.Fatal(err)
	}
	if hello := s.Hellos()[1]; hello["auth"].(map[string]any)["password"] != "server-password" {
		t.Fatalf("hello: %v", hello)
	}
}

func TestNotificationSendsMessageVerbatimToAnActiveAgent(t *testing.T) {
	s := fakeDaemon(t)
	archived := false
	s.Handle("fetch_agent_request", func(paseotest.Request) paseotest.Response {
		agent := agentPayload("target", "/w")
		if archived {
			agent["archivedAt"] = "2026-01-01T00:00:00Z"
		}
		return paseotest.Response{Type: "fetch_agent_response", Payload: map[string]any{"agent": agent, "error": nil}}
	})
	s.Handle("send_agent_message_request", paseotest.Reply("send_agent_message_response", map[string]any{"agentId": "target", "accepted": true, "error": nil}))
	// The agent's session supplies AGENCY_SERVER, AGENCY_TOKEN and PASEO_AGENT_ID, so
	// the message is delivered as written.
	const message = "Run agency ticket show 3 and agency project show p.\n> quoted"
	if err := (Paseo{}).Notify(testContext(t), "host", "target", message); err != nil {
		t.Fatal(err)
	}
	sent := decode(t, s.Requests("send_agent_message_request")[0])
	if sent["text"] != message || sent["agentId"] != "target" || sent["activeTurnBehavior"] != "steer" {
		t.Fatalf("send: %v", sent)
	}
	if err := (Paseo{}).Notify(testContext(t), "other-host", "target", message); err == nil {
		t.Fatal("notified an agent on another host")
	}
	archived = true
	if err := (Paseo{}).Notify(testContext(t), "host", "target", message); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("notified an archived agent: %v", err)
	}
	if n := len(s.Requests("send_agent_message_request")); n != 1 {
		t.Fatalf("%d sends", n)
	}
}

// baseRepo is a project checkout whose origin/main is one commit ahead of its
// local main, with a dirty working tree that dispatch must leave alone.
type baseRepo struct {
	dir, origin  string
	stale, ahead string
}

func newBaseRepo(t *testing.T) baseRepo {
	t.Helper()
	root := t.TempDir()
	origin, dir, other := filepath.Join(root, "origin.git"), filepath.Join(root, "repo"), filepath.Join(root, "other")
	gitIn(t, root, "init", "-q", "--bare", "-b", "main", origin)
	gitIn(t, root, "clone", "-q", origin, dir)
	gitIn(t, dir, "checkout", "-q", "-b", "main")
	commit := func(d, file string) string {
		if err := os.WriteFile(filepath.Join(d, file), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, d, "add", file)
		gitIn(t, d, "commit", "-qm", file)
		return gitIn(t, d, "rev-parse", "HEAD")
	}
	r := baseRepo{dir: dir, origin: origin, stale: commit(dir, "one.txt")}
	gitIn(t, dir, "tag", "v1")
	gitIn(t, dir, "push", "-q", "-u", "origin", "main")
	gitIn(t, root, "clone", "-q", origin, other)
	r.ahead = commit(other, "two.txt")
	gitIn(t, other, "push", "-q", "origin", "main")
	gitIn(t, other, "checkout", "-q", "-b", "release")
	gitIn(t, other, "push", "-q", "origin", "release")
	gitIn(t, dir, "branch", "local-only")
	if err := os.WriteFile(filepath.Join(dir, "wip.txt"), []byte("work in progress\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return r
}

// state is everything dispatch must not change in the main checkout.
func (r baseRepo) state(t *testing.T) string {
	t.Helper()
	return gitIn(t, r.dir, "rev-parse", "HEAD", "main", "local-only") + gitIn(t, r.dir, "status", "--porcelain") + gitIn(t, r.dir, "branch", "--list")
}

// prepare dispatches from base against a daemon whose terminals run in the repository.
func (r baseRepo) prepare(t *testing.T, base string) (Workspace, map[string]any, error) {
	t.Helper()
	s := fakeDaemon(t)
	(&agenttest.Terminals{Dir: r.dir, ProjectPath: r.dir}).Install(s)
	s.Handle("project.list.request", paseotest.Reply("project.list.response", map[string]any{"projects": []any{
		map[string]any{"projectId": "p1", "projectKey": "key-1", "projectRootPath": r.dir},
	}}))
	s.Handle("workspace.create.request", paseotest.Reply("workspace.create.response", map[string]any{"workspace": workspacePayload("w1", "/worktrees/w1", "worktree"), "error": nil}))
	w, err := (Paseo{}).Prepare(testContext(t), Request{DispatchID: "ABCDEFGH1234", TicketID: 7, Project: "proj", Title: "Fix it", Base: base, ProjectKey: "key-1"})
	var source map[string]any
	if reqs := s.Requests("workspace.create.request"); len(reqs) > 0 {
		source = decode(t, reqs[0])["source"].(map[string]any)
	}
	return w, source, err
}

func TestPrepareCreatesABranchWorktreeOfTheProject(t *testing.T) {
	r := newBaseRepo(t)
	w, source, err := r.prepare(t, "main")
	if err != nil {
		t.Fatal(err)
	}
	if w.ID != "w1" || w.Directory != "/worktrees/w1" || w.Branch != "agency/proj-7-abcdefgh" || w.HostID != "host" {
		t.Fatalf("workspace: %+v", w)
	}
	if source["kind"] != "worktree" || source["action"] != "branch-off" || source["cwd"] != r.dir || source["projectId"] != "p1" || source["branchName"] != "agency/proj-7-abcdefgh" {
		t.Fatalf("source: %v", source)
	}
	if _, err := (Paseo{}).Prepare(testContext(t), Request{DispatchID: "ABCDEFGH1234", ProjectKey: "unknown"}); err == nil {
		t.Fatal("an unknown project key was accepted")
	}
}

// With origin/main ahead of the stale local main, dispatch from main starts at
// origin/main and leaves the checkout exactly as it was.
func TestPrepareBranchesFromTheFetchedRemoteBase(t *testing.T) {
	r := newBaseRepo(t)
	before := r.state(t)
	w, source, err := r.prepare(t, "main")
	if err != nil {
		t.Fatal(err)
	}
	if source["baseBranch"] != "refs/remotes/origin/main" || w.Base.Ref != "origin/main" || w.Base.Commit != r.ahead || w.Base.Warning != "" {
		t.Fatalf("base: %+v source %v (want %s)", w.Base, source, r.ahead)
	}
	if after := r.state(t); after != before {
		t.Fatalf("the main checkout changed:\n%s\n---\n%s", before, after)
	}
	if got := gitIn(t, r.dir, "rev-parse", "main"); got != r.stale {
		t.Fatalf("local main moved to %s", got)
	}
}

func TestPrepareResolvesOtherBases(t *testing.T) {
	r := newBaseRepo(t)
	release := gitIn(t, r.dir, "ls-remote", "origin", "refs/heads/release")
	release = strings.Fields(release)[0]
	for _, c := range []struct{ base, ref, sent, commit string }{
		{"origin/main", "origin/main", "refs/remotes/origin/main", r.ahead},
		{"origin/release", "origin/release", "refs/remotes/origin/release", release},
		{"release", "origin/release", "refs/remotes/origin/release", release},
		{"v1", "v1", "refs/tags/v1", r.stale},
		{r.stale, r.stale, r.stale, r.stale},
		{"local-only", "local-only", "refs/heads/local-only", r.stale},
	} {
		w, source, err := r.prepare(t, c.base)
		if err != nil || w.Base.Ref != c.ref || w.Base.Commit != c.commit || source["baseBranch"] != c.sent || w.Base.Warning != "" {
			t.Errorf("base %q: %+v %v source %v, want %s at %s", c.base, w.Base, err, source, c.ref, c.commit)
		}
	}
	if w, _, err := r.prepare(t, "no-such-branch"); err == nil || !strings.Contains(err.Error(), "no-such-branch") {
		t.Fatalf("an unknown base created a workspace: %+v %v", w, err)
	}
	if _, _, err := r.prepare(t, "--upload-pack=x"); err == nil {
		t.Fatal("an option was accepted as a base")
	}
}

// A failed fetch falls back to the local ref with a warning; a repository
// without an origin is not a failure.
func TestPrepareFallsBackWhenTheFetchFails(t *testing.T) {
	r := newBaseRepo(t)
	gitIn(t, r.dir, "remote", "set-url", "origin", filepath.Join(r.dir, "missing.git"))
	w, source, err := r.prepare(t, "main")
	if err != nil {
		t.Fatal(err)
	}
	if source["baseBranch"] != "refs/heads/main" || w.Base.Ref != "main" || w.Base.Commit != r.stale || !strings.Contains(w.Base.Warning, "could not fetch origin") {
		t.Fatalf("base after a failed fetch: %+v source %v", w.Base, source)
	}
	gitIn(t, r.dir, "remote", "remove", "origin")
	w, _, err = r.prepare(t, "main")
	if err != nil || w.Base.Warning != "" || w.Base.Commit != r.stale {
		t.Fatalf("base without an origin: %+v %v", w.Base, err)
	}
}

// A fetch that runs to its timeout falls back to the local ref like a failed
// one: the Paseo calls after it keep their own budget.
func TestPrepareFallsBackWhenTheFetchHangs(t *testing.T) {
	r := newBaseRepo(t)
	gitIn(t, r.dir, "config", "remote.origin.uploadpack", "sleep 5; git-upload-pack")
	defer func(timeout, fetch time.Duration) { paseoTimeout, fetchTimeout = timeout, fetch }(paseoTimeout, fetchTimeout)
	paseoTimeout, fetchTimeout = 2*time.Second, 3*time.Second
	w, source, err := r.prepare(t, "main")
	if err != nil {
		t.Fatalf("a hanging fetch failed the dispatch: %v", err)
	}
	if source["baseBranch"] != "refs/heads/main" || w.Base.Commit != r.stale || !strings.Contains(w.Base.Warning, "could not fetch origin") {
		t.Fatalf("base after a hanging fetch: %+v source %v", w.Base, source)
	}
}

func TestCreateHandoffStartsTheAgentInTheWorkspaceWithItsToken(t *testing.T) {
	s := fakeDaemon(t)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("workspace", "/worktrees/ws", "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("agent.create.request", paseotest.Reply("agent.create.response", map[string]any{"agent": agentPayload("session", "/worktrees/ws"), "error": nil}))
	id, err := (Paseo{}).CreateHandoffAgent(testContext(t), Request{Token: "test-credential", AgentName: "tester", Provider: "codex", DispatchID: "dispatch", HandoffID: "handoff", TicketID: 1, Project: "project", Title: "Ticket", ServerURL: "http://agency:8080", Model: "m"}, "host", "workspace")
	if err != nil || id != "session" {
		t.Fatalf("handoff launch: %s %v", id, err)
	}
	req := decode(t, s.Requests("agent.create.request")[0])
	config, env, labels := req["config"].(map[string]any), req["env"].(map[string]any), req["labels"].(map[string]any)
	if config["provider"] != "codex" || config["cwd"] != "/worktrees/ws" || config["model"] != "m" || config["modeId"] != "auto-review" || config["title"] != "Agency #1: tester: Ticket" || req["workspaceId"] != "workspace" {
		t.Fatalf("config: %v", req)
	}
	if env["AGENCY_TOKEN"] != "test-credential" || env["AGENCY_SERVER"] != "http://agency:8080" || env["AGENCY_PASEO_HOST_ID"] != "host" || env["AGENCY_PASEO_WORKSPACE_ID"] != "workspace" || env["AGENCY_DISPATCH_ID"] != "dispatch" {
		t.Fatalf("env: %v", env)
	}
	if labels["agency-handoff"] != "handoff" || labels["agency-agent"] != "tester" || labels["agency-ticket"] != "1" || labels["agency-project"] != "project" {
		t.Fatalf("labels: %v", labels)
	}
	if !strings.Contains(req["initialPrompt"].(string), "Agency is preparing a ticket handoff") {
		t.Fatalf("prompt: %v", req["initialPrompt"])
	}
	if _, err := (Paseo{}).CreateHandoffAgent(testContext(t), Request{AgentName: "tester"}, "other-host", "workspace"); err == nil {
		t.Fatal("launched on another host")
	}
}

func TestLaunchLeadGivesTheLeadAgencySettingsAndNoPaseoCredentials(t *testing.T) {
	s := fakeDaemon(t)
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "")
	t.Setenv("PASEO_PASSWORD", "ambient")
	s.Handle("agent.create.request", paseotest.Reply("agent.create.response", map[string]any{"agent": agentPayload("lead-session", "/repo"), "error": nil}))
	agent, err := (Paseo{}).LaunchLead(testContext(t), LeadRequest{
		Project: "project", AgentName: "lead", SessionID: "session-1", ServerURL: "http://agency:8080", Token: "lead-credential", Prompt: "wait",
		Provider: "mock", Model: "m", Mode: "load-test",
	}, Workspace{ID: "main-workspace", Directory: "/repo", HostID: "host"})
	if err != nil || agent.ID != "lead-session" {
		t.Fatalf("launch: %+v %v", agent, err)
	}
	r := s.Requests("agent.create.request")[0]
	req := decode(t, r)
	env := req["env"].(map[string]any)
	if len(env) != 2 || env["AGENCY_SERVER"] != "http://agency:8080" || env["AGENCY_TOKEN"] != "lead-credential" {
		t.Fatalf("the lead's environment: %v", env)
	}
	labels := req["labels"].(map[string]any)
	if labels["agency-project"] != "project" || labels["agency-lead"] != "session-1" || labels["agency-server"] != "http://agency:8080" || labels["agency-agent"] != "lead" {
		t.Fatalf("labels: %v", labels)
	}
	if config := req["config"].(map[string]any); config["cwd"] != "/repo" || config["modeId"] != "load-test" || req["workspaceId"] != "main-workspace" {
		t.Fatalf("config: %v", req)
	}
	for _, forbidden := range []string{"PASEO_HOST", "PASEO_PASSWORD", "ambient", "AGENCY_PASEO", "worktree"} {
		if strings.Contains(string(r.Raw), forbidden) {
			t.Fatalf("the lead launch carries %q: %s", forbidden, r.Raw)
		}
	}
}

func TestPrepareLeadReusesTheProjectsLocalWorkspace(t *testing.T) {
	s := fakeDaemon(t)
	s.Handle("project.list.request", paseotest.Reply("project.list.response", map[string]any{"projects": []any{map[string]any{"projectId": "p1", "projectKey": "key", "projectRootPath": "/repo"}}}))
	workspaces := []any{workspacePayload("worktree", "/repo", "worktree"), workspacePayload("hidden", "/repo/", "local_checkout")}
	workspaces[1].(map[string]any)["background"] = true
	s.Handle("fetch_workspaces_request", func(paseotest.Request) paseotest.Response {
		return paseotest.Response{Type: "fetch_workspaces_response", Payload: map[string]any{"entries": workspaces, "pageInfo": map[string]any{"hasMore": false}}}
	})
	s.Handle("workspace.create.request", paseotest.Reply("workspace.create.response", map[string]any{"workspace": workspacePayload("created", "/repo", "local_checkout"), "error": nil}))
	// A background local workspace is reused when it is the only one.
	w, err := (Paseo{}).PrepareLead(testContext(t), LeadRequest{Project: "project", ProjectKey: "key"})
	if err != nil || w.ID != "hidden" || w.Directory != "/repo" {
		t.Fatalf("reuse: %+v %v", w, err)
	}
	if filter := decode(t, s.Requests("fetch_workspaces_request")[0])["filter"].(map[string]any); filter["includeBackground"] != true {
		t.Fatalf("background workspaces not listed: %v", filter)
	}
	workspaces = workspaces[:1]
	w, err = (Paseo{}).PrepareLead(testContext(t), LeadRequest{Project: "project", ProjectKey: "key"})
	if err != nil || w.ID != "created" {
		t.Fatalf("create: %+v %v", w, err)
	}
	req := decode(t, s.Requests("workspace.create.request")[0])
	if source := req["source"].(map[string]any); source["kind"] != "directory" || source["path"] != "/repo" || source["projectId"] != "p1" || req["title"] != "Agency lead: project" {
		t.Fatalf("workspace.create.request: %v", req)
	}
}

func TestFindLabeledAgents(t *testing.T) {
	s := fakeDaemon(t)
	var entries []any
	s.Handle("fetch_agents_request", func(paseotest.Request) paseotest.Response {
		return paseotest.Response{Type: "fetch_agents_response", Payload: map[string]any{"entries": entries, "pageInfo": map[string]any{"hasMore": false}}}
	})
	if id, err := (Paseo{}).FindLeadAgent(testContext(t), "host", "session-9"); err != nil || id != "" {
		t.Fatalf("none: %q %v", id, err)
	}
	entries = []any{map[string]any{"agent": agentPayload("found", "/w"), "project": map[string]any{}}}
	if id, err := (Paseo{}).FindLeadAgent(testContext(t), "host", "session-9"); err != nil || id != "found" {
		t.Fatalf("one: %q %v", id, err)
	}
	if filter := decode(t, s.Requests("fetch_agents_request")[0])["filter"].(map[string]any); filter["labels"].(map[string]any)["agency-lead"] != "session-9" {
		t.Fatalf("label filter: %v", filter)
	}
	entries = append(entries, entries[0])
	if _, err := (Paseo{}).FindHandoffAgent(testContext(t), "host", "h"); err == nil || !strings.Contains(err.Error(), "multiple") {
		t.Fatalf("duplicates: %v", err)
	}
}

func TestArchiveWorkspace(t *testing.T) {
	s := fakeDaemon(t)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("w1", "/w", "worktree"), workspacePayload("gone", "/g", "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("archive_workspace_request", func(r paseotest.Request) paseotest.Response {
		var errText any
		if r.Field("workspaceId") == "gone" {
			errText = "Workspace not found: gone"
		}
		return paseotest.Response{Type: "archive_workspace_response", Payload: map[string]any{"workspaceId": r.Field("workspaceId"), "archivedAt": nil, "error": errText}}
	})
	for id, want := range map[string]string{"": "not_linked", "w1": "archived", "missing": "not_active", "gone": "not_active"} {
		if got, _, err := (Paseo{}).ArchiveWorkspace(testContext(t), "host", id); err != nil || got != want {
			t.Fatalf("%q: %s %v, want %s", id, got, err, want)
		}
	}
	if _, _, err := (Paseo{}).ArchiveWorkspace(testContext(t), "other-host", "w1"); err == nil {
		t.Fatal("archived a workspace on another host")
	}
}

func TestArchiveWorkspaceReportsKeptDirectory(t *testing.T) {
	s := fakeDaemon(t)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("w1", "/w", "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("archive_workspace_request", func(r paseotest.Request) paseotest.Response {
		if r.Field("force") != nil {
			t.Errorf("archive sent force: %v", r.Field("force"))
		}
		return paseotest.Response{Type: "archive_workspace_response", Payload: map[string]any{"workspaceId": "w1", "archivedAt": nil, "error": nil, "directoryLeftBehind": map[string]any{"path": "/w", "reason": "uncommitted_changes"}}}
	})
	status, kept, err := (Paseo{}).ArchiveWorkspace(testContext(t), "host", "w1")
	if err != nil || status != "archived" || kept == nil || kept.Path != "/w" || kept.Reason != "uncommitted_changes" {
		t.Fatalf("%s %+v %v", status, kept, err)
	}
}

func TestRunChecksInWorkspaceTerminals(t *testing.T) {
	s := fakeDaemon(t)
	dir := t.TempDir()
	terminals := &agenttest.Terminals{Dir: dir}
	terminals.Install(s)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("ws", dir, "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("agent", dir), "error": nil}))
	checks := []workflow.Check{
		{Name: "build", Kind: "command", Command: &workflow.Command{Run: "printf 'built %s' ok", Timeout: "10s"}},
		{Name: "test", Kind: "command", Command: &workflow.Command{Run: "echo failing; exit 3", Timeout: "10s"}},
		{Name: "never", Kind: "command", Command: &workflow.Command{Run: "true", Timeout: "10s"}},
	}
	start := time.Now()
	root, results, err := (Paseo{}).RunChecks(testContext(t), "host", "ws", "agent", checks)
	if err == nil || !strings.Contains(err.Error(), `check "test" failed`) {
		t.Fatalf("run: %v", err)
	}
	if root != dir || len(results) != 2 || results[0].Status != "passed" || results[0].Stdout != "built ok" || results[1].Status != "failed" || *results[1].ExitCode != 3 || strings.TrimSpace(results[1].Stdout) != "failing" {
		t.Fatalf("results: %s %+v", root, results)
	}
	if results[0].Directory != filepath.Join(dir, "") {
		t.Fatalf("directory: %s", results[0].Directory)
	}
	// A quick command is seen within moments, not on a one-second poll.
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("two quick checks took %s", elapsed)
	}
	if terminals.Created != 2 || len(terminals.Killed) != 2 {
		t.Fatalf("terminals: created %d, killed %v", terminals.Created, terminals.Killed)
	}
	if create := decode(t, s.Requests("create_terminal_request")[0]); create["cwd"] != dir || create["workspaceId"] != "ws" || create["name"] != "agency-check" {
		t.Fatalf("create_terminal_request: %v", create)
	}
	// The saved agent must still own the workspace.
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("agent", "/elsewhere"), "error": nil}))
	if _, _, err := (Paseo{}).RunChecks(testContext(t), "host", "ws", "agent", checks[:1]); err == nil || !strings.Contains(err.Error(), "no longer matches") {
		t.Fatalf("moved agent: %v", err)
	}
}

func TestRunChecksTimesOut(t *testing.T) {
	s := fakeDaemon(t)
	dir := t.TempDir()
	(&agenttest.Terminals{Dir: dir}).Install(s)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("ws", dir, "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("agent", dir), "error": nil}))
	_, results, err := (Paseo{}).RunChecks(testContext(t), "host", "ws", "agent", []workflow.Check{{Name: "slow", Kind: "command", Command: &workflow.Command{Run: "sleep 5", Timeout: "1s"}}})
	if err == nil || len(results) != 1 || results[0].Status != "timed_out" {
		t.Fatalf("timeout: %+v %v", results, err)
	}
}

// Each check runs up to its own timeout: the per-operation Paseo budget does
// not bound the whole run.
func TestRunChecksOutlastTheOperationBudget(t *testing.T) {
	s := fakeDaemon(t)
	dir := t.TempDir()
	(&agenttest.Terminals{Dir: dir}).Install(s)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("ws", dir, "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("agent", dir), "error": nil}))
	defer func(previous time.Duration) { paseoTimeout = previous }(paseoTimeout)
	paseoTimeout = 500 * time.Millisecond
	checks := []workflow.Check{
		{Name: "first", Kind: "command", Command: &workflow.Command{Run: "sleep 0.4", Timeout: "5s"}},
		{Name: "second", Kind: "command", Command: &workflow.Command{Run: "sleep 0.4", Timeout: "5s"}},
		{Name: "long", Kind: "command", Command: &workflow.Command{Run: "sleep 0.8", Timeout: "5s"}},
	}
	_, results, err := (Paseo{}).RunChecks(testContext(t), "host", "ws", "agent", checks)
	if err != nil || len(results) != 3 {
		t.Fatalf("run: %v %+v", err, results)
	}
	for _, r := range results {
		if r.Status != "passed" {
			t.Fatalf("results: %+v", results)
		}
	}
}

// A check stopped by its caller's deadline did not exceed its own timeout.
func TestRunChecksDistinguishesCallerDeadlineFromCheckTimeout(t *testing.T) {
	s := fakeDaemon(t)
	dir := t.TempDir()
	(&agenttest.Terminals{Dir: dir}).Install(s)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("ws", dir, "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("agent", dir), "error": nil}))
	ctx, cancel := context.WithTimeout(testContext(t), time.Second)
	defer cancel()
	_, results, err := (Paseo{}).RunChecks(ctx, "host", "ws", "agent", []workflow.Check{{Name: "slow", Kind: "command", Command: &workflow.Command{Run: "sleep 5", Timeout: "30m"}}})
	if err == nil || len(results) != 1 || results[0].Status != "canceled" || strings.Contains(results[0].Error, "30m") {
		t.Fatalf("caller deadline: %+v %v", results, err)
	}
}

// A check fails with an error at the end of its output, so the recorded output
// keeps its end, whether the output is longer than Agency's 32 KiB limit or longer
// than the terminal's scrollback, and says when anything was dropped.
func TestRunChecksKeepTheEndOfLongOutput(t *testing.T) {
	s := fakeDaemon(t)
	dir := t.TempDir()
	(&agenttest.Terminals{Dir: dir}).Install(s)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("ws", dir, "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("agent", dir), "error": nil}))
	for _, tc := range []struct {
		name      string
		lines     int
		truncated bool
	}{
		{"short", 100, false},
		// About 44 KB in 9000 lines: the terminal keeps it all.
		{"longer than 32 KiB", 9000, true},
		// The start of the output, with Agency's begin marker, leaves the scrollback.
		{"longer than the scrollback", 20000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := fmt.Sprintf("seq 1 %d; echo REAL-ERROR >&2; exit 1", tc.lines)
			_, results, err := (Paseo{}).RunChecks(testContext(t), "host", "ws", "agent", []workflow.Check{{Name: "long", Kind: "command", Command: &workflow.Command{Run: run, Timeout: "10s"}}})
			if err == nil || len(results) != 1 {
				t.Fatalf("run: %v %+v", err, results)
			}
			r := results[0]
			if r.Status != "failed" || r.StdoutTruncated != tc.truncated {
				t.Fatalf("status %s, truncated %t", r.Status, r.StdoutTruncated)
			}
			kept := keptEnd(t, r.Stdout, seqThen(tc.lines, "REAL-ERROR"))
			if !tc.truncated && kept != seqThen(tc.lines, "REAL-ERROR") {
				t.Fatalf("short output changed: %q", kept)
			}
		})
	}
}

// A check stopped before it finishes keeps the end of what it printed, so a
// hung or slow check shows how far it got.
func TestRunChecksKeepTheOutputOfStoppedChecks(t *testing.T) {
	s := fakeDaemon(t)
	dir := t.TempDir()
	(&agenttest.Terminals{Dir: dir}).Install(s)
	s.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{"entries": []any{workspacePayload("ws", dir, "worktree")}, "pageInfo": map[string]any{"hasMore": false}}))
	s.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{"agent": agentPayload("agent", dir), "error": nil}))
	const run = "seq 1 9000; echo STUCK >&2; sleep 30"
	for _, tc := range []struct{ status, timeout string }{
		{"timed_out", "1s"},
		// The caller's deadline stops the check first.
		{"canceled", "30m"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(testContext(t), time.Second)
			defer cancel()
			if tc.status == "timed_out" {
				ctx = testContext(t)
			}
			_, results, err := (Paseo{}).RunChecks(ctx, "host", "ws", "agent", []workflow.Check{{Name: "stuck", Kind: "command", Command: &workflow.Command{Run: run, Timeout: tc.timeout}}})
			if err == nil || len(results) != 1 || results[0].Status != tc.status {
				t.Fatalf("run: %v %+v", err, results)
			}
			if !results[0].StdoutTruncated {
				t.Fatal("dropped output is not marked truncated")
			}
			keptEnd(t, results[0].Stdout, seqThen(9000, "STUCK"))
		})
	}
}

// seqThen is the output of seq 1 n followed by a last line.
func seqThen(n int, last string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%d\n", i)
	}
	return b.String() + last
}

// keptEnd checks that recorded output is within the 32 KiB limit and is the
// end of full, starting at a line: no terminal input, no other text. It
// returns the output without trailing newlines.
func keptEnd(t *testing.T, recorded, full string) string {
	t.Helper()
	kept := strings.TrimRight(recorded, "\n")
	if len(recorded) > 32<<10 {
		t.Fatalf("%d bytes recorded", len(recorded))
	}
	if !strings.HasSuffix(full, kept) || kept == "" {
		t.Fatalf("output is not the end of the check's output: %d bytes ending %q", len(kept), kept[max(0, len(kept)-40):])
	}
	if head := full[:len(full)-len(kept)]; head != "" && !strings.HasSuffix(head, "\n") {
		t.Fatalf("output starts within a line: %q", kept[:min(len(kept), 20)])
	}
	return kept
}
