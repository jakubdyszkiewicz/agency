package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

type fakeGit struct {
	snap agentruntime.GitSnapshot
	err  error
	// base is the Base of the last request.
	base string
}

func (g *fakeGit) Snapshot(_ context.Context, _ tickets.Agent, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	g.base = req.Base
	s := g.snap
	if req.Base == "" {
		s.MergeBase = ""
	}
	return s, g.err
}

const (
	baseCommit = "b000000000000000000000000000000000000000"
	head1      = "a111111111111111111111111111111111111111"
	head2      = "a222222222222222222222222222222222222222"
	head3      = "a333333333333333333333333333333333333333"
)

var (
	stageAgent = tickets.ReviewActor{Subject: "project/p/ticket/1/agent/developer", Agent: "developer"}
	reviewer   = tickets.ReviewActor{Subject: "project/p/ticket/1/agent/reviewer", Agent: "reviewer"}
	admin      = tickets.ReviewActor{Subject: "admin/ops", Admin: true}
)

type reviewFixture struct {
	t      *testing.T
	ctx    context.Context
	store  *tickets.Store
	git    *fakeGit
	rt     *handoffRuntime
	ticket tickets.Ticket
	config workflow.Config
	path   string
}

func newReviewFixture(t *testing.T, maxRounds int, gate bool) *reviewFixture {
	t.Helper()
	return newReviewFixtureSetup(t, maxRounds, gate, nil)
}

