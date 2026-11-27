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

	"agency/internal/agentruntime"
	"agency/internal/auth"
	"agency/internal/cli"
	"agency/internal/server"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

type reviewGit struct{ snap agentruntime.GitSnapshot }

func (g *reviewGit) Snapshot(_ context.Context, _ tickets.Agent, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	return g.snap, nil
}

type reviewRuntime struct{}

func (reviewRuntime) Find(context.Context, tickets.HandoffJob) (string, error) { return "", nil }
func (reviewRuntime) Create(_ context.Context, j tickets.HandoffJob) (string, error) {
	return j.ToAgent + "-session", nil
}
func (reviewRuntime) Send(context.Context, tickets.HandoffJob, tickets.Agent, string) error {
	return nil
}

const reviewHead1, reviewHead2, reviewBase = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222", "0000000000000000000000000000000000000000"

type reviewCLI struct {
	t       *testing.T
	store   *tickets.Store
	git     *reviewGit
	server  string
	key     []byte
	id      string
	tokens  map[string]string
	project string
}

func newReviewCLI(t *testing.T) *reviewCLI {
	t.Helper()
	ctx := context.Background()
	key := []byte("test-signing-key-for-review-tests-32-bytes")
	t.Setenv("AGENCY_SIGNING_KEY", string(key))
	t.Setenv("PASEO_AGENT_ID", "")
	data, err := os.ReadFile("../../examples/agency-workflow-review.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	store, err := tickets.Open(filepath.Join(t.TempDir(), "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	git := &reviewGit{agentruntime.GitSnapshot{Clean: true, Head: reviewHead1, MergeBase: reviewBase, Ancestor: true}}
	store.UseGitInspector(git)
	if _, err := store.Apply(ctx, config); err != nil {
		t.Fatal(err)
	}
	ticket, err := store.Create(ctx, tickets.CreateInput{Title: "Reviewed", Project: config.Metadata.Project, Workflow: "feature"})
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
	if _, err := store.TransitionAs(ctx, ticket.ID, "design", "developer-session"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.NewAuthenticated(store, "", key, nil))
	t.Cleanup(srv.Close)
	r := &reviewCLI{t: t, store: store, git: git, server: srv.URL, key: key, id: "1", tokens: map[string]string{}}
	r.tokens["developer"], _ = tickets.AgentToken(config.Metadata.Project, ticket.ID, "developer", "developer-binding")
	r.tokens["admin"], _ = auth.Sign(key, auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("admin", "ops"), Role: "admin", Scope: auth.FullAdminScopes, IssuedAt: 1, ExpiresAt: 1 << 40, ID: "t"})
	t.Setenv("AGENCY_SERVER", srv.URL)
	r.project = config.Metadata.Project
	return r
}

func (r *reviewCLI) as(who string, args ...string) (string, error) {
	r.t.Helper()
	r.t.Setenv("AGENCY_TOKEN", r.tokens[who])
	var out bytes.Buffer
	err := cli.Run(context.Background(), args, &out, io.Discard)
	return out.String(), err
}

func (r *reviewCLI) deliver() {
	r.t.Helper()
	if err := r.store.DeliverHandoffs(context.Background(), "http://agency", reviewRuntime{}); err != nil {
		r.t.Fatal(err)
	}
	if ticket, err := r.store.Get(context.Background(), 1); err == nil && ticket.Agent.Name == "design-reviewer" && r.tokens["reviewer"] == "" {
		r.tokens["reviewer"], _ = tickets.AgentToken(r.project, 1, "design-reviewer", ticket.Handoff.ID)
	}
}

