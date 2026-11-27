package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/auth"
	"agency/internal/cli"
	"agency/internal/github"
	"agency/internal/server"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

type prHost struct {
	found []github.Found
	obs   *github.Observation
}

func (h *prHost) FindPullRequests(context.Context, github.Repo, string) ([]github.Found, error) {
	return h.found, nil
}
func (h *prHost) Observe(_ context.Context, refs []github.Ref) []github.Result {
	out := make([]github.Result, len(refs))
	for i := range refs {
		copied := *h.obs
		out[i].Observation = &copied
	}
	return out
}

type prGit struct{ snap agentruntime.GitSnapshot }

func (g *prGit) Snapshot(_ context.Context, _ tickets.Agent, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	s := g.snap
	s.AncestorOf = map[string]bool{}
	for _, c := range req.Ancestors {
		s.AncestorOf[c] = true
	}
	return s, nil
}

func TestPullRequestCommandsEndToEnd(t *testing.T) {
	ctx := context.Background()
	key := []byte("test-signing-key-for-pull-request-32-bytes")
	t.Setenv("AGENCY_SIGNING_KEY", string(key))
	t.Setenv("PASEO_AGENT_ID", "")
	data, err := os.ReadFile("../../examples/agency-workflow-pull-request.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Without verification on the first stage, so that the agent can enter the PR stage.
	w := config.Spec.Workflows["feature"]
	w.Stages[0].Verification = workflow.Verification{}
	config.Spec.Workflows["feature"] = w
	config = config.Normalized()
	store, err := tickets.Open(filepath.Join(t.TempDir(), "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	const head = "1111111111111111111111111111111111111111"
	git := &prGit{agentruntime.GitSnapshot{Clean: true, Head: head, Branch: "agency/example-project-1-abc"}}
	obs := &github.Observation{Number: 12, URL: "https://github.com/example/project/pull/12", State: "OPEN", Author: "bot", HeadBranch: "agency/example-project-1-abc", HeadOID: head, BaseBranch: "main",
		Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", ChecksHead: head, Checks: []github.Check{{Name: "unit", Status: "completed", Conclusion: "success"}}}
	host := &prHost{found: []github.Found{{Number: 12, URL: obs.URL, State: "OPEN", Author: "bot", HeadBranch: obs.HeadBranch, HeadOID: head, BaseBranch: "main"}}, obs: obs}
	store.UseGitInspector(git)
	store.UsePullRequestHost(host)
	if _, err := store.Apply(ctx, config); err != nil {
		t.Fatal(err)
	}
	ticket, err := store.Create(ctx, tickets.CreateInput{Title: "Babysit", Project: config.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.BeginDispatchWithBase(ctx, ticket.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDispatch(ctx, ticket.ID, d.ID, "launching", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(ctx, ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session", AuthSessionID: "developer-binding", DispatchID: d.ID}); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"implement", "pull-request"} {
		if _, err := store.TransitionAs(ctx, ticket.ID, stage, "developer-session"); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(server.NewAuthenticated(store, "", key, nil))
	t.Cleanup(srv.Close)
	t.Setenv("AGENCY_SERVER", srv.URL)
	tokens := map[string]string{}
	tokens["developer"], _ = tickets.AgentToken(config.Metadata.Project, ticket.ID, "developer", "developer-binding")
	tokens["admin"], _ = auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("admin", "ops"), Role: "admin", Scope: auth.FullAdminScopes, IssuedAt: 1, ExpiresAt: 1 << 40, ID: "t"})
	as := func(who string, args ...string) (string, error) {
		t.Helper()
		t.Setenv("AGENCY_TOKEN", tokens[who])
		var out bytes.Buffer
		err := cli.Run(ctx, args, &out, io.Discard)
		return out.String(), err
	}

	// The agent starts the watch.
	prompt, err := as("developer", "ticket", "show", "1")
	if err != nil || !strings.Contains(prompt, "gh pr create --base main") {
		t.Fatalf("show: %s %v", prompt, err)
	}
	out, err := as("developer", "ticket", "transition", "1")
	if err == nil || !strings.Contains(out, "waiting for the pull request") || !strings.Contains(out, "next_action: yield") || !strings.Contains(out, "PR #12") {
		t.Fatalf("transition: %s %v", out, err)
	}
	out, err = as("developer", "ticket", "transition", "1", "-o", "json")
	var failure struct {
		NextAction   string                     `json:"next_action"`
		Verification tickets.VerificationResult `json:"verification"`
	}
	if err == nil || json.Unmarshal([]byte(out), &failure) != nil || failure.NextAction != "yield" || failure.Verification.Status != "waiting_for_pull_request" {
		t.Fatalf("transition json: %s %v", out, err)
	}
	out, err = as("developer", "ticket", "show", "1")
	if err != nil || !strings.Contains(out, "## Pull request") || !strings.Contains(out, "PR #12") || !strings.Contains(out, "\nnext_action: yield\n") || !strings.Contains(out, "No round is open") {
		t.Fatalf("show while waiting: %s %v", out, err)
	}
	if out, err = as("developer", "ticket", "pr", "escalate", "1", "-m", "too early"); err == nil || !strings.Contains(err.Error(), "no round is open") {
		t.Fatalf("escalate without a round: %s %v", out, err)
	}

	// A reviewer comments; Agency opens a round.
	obs.Threads = []github.Thread{{ID: "TH1", Path: "a.go", Line: 3, Comments: []github.ThreadComment{{ID: "c1", DatabaseID: 5, Author: "alice", AuthorType: "User", Body: "Rename this", URL: "https://github.com/example/project/pull/12#discussion_r5", CreatedAt: time.Now().Add(-time.Hour)}}}}
	if err := store.PollPullRequests(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.DeliverHandoffs(ctx, "http://agency", reviewRuntime{}); err != nil {
		t.Fatal(err)
	}
	out, err = as("developer", "ticket", "show", "1")
	if err != nil || !strings.Contains(out, "round 1 of 20") || !strings.Contains(out, "T1 [thread] **open**") || !strings.Contains(out, "agency ticket pr escalate 1") || strings.Contains(out, "\nnext_action: yield\n") {
		t.Fatalf("show during the round: %s %v", out, err)
	}
	out, err = as("developer", "ticket", "show", "1", "-o", "json")
	var shown tickets.Ticket
	if err != nil || json.Unmarshal([]byte(out), &shown) != nil || shown.PullRequest == nil || !shown.PullRequest.RoundOpen || len(shown.PullRequest.Items) != 1 {
		t.Fatalf("show json: %s %v", out, err)
	}

	// Escalation: agent only. Resume: admin only.
	if out, err = as("admin", "ticket", "pr", "escalate", "1", "-m", "x"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("admins cannot escalate: %s %v", out, err)
	}
	if out, err = as("developer", "ticket", "pr", "escalate", "1"); err == nil {
		t.Fatal("a message is required")
	}
	out, err = as("developer", "ticket", "pr", "escalate", "1", "-m", "CI is broken on main", "-o", "json")
	var escalated struct {
		Status     string `json:"status"`
		NextAction string `json:"next_action"`
		Escalation string `json:"escalation"`
	}
	if err != nil || json.Unmarshal([]byte(out), &escalated) != nil || escalated.Status != "escalated" || escalated.NextAction != "yield" || !strings.Contains(escalated.Escalation, "CI is broken on main") {
		t.Fatalf("escalate: %s %v", out, err)
	}
	if out, err = as("developer", "ticket", "pr", "resume", "1"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("agents cannot resume: %s %v", out, err)
	}
	out, err = as("admin", "ticket", "pr", "resume", "1", "--rounds", "2", "-m", "main is fixed")
	if err != nil || !strings.Contains(out, "watching") || !strings.Contains(out, "round 1 of 22") {
		t.Fatalf("resume: %s %v", out, err)
	}
	out, err = as("admin", "ticket", "show", "1")
	if err != nil || !strings.Contains(out, "## Pull request") {
		t.Fatalf("admin show: %s %v", out, err)
	}

	// An admin cannot move the ticket on while the PR is open.
	if out, err = as("admin", "ticket", "transition", "1"); err == nil || !strings.Contains(err.Error(), "Merge or close it on GitHub first") {
		t.Fatalf("move on: %s %v", out, err)
	}

	// The merge moves the ticket.
	obs.State, obs.Merged, obs.MergedBy = "MERGED", true, "alice"
	if err := store.PollPullRequests(ctx); err != nil {
		t.Fatal(err)
	}
	out, err = as("admin", "ticket", "show", "1")
	if err != nil || !strings.Contains(out, "Current stage: done") || !strings.Contains(out, "Merged as") && !strings.Contains(out, "merged") {
		t.Fatalf("after the merge: %s %v", out, err)
	}
	if out, err = as("developer", "ticket", "pr", "resume", "1"); err == nil {
		t.Fatalf("a merged PR has no active watch: %s", out)
	}
}

func TestPullRequestHelpDocumentsTheCommands(t *testing.T) {
	var out bytes.Buffer
	if err := cli.Run(context.Background(), []string{"--help"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ticket pr escalate", "ticket pr resume", "AGENCY_SERVER_GITHUB_TOKEN", "AGENCY_SERVER_GITHUB_POLL_INTERVAL"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("usage lacks %q", want)
		}
	}
}