// newReviewFixtureSetup is newReviewFixture with a hook that configures the
// store before the ticket is created, for example to set a trace recorder.
func newReviewFixtureSetup(t *testing.T, maxRounds int, gate bool, setup func(*tickets.Store)) *reviewFixture {
	t.Helper()
	ctx := context.Background()
	c := definition(t)
	c.Spec.Agents = append(c.Spec.Agents, workflow.AgentDefinition{Name: "reviewer", Provider: workflow.Provider{Kind: "codex", Codex: &workflow.ProviderSettings{}}, Prompt: "You review work."})
	w := c.Spec.Workflows["feature"]
	w.Stages[0].Verification = workflow.Verification{Execution: "worker-workspace", Review: &workflow.Review{MaxRounds: maxRounds, Reviewers: []workflow.Reviewer{{Name: "design-review", Agent: "reviewer", Prompt: "Check the design is testable."}}}}
	if gate {
		w.Stages[0].Verification.Gates = []workflow.Gate{{Name: "human"}}
	}
	c.Spec.Workflows["feature"] = w
	c = c.Normalized()
	path := filepath.Join(t.TempDir(), "review.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	g := &fakeGit{snap: agentruntime.GitSnapshot{Clean: true, Head: head1, MergeBase: baseCommit, Ancestor: true}}
	s.UseGitInspector(g)
	if setup != nil {
		setup(s)
	}
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Reviewed", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	s.OpenTicketTrace(ctx, ticket.ID, time.Now())
	d, err := s.BeginDispatchWithBase(ctx, ticket.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDispatch(ctx, ticket.ID, d.ID, "launching", ""); err != nil {
		t.Fatal(err)
	}
	ticket, err = s.Claim(ctx, ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session", AuthSessionID: "developer-binding", DispatchID: d.ID})
	if err != nil {
		t.Fatal(err)
	}
	if ticket, err = s.TransitionAs(ctx, ticket.ID, "design", "developer-session"); err != nil {
		t.Fatal(err)
	}
	return &reviewFixture{t: t, ctx: ctx, store: s, git: g, rt: &handoffRuntime{}, ticket: ticket, config: c, path: path}
}

// request is the stage agent asking to leave the stage.
func (f *reviewFixture) request(head string) (tickets.VerificationResult, error) {
	f.t.Helper()
	f.git.snap.Head = head
	_, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	var failure *tickets.VerificationFailure
	if errors.As(err, &failure) {
		return failure.Result, err
	}
	return tickets.VerificationResult{}, err
}

func (f *reviewFixture) deliver() {
	f.t.Helper()
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", f.rt); err != nil {
		f.t.Fatal(err)
	}
}

func (f *reviewFixture) review() tickets.Review {
	f.t.Helper()
	all, err := f.store.Reviews(f.ctx, f.ticket.ID)
	if err != nil || len(all) == 0 {
		f.t.Fatalf("reviews: %v %v", all, err)
	}
	return all[len(all)-1]
}

func (f *reviewFixture) open(head string) tickets.Review {
	f.t.Helper()
	result, err := f.request(head)
	if err == nil || result.Status != "waiting_for_review" || result.Review == nil {
		f.t.Fatalf("expected waiting_for_review: %+v %v", result, err)
	}
	f.deliver()
	return f.review()
}

func (f *reviewFixture) add(r tickets.Review, severity, file, title string) tickets.Finding {
	f.t.Helper()
	line := 0
	if file != "" {
		line = 3
	}
	finding, err := f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, reviewer, tickets.FindingInput{Severity: severity, File: file, Line: line, Title: title, Body: "Details of " + title})
	if err != nil {
		f.t.Fatal(err)
	}
	return finding
}

func (f *reviewFixture) submit(r tickets.Review) tickets.Review {
	f.t.Helper()
	got, err := f.store.SubmitReview(f.ctx, f.ticket.ID, r.ID, reviewer, "summary")
	if err != nil {
		f.t.Fatal(err)
	}
	f.deliver()
	return got
}

func wantErr(t *testing.T, err, target error, contains string) {
	t.Helper()
	if !errors.Is(err, target) || !strings.Contains(err.Error(), contains) {
		t.Fatalf("expected %v containing %q, got %v", target, contains, err)
	}
}

func TestReviewLoopToApprovalThenAdvance(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	if r.Status != "reviewing" || r.Round != 1 || r.MaxRounds != 3 || r.BaseCommit != baseCommit || r.HeadCommit != head1 || r.Turn != "reviewer" || r.ReviewerAgent != "reviewer" || r.DiffRange != baseCommit+".."+head1 {
		t.Fatalf("round 1: %+v", r.ReviewSummary)
	}
	if len(f.rt.messages) != 1 || !strings.Contains(f.rt.messages[0], "git diff "+baseCommit+".."+head1) || !strings.Contains(f.rt.messages[0], "Check the design is testable.") || !strings.Contains(f.rt.messages[0], "REVIEWER") {
		t.Fatalf("review request: %q", f.rt.messages)
	}
	current, err := f.store.Get(f.ctx, f.ticket.ID)
	if err != nil || current.Agent.Name != "reviewer" || current.NextAction != "" || current.Review == nil || !strings.Contains(current.Prompt, "Check the design is testable.") {
		t.Fatalf("reviewer guidance: %+v %v", current, err)
	}
	// The reviewer cannot move the ticket.
	if _, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "tester-session"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("reviewer transitioned: %v", err)
	}
	blocking := f.add(r, "blocking", "design.md", "Missing error model")
	f.add(r, "suggestion", "", "Add a diagram")
	if blocking.Number != 1 || blocking.Status != "pending" {
		t.Fatalf("finding: %+v", blocking)
	}
	if _, err := f.store.UpdateFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, tickets.FindingPatch{Title: ptr("Error model is missing")}); err != nil {
		t.Fatal(err)
	}
	r = f.submit(r)
	if r.Status != "changes_requested" || r.OpenBlockingFindings != 1 || r.Turn != "stage_agent" || r.Findings[0].Status != "open" || r.Findings[0].Title != "Error model is missing" {
		t.Fatalf("after round 1: %+v", r)
	}
	if got := f.rt.messages[len(f.rt.messages)-1]; !strings.Contains(got, "F1 [blocking] Error model is missing") || !strings.Contains(got, "--fixed") {
		t.Fatalf("response message: %q", got)
	}
	// The stage agent has to answer F1 before resubmitting.
	_, err = f.request(head2)
	if err == nil || !strings.Contains(err.Error(), "F1 still need a reply") {
		t.Fatalf("unanswered finding: %v", err)
	}
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "fixed", Message: "added section 4"}); err != nil {
		t.Fatal(err)
	}
	// So does the suggestion, which never blocks approval but needs a decision.
	if _, err = f.request(head2); err == nil || !strings.Contains(err.Error(), "Suggestions F2 need your decision") || !strings.Contains(err.Error(), "agency ticket review reply 1 F2 --declined -m REASON") {
		t.Fatalf("undecided suggestion: %v", err)
	}
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 2, stageAgent, tickets.ReplyInput{Action: "declined", Message: "out of scope"}); err != nil {
		t.Fatal(err)
	}
	f.git.snap.ChangedFiles = []string{"design.md"}
	result, err := f.request(head2)
	if err == nil || result.Status != "waiting_for_review" || result.Review.Round != 2 {
		t.Fatalf("round 2: %+v %v", result, err)
	}
	f.deliver()
	r = f.review()
	if r.Round != 2 || r.Status != "reviewing" || r.DiffRange != head1+".."+head2 || r.Rounds[1].Scope != "incremental" || r.Findings[0].Comments[len(r.Findings[0].Comments)-1].Commit != head2 {
		t.Fatalf("round 2 state: %+v", r)
	}
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, tickets.ReplyInput{Action: "resolved"}); err != nil {
		t.Fatal(err)
	}
	f.git.snap.Head = head2
	r = f.submit(r)
	if r.Status != "approved" || r.ApprovedCommit != head2 || r.OpenBlockingFindings != 0 {
		t.Fatalf("approval: %+v", r)
	}
	if got := f.rt.messages[len(f.rt.messages)-1]; !strings.Contains(got, "APPROVED") || !strings.Contains(got, "agency ticket transition") {
		t.Fatalf("result message: %q", got)
	}
	moved, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	if err != nil || moved.Stage != "implement" {
		t.Fatalf("approved head must advance: %+v %v", moved, err)
	}
	if after := f.review(); after.Status != "approved" || after.Stage != "design" {
		t.Fatalf("history: %+v", after)
	}
}