func TestReviewCommandsEndToEnd(t *testing.T) {
	r := newReviewCLI(t)
	out, err := r.as("developer", "ticket", "transition", r.id)
	if err == nil || !strings.Contains(out, "waiting for review") || !strings.Contains(out, "next_action: yield") {
		t.Fatalf("transition: %s %v", out, err)
	}
	r.deliver()
	// The reviewer sees the exact range and its instructions.
	out, err = r.as("reviewer", "ticket", "show", r.id)
	if err != nil || !strings.Contains(out, "git diff "+reviewBase+".."+reviewHead1) || !strings.Contains(out, "You are the reviewer") || strings.Contains(out, "agency ticket transition") {
		t.Fatalf("reviewer show: %s %v", out, err)
	}
	out, err = r.as("reviewer", "ticket", "review", "show", r.id)
	if err != nil || !strings.Contains(out, "round 1 of 3") || !strings.Contains(out, "git diff "+reviewBase+".."+reviewHead1) {
		t.Fatalf("review show: %s %v", out, err)
	}
	out, err = r.as("reviewer", "ticket", "review", "finding", "add", r.id, "--severity", "blocking", "--file", "design.md", "--line", "7", "--title", "Missing error model", "-m", "Describe failures.", "-o", "json")
	var added []tickets.Finding
	if err != nil || json.Unmarshal([]byte(out), &added) != nil || len(added) != 1 || added[0].Number != 1 || added[0].Status != "pending" {
		t.Fatalf("add: %s %v", out, err)
	}
	bulk := filepath.Join(t.TempDir(), "findings.yaml")
	if err := os.WriteFile(bulk, []byte("findings:\n  - severity: suggestion\n    title: Add a diagram\n    body: |\n      A sequence diagram helps.\n  - severity: blocking\n    file: design.md\n    line: 12\n    title: No rollback plan\n    body: How do we undo it?\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err = r.as("reviewer", "ticket", "review", "finding", "add", r.id, "-f", bulk); err != nil || !strings.Contains(out, "F3") {
		t.Fatalf("bulk add: %s %v", out, err)
	}
	if out, err = r.as("reviewer", "ticket", "review", "finding", "edit", r.id, "F2", "--severity", "blocking", "--title", "Add a sequence diagram"); err != nil || !strings.Contains(out, "[blocking]") {
		t.Fatalf("edit: %s %v", out, err)
	}
	if _, err = r.as("reviewer", "ticket", "review", "finding", "delete", r.id, "F2"); err != nil {
		t.Fatal(err)
	}
	// The stage agent and the admin cannot raise findings.
	for _, who := range []string{"developer", "admin"} {
		if out, err = r.as(who, "ticket", "review", "finding", "add", r.id, "--severity", "blocking", "--title", "x", "-m", "y"); err == nil || !strings.Contains(err.Error(), "403") {
			t.Fatalf("%s must not add findings: %s %v", who, out, err)
		}
	}
	out, err = r.as("reviewer", "ticket", "review", "submit", r.id, "-m", "Two blockers", "-o", "json")
	var submitted struct {
		Status     string `json:"status"`
		NextAction string `json:"next_action"`
	}
	if err != nil || json.Unmarshal([]byte(out), &submitted) != nil || submitted.Status != "changes_requested" || submitted.NextAction != "yield" {
		t.Fatalf("submit: %s %v", out, err)
	}
	r.deliver()
	if out, err = r.as("developer", "ticket", "review", "reply", r.id, "F1", "--fixed", "-m", "added section"); err != nil || !strings.Contains(out, "fixed") {
		t.Fatalf("reply fixed: %s %v", out, err)
	}
	if out, err = r.as("developer", "ticket", "review", "reply", r.id, "F3", "--dispute", "-m", "rollback is a revert"); err != nil {
		t.Fatalf("reply dispute: %s %v", out, err)
	}
	if _, err = r.as("developer", "ticket", "review", "reply", r.id, "F3", "--resolve"); err == nil {
		t.Fatal("stage agent resolved a finding")
	}
	r.git.snap.Head, r.git.snap.ChangedFiles = reviewHead2, []string{"design.md"}
	if out, err = r.as("developer", "ticket", "transition", r.id); err == nil || !strings.Contains(out, "round 2 of 3") {
		t.Fatalf("round 2: %s %v", out, err)
	}
	r.deliver()
	if out, err = r.as("reviewer", "ticket", "review", "show", r.id, "-o", "json"); err != nil || !strings.Contains(out, reviewHead1+".."+reviewHead2) {
		t.Fatalf("round 2 range: %s %v", out, err)
	}
	if _, err = r.as("reviewer", "ticket", "review", "reply", r.id, "F1", "--resolve"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.as("reviewer", "ticket", "review", "reply", r.id, "F3", "--reopen"); err == nil {
		t.Fatal("reopen needs a message")
	}
	if _, err = r.as("reviewer", "ticket", "review", "reply", r.id, "F3", "--reopen", "-m", "a revert needs a plan"); err != nil {
		t.Fatal(err)
	}
	r.git.snap.Head = reviewHead2
	if out, err = r.as("reviewer", "ticket", "review", "submit", r.id); err != nil || !strings.Contains(out, "changes_requested") || !strings.Contains(out, "next_action: yield") {
		t.Fatalf("submit 2: %s %v", out, err)
	}
	r.deliver()
	// Round 2 of 3 still has room; dispute again and run out of rounds.
	if _, err = r.as("developer", "ticket", "review", "reply", r.id, "F3", "--dispute", "-m", "still a revert"); err != nil {
		t.Fatal(err)
	}
	r.git.snap.ChangedFiles = nil
	_, _ = r.as("developer", "ticket", "transition", r.id) // hands the work to the reviewer
	r.deliver()
	if _, err = r.as("reviewer", "ticket", "review", "reply", r.id, "F3", "--reopen", "-m", "no"); err != nil {
		t.Fatal(err)
	}
	if out, err = r.as("reviewer", "ticket", "review", "submit", r.id); err != nil || !strings.Contains(out, "escalated") {
		t.Fatalf("escalate: %s %v", out, err)
	}
	if _, err = r.as("developer", "ticket", "review", "decide", r.id, "F3", "--dismiss"); err == nil {
		t.Fatal("only admins decide")
	}
	if out, err = r.as("admin", "ticket", "review", "decide", r.id, "--all", "--dismiss", "-m", "A revert is fine"); err != nil || !strings.Contains(out, "approved") {
		t.Fatalf("decide: %s %v", out, err)
	}
	if out, err = r.as("admin", "ticket", "show", r.id); err != nil || !strings.Contains(out, "approved") {
		t.Fatalf("show: %s %v", out, err)
	}
}

func TestReviewHelpDocumentsEveryCommand(t *testing.T) {
	var out bytes.Buffer
	if err := cli.Run(context.Background(), []string{"--help"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ticket review show", "ticket review reply", "ticket review submit", "ticket review decide", "ticket review finding add", "ticket review finding edit", "ticket review finding delete"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("usage lacks %q", want)
		}
	}
}