func ptr[T any](v T) *T { return &v }

func TestReviewApprovalIsBoundToHead(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	r = f.submit(r)
	if r.Status != "approved" {
		t.Fatalf("no findings approves: %+v", r)
	}
	// A commit after approval opens another round instead of advancing.
	f.git.snap.ChangedFiles = []string{"extra.md"}
	result, err := f.request(head2)
	if err == nil || result.Status != "waiting_for_review" || result.Review.Round != 2 {
		t.Fatalf("new commit: %+v %v", result, err)
	}
	if again := f.review(); again.ID != r.ID || again.Status != "reviewing" || again.ApprovedCommit != "" {
		t.Fatalf("expected same review reopened: %+v", again)
	}
}

func TestReviewRejectsUncommittedWork(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	f.git.snap.Clean, f.git.snap.Status = false, " M design.md"
	result, err := f.request(head1)
	if err == nil || result.Status != "failed" || !strings.Contains(result.Error, "uncommitted changes") {
		t.Fatalf("dirty worktree: %+v %v", result, err)
	}
	if all, _ := f.store.Reviews(f.ctx, f.ticket.ID); len(all) != 0 {
		t.Fatalf("no review may open: %+v", all)
	}
	f.git.snap.Clean, f.git.snap.Status = true, ""
	f.git.snap.Head = baseCommit
	if result, err = f.request(baseCommit); err == nil || !strings.Contains(result.Error, "nothing to review") {
		t.Fatalf("empty branch: %+v %v", result, err)
	}
}

func TestReviewSubmitChecksWorktree(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.git.snap.Clean, f.git.snap.Status = false, " M design.md"
	_, err := f.store.SubmitReview(f.ctx, f.ticket.ID, r.ID, reviewer, "")
	wantErr(t, err, tickets.ErrConflict, "uncommitted changes")
	f.git.snap.Clean, f.git.snap.Head = true, head2
	_, err = f.store.SubmitReview(f.ctx, f.ticket.ID, r.ID, reviewer, "")
	wantErr(t, err, tickets.ErrConflict, "HEAD is")
}

func TestReviewChangedFilesRule(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.add(r, "blocking", "a.md", "Needs work")
	r = f.submit(r)
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "fixed"}); err != nil {
		t.Fatal(err)
	}
	f.git.snap.ChangedFiles = []string{"a.md"}
	_, _ = f.request(head2) // waits for the review; the result is checked below
	f.deliver()
	r = f.review()
	_, err := f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, reviewer, tickets.FindingInput{Severity: "blocking", File: "untouched.md", Title: "Out of scope", Body: "x"})
	wantErr(t, err, tickets.ErrInvalid, "was not changed in round 2")
	_, err = f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, reviewer, tickets.FindingInput{Severity: "blocking", Title: "No file", Body: "x"})
	wantErr(t, err, tickets.ErrInvalid, "must name a file")
	if _, err := f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, reviewer, tickets.FindingInput{Severity: "blocking", File: "a.md", Title: "Regression", Body: "x"}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewRoleAndPhaseRules(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	in := tickets.FindingInput{Severity: "blocking", Title: "t", Body: "b"}
	_, err := f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, stageAgent, in)
	wantErr(t, err, tickets.ErrForbidden, "only the reviewer")
	_, err = f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, admin, in)
	wantErr(t, err, tickets.ErrForbidden, "only the reviewer")
	_, err = f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, tickets.ReviewActor{Agent: "someone-else"}, in)
	wantErr(t, err, tickets.ErrForbidden, "only the reviewer")
	_, err = f.store.SubmitReview(f.ctx, f.ticket.ID, r.ID, stageAgent, "")
	wantErr(t, err, tickets.ErrForbidden, "only the reviewer")
	_, err = f.store.DecideFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, "dismiss", "")
	wantErr(t, err, tickets.ErrForbidden, "only the admin")
	_, err = f.store.DecideFinding(f.ctx, f.ticket.ID, r.ID, 1, admin, "dismiss", "")
	wantErr(t, err, tickets.ErrConflict, "not escalated")
	f.add(r, "blocking", "", "Real")
	if _, err := f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, reviewer, tickets.FindingInput{Severity: "nope", Title: "t"}); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("severity: %v", err)
	}
	// The stage agent cannot reply while the reviewer works.
	_, err = f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "fixed"})
	wantErr(t, err, tickets.ErrConflict, "requested changes")
	r = f.submit(r)
	_, err = f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, reviewer, in)
	wantErr(t, err, tickets.ErrConflict, "reviewer's round")
	_, err = f.store.UpdateFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, tickets.FindingPatch{Title: ptr("x")})
	wantErr(t, err, tickets.ErrConflict, "reviewer's round")
	_, err = f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, tickets.ReplyInput{Action: "resolved"})
	wantErr(t, err, tickets.ErrConflict, "not reviewing")
	_, err = f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "disputed"})
	wantErr(t, err, tickets.ErrInvalid, "dispute needs a message")
	_, err = f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "resolved"})
	wantErr(t, err, tickets.ErrForbidden, "may reply fixed")
	// Fixed without a new commit is rejected, a dispute is not.
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "fixed"}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.request(head1); err == nil || !strings.Contains(err.Error(), "HEAD is still the reviewed commit") {
		t.Fatalf("fixed needs a commit: %v", err)
	}
}

func TestReviewDisputeWithoutNewCommitAndReopen(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.add(r, "blocking", "", "Disputable")
	r = f.submit(r)
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "disputed", Message: "the API already does this"}); err != nil {
		t.Fatal(err)
	}
	f.git.snap.ChangedFiles = nil
	if result, err := f.request(head1); err == nil || result.Status != "waiting_for_review" {
		t.Fatalf("dispute may reuse the head: %+v %v", result, err)
	}
	f.deliver()
	r = f.review()
	if _, err := f.store.SubmitReview(f.ctx, f.ticket.ID, r.ID, reviewer, ""); err == nil || !strings.Contains(err.Error(), "resolve or reopen F1") {
		t.Fatalf("disputed findings need a verdict: %v", err)
	}
	_, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, tickets.ReplyInput{Action: "reopened"})
	wantErr(t, err, tickets.ErrInvalid, "needs a message")
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, reviewer, tickets.ReplyInput{Action: "reopened", Message: "it does not"}); err != nil {
		t.Fatal(err)
	}
	r = f.submit(r)
	if r.Status != "changes_requested" || r.Findings[0].Status != "reopened" || r.Findings[0].ReopenCount != 1 {
		t.Fatalf("reopened: %+v", r)
	}
}

func TestReviewRewrittenHistoryIsRejected(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.add(r, "blocking", "", "x")
	f.submit(r)
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "fixed"}); err != nil {
		t.Fatal(err)
	}
	f.git.snap.Ancestor = false
	if _, err := f.request(head2); err == nil || !strings.Contains(err.Error(), "not an ancestor of HEAD") {
		t.Fatalf("rewritten history: %v", err)
	}
}

func escalate(f *reviewFixture) tickets.Review {
	f.t.Helper()
	r := f.open(head1)
	f.add(r, "blocking", "a.md", "Disputed one")
	f.add(r, "blocking", "a.md", "Disputed two")
	r = f.submit(r)
	for n := int64(1); n <= 2; n++ {
		if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, n, stageAgent, tickets.ReplyInput{Action: "disputed", Message: "no"}); err != nil {
			f.t.Fatal(err)
		}
	}
	f.git.snap.ChangedFiles = nil
	_, _ = f.request(head1) // waits for the review; the result is checked below
	f.deliver()
	r = f.review()
	for n := int64(1); n <= 2; n++ {
		if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, n, reviewer, tickets.ReplyInput{Action: "reopened", Message: "still wrong"}); err != nil {
			f.t.Fatal(err)
		}
	}
	return f.submit(r)
}

func TestReviewEscalatesAtLastRoundAndAdminDismissesAll(t *testing.T) {
	f := newReviewFixture(t, 2, false)
	r := escalate(f)
	if r.Status != "escalated" || r.Turn != "admin" || r.OpenBlockingFindings != 2 || r.Findings[0].Status != "escalated" {
		t.Fatalf("escalation: %+v", r)
	}
	current, err := f.store.Get(f.ctx, f.ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	current.ApplyStatus(nil, current.UpdatedAt)
	if current.Status != tickets.StatusAwaitingGate || !strings.Contains(current.StatusReason, "Review design-review escalated: 2 findings need a decision") {
		t.Fatalf("status: %s %q", current.Status, current.StatusReason)
	}
	// Only a caller that owns the ticket can ask; an admin request must wait too.
	_, err = f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	wantErr(t, err, tickets.ErrAgentConflict, "no longer owns")
	var failure *tickets.VerificationFailure
	if _, err = f.store.Transition(f.ctx, f.ticket.ID, ""); !errors.As(err, &failure) || failure.Result.Status != "waiting_for_review" || !strings.Contains(failure.Result.Error, "escalated") {
		t.Fatalf("escalated review must wait: %v", err)
	}
	if _, err := f.store.DecideFinding(f.ctx, f.ticket.ID, r.ID, 1, admin, "dismiss", "fine"); err != nil {
		t.Fatal(err)
	}
	if mid := f.review(); mid.Status != "escalated" {
		t.Fatalf("one decision left: %+v", mid)
	}
	done, err := f.store.DecideFinding(f.ctx, f.ticket.ID, r.ID, 2, admin, "dismiss", "")
	if err != nil || done.Status != "approved" || done.ApprovedCommit != head1 || done.Findings[0].Status != "dismissed" || done.Findings[0].Comments[len(done.Findings[0].Comments)-1].Actor != admin.Subject {
		t.Fatalf("all dismissed approves: %+v %v", done, err)
	}
	f.deliver()
	if last := f.rt.messages[len(f.rt.messages)-1]; !strings.Contains(last, "APPROVED") {
		t.Fatalf("stage agent not woken: %q", last)
	}
	moved, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	if err != nil || moved.Stage != "implement" {
		t.Fatalf("advance after admin approval: %+v %v", moved, err)
	}
}

func TestReviewUpheldFindingGrantsOneMoreRound(t *testing.T) {
	f := newReviewFixture(t, 2, false)
	r := escalate(f)
	if _, err := f.store.DecideFinding(f.ctx, f.ticket.ID, r.ID, 1, admin, "uphold", "fix it"); err != nil {
		t.Fatal(err)
	}
	r, err := f.store.DecideFinding(f.ctx, f.ticket.ID, r.ID, 2, admin, "dismiss", "")
	if err != nil || r.Status != "changes_requested" || r.MaxRounds != 3 || r.Round != 2 {
		t.Fatalf("one more round: %+v %v", r, err)
	}
	f.deliver()
	_, err = f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "disputed", Message: "again"})
	wantErr(t, err, tickets.ErrConflict, "cannot be disputed")
	if _, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, 1, stageAgent, tickets.ReplyInput{Action: "fixed"}); err != nil {
		t.Fatal(err)
	}
	f.git.snap.ChangedFiles = []string{"a.md"}
	if _, err := f.request(head3); err == nil {
		t.Fatal("expected waiting_for_review")
	}
	f.deliver()
	r = f.review()
	if r.Round != 3 || r.Rounds[2].GrantedBy != admin.Subject || r.Status != "reviewing" {
		t.Fatalf("round 3: %+v", r)
	}
}

func TestReviewCommandChecksAreSkippedOnApprovedHead(t *testing.T) {
	f := newReviewFixture(t, 3, true)
	r := f.open(head1)
	f.submit(r)
	if r = f.review(); r.Status != "approved" {
		t.Fatalf("not approved: %+v", r)
	}
	// With the review approved, the gate is the remaining requirement.
	result, err := f.request(head1)
	if err == nil || result.Status != "waiting_for_human" || result.Review == nil || result.Review.Status != "approved" || result.Commit != head1 {
		t.Fatalf("gate after review: %+v %v", result, err)
	}
	ticket, err := f.store.Get(f.ctx, f.ticket.ID)
	if err != nil || len(ticket.HumanGates) != 1 {
		t.Fatalf("gate: %+v %v", ticket, err)
	}
	if _, err := f.store.Accept(f.ctx, f.ticket.ID, ticket.HumanGates[0].ID); err != nil {
		t.Fatal(err)
	}
	moved, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	if err != nil || moved.Stage != "implement" {
		t.Fatalf("advance: %+v %v", moved, err)
	}
}

func TestReviewIsCanceledByWorkflowChangeAndArchive(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	changed := f.config
	w := changed.Spec.Workflows["feature"]
	w.Stages[0].Prompt = "A different prompt changes the digest."
	changed.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(f.ctx, changed); err != nil {
		t.Fatal(err)
	}
	if got := f.review(); got.Status != "canceled" {
		t.Fatalf("review survived apply: %+v", got.ReviewSummary)
	}
	_, err := f.store.CreateFinding(f.ctx, f.ticket.ID, r.ID, reviewer, tickets.FindingInput{Severity: "blocking", Title: "t", Body: "b"})
	wantErr(t, err, tickets.ErrConflict, "no longer matches")
	ticket, err := f.store.Get(f.ctx, f.ticket.ID)
	if err != nil || ticket.Review != nil {
		t.Fatalf("canceled reviews are not current: %+v %v", ticket.Review, err)
	}
	// The reviewer held the ticket, so it goes back to the stage agent, whose next
	// request starts again at round 1.
	f.deliver()
	if current, err := f.store.Get(f.ctx, f.ticket.ID); err != nil || current.Agent.Name != "developer" {
		t.Fatalf("ticket not returned to the stage agent: %+v %v", current.Agent, err)
	}
	f.config = changed
	again := f.open(head1)
	if again.ID == r.ID || again.Round != 1 || again.Status != "reviewing" {
		t.Fatalf("new review: %+v", again.ReviewSummary)
	}
	if _, err := f.store.Archive(f.ctx, f.ticket.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := f.review(); got.Status != "canceled" {
		t.Fatalf("archive must cancel: %+v", got.ReviewSummary)
	}
}

func TestDeleteTicketRemovesReviews(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.add(r, "blocking", "", "x")
	if _, err := f.store.Archive(f.ctx, f.ticket.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Delete(f.ctx, f.ticket.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Review(f.ctx, f.ticket.ID, r.ID); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("review left behind: %v", err)
	}
}

func TestReviewStatusWhileInLoop(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	f.open(head1)
	ticket, err := f.store.Get(f.ctx, f.ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	ticket.ApplyStatus(nil, ticket.UpdatedAt)
	if ticket.Status != tickets.StatusWorking || ticket.StatusReason != "Review design-review round 1/3: the reviewer agent is reviewing" {
		t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
	}
}

func TestReviewGitSnapshotFailureBlocksTransition(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	f.git.err = errors.New("Paseo terminal unavailable")
	result, err := f.request(head1)
	if err == nil || result.Status != "failed" || !strings.Contains(result.Error, "could not inspect the worktree for review") || !strings.Contains(result.Error, "terminal unavailable") {
		t.Fatalf("snapshot failure: %+v %v", result, err)
	}
	if all, _ := f.store.Reviews(f.ctx, f.ticket.ID); len(all) != 0 {
		t.Fatalf("a failed snapshot must not open a review: %+v", all)
	}
	// The failure is not sticky: the next request succeeds.
	f.git.err = nil
	f.open(head1)
}

func TestReviewBelongsToItsTicket(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	if _, err := f.store.Review(f.ctx, f.ticket.ID+1, r.ID); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("review of another ticket: %v", err)
	}
	if _, err := f.store.Review(f.ctx, f.ticket.ID, "missing"); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("missing review: %v", err)
	}
	_, err := f.store.CreateFinding(f.ctx, f.ticket.ID+1, r.ID, reviewer, tickets.FindingInput{Severity: "blocking", Title: "t", Body: "b"})
	if !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-ticket finding: %v", err)
	}
}

// A failure while recording the review must finish the transition attempt, so
// the ticket and project are not blocked by an attempt left running.
func TestReviewRecordFailureFinishesTheAttempt(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_review BEFORE INSERT ON review_rounds BEGIN SELECT RAISE(ABORT, 'review storage failed'); END`); err != nil {
		t.Fatal(err)
	}
	result, err := f.request(head1)
	if err == nil || result.Status != "failed" || !strings.Contains(result.Error, "review storage failed") {
		t.Fatalf("expected a failed attempt naming the storage error: %+v %v", result, err)
	}
	if all, err := f.store.Reviews(f.ctx, f.ticket.ID); err != nil || len(all) != 0 {
		t.Fatalf("partial review writes must be rolled back: %+v %v", all, err)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_review`); err != nil {
		t.Fatal(err)
	}
	if r := f.open(head1); r.Round != 1 || r.Status != tickets.ReviewReviewing {
		t.Fatalf("a later request must open the review: %+v", r)
	}
}

// A review compares the worktree with the commit it started from, which the
// dispatch recorded, not with the ref --base named.
func TestReviewComparesWithTheRecordedBaseCommit(t *testing.T) {
	f := newReviewFixture(t, 2, false)
	_, _ = f.request(head1) // waits for the review; the result is checked below
	if f.git.base != "main" {
		t.Fatalf("a dispatch without a recorded commit compares with %q, want the base ref", f.git.base)
	}
	g := newReviewFixture(t, 2, false)
	db, err := sql.Open("sqlite", g.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE ticket_dispatches SET base_commit = ?`, baseCommit); err != nil {
		t.Fatal(err)
	}
	_, _ = g.request(head1) // waits for the review; the result is checked below
	if g.git.base != baseCommit {
		t.Fatalf("review compares with %q, want the recorded commit %s", g.git.base, baseCommit)
	}
}
