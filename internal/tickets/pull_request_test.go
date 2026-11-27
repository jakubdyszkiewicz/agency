package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/agentstate"
	"agency/internal/github"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

type fakeHost struct {
	mu           sync.Mutex
	found        map[string][]github.Found
	prs          map[int]*github.Observation
	errs         map[int]error
	batchErr     error
	findErr      error
	observeCalls [][]github.Ref
	// observedAt, when set, dates the observations, as for a poll that
	// started before something else stored a newer one.
	observedAt time.Time
}

func (h *fakeHost) FindPullRequests(_ context.Context, _ github.Repo, branch string) ([]github.Found, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.found[branch], h.findErr
}

func (h *fakeHost) Observe(_ context.Context, refs []github.Ref) []github.Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.observeCalls = append(h.observeCalls, append([]github.Ref(nil), refs...))
	out := make([]github.Result, len(refs))
	for i, ref := range refs {
		switch {
		case h.batchErr != nil:
			out[i].Err = h.batchErr
		case h.errs[ref.Number] != nil:
			out[i].Err = h.errs[ref.Number]
		case h.prs[ref.Number] != nil:
			copied := *h.prs[ref.Number]
			copied.ObservedAt = time.Now()
			if !h.observedAt.IsZero() {
				copied.ObservedAt = h.observedAt
			}
			out[i].Observation = &copied
		default:
			out[i].Err = fmt.Errorf("gh: %s: not found", ref)
		}
	}
	return out
}

// prGit answers the snapshot questions about the worker workspace.
type prGit struct {
	snap         agentruntime.GitSnapshot
	notAncestors map[string]bool
	err          error
	requests     []agentruntime.GitSnapshotRequest
}

func (g *prGit) Snapshot(_ context.Context, _ tickets.Agent, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	g.requests = append(g.requests, req)
	s := g.snap
	if !req.Branch {
		s.Branch = ""
	}
	s.AncestorOf = map[string]bool{}
	for _, c := range req.Ancestors {
		s.AncestorOf[c] = !g.notAncestors[c] || c == s.Head
	}
	return s, g.err
}

const (
	prHead1  = "a111111111111111111111111111111111111111"
	prHead2  = "a222222222222222222222222222222222222222"
	prHead3  = "a333333333333333333333333333333333333333"
	prBranch = "agency/example-project-1-abc"
)

type prFixture struct {
	t      *testing.T
	ctx    context.Context
	store  *tickets.Store
	path   string
	git    *prGit
	host   *fakeHost
	rt     *handoffRuntime
	config workflow.Config
	id     int64
}

func prDefinition(t *testing.T, maxRounds int) workflow.Config {
	c := definition(t)
	c.Spec.Agents = append(c.Spec.Agents, workflow.AgentDefinition{Name: "tester", Provider: workflow.Provider{Kind: "codex", Codex: &workflow.ProviderSettings{}}, Prompt: "Independent testing."})
	w := c.Spec.Workflows["feature"]
	w.Stages = []workflow.Stage{
		{Name: "implement", Agent: "developer", Prompt: "Implement it."},
		{Name: "pull-request", Agent: "developer", Prompt: "Open the PR and look after it.", PullRequest: &workflow.PullRequest{MaxRounds: maxRounds}},
		{Name: "testing", Agent: "tester", Prompt: "Test it."},
	}
	c.Spec.Workflows["feature"] = w
	return c.Normalized()
}

func baseObservation() *github.Observation {
	return &github.Observation{Number: 7, URL: "https://github.com/example/project/pull/7", State: "OPEN", Author: "bot", AuthorType: "User", HeadBranch: prBranch, HeadOID: prHead1,
		BaseBranch: "main", Mergeable: "MERGEABLE", MergeStateStatus: "CLEAN", ChecksHead: prHead1,
		Checks: []github.Check{{Name: "unit", Status: "completed", Conclusion: "success", RunID: "11"}}, Threads: []github.Thread{}, Comments: []github.Comment{}}
}

func newPRFixture(t *testing.T, maxRounds int) *prFixture {
	t.Helper()
	return newPRFixtureWith(t, prDefinition(t, maxRounds), nil)
}

// newPRFixtureWith starts from a given configuration and, when runner is set,
// runs command checks with it instead of a Paseo workspace.
func newPRFixtureWith(t *testing.T, c workflow.Config, runner tickets.CheckRunner) *prFixture {
	t.Helper()
	return newPRFixtureSetup(t, c, runner, nil)
}

// newPRFixtureSetup is newPRFixtureWith with a hook that configures the store
// before the ticket is created, for example to set a trace recorder.
func newPRFixtureSetup(t *testing.T, c workflow.Config, runner tickets.CheckRunner, setup func(*tickets.Store)) *prFixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pr.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	g := &prGit{snap: agentruntime.GitSnapshot{Clean: true, Head: prHead1, Branch: prBranch}, notAncestors: map[string]bool{}}
	host := &fakeHost{found: map[string][]github.Found{}, prs: map[int]*github.Observation{}, errs: map[int]error{}}
	s.UseGitInspector(g)
	s.UsePullRequestHost(host)
	if setup != nil {
		setup(s)
	}
	if runner != nil {
		s.UseCheckRunner(runner)
	}
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "Babysit", Project: c.Metadata.Project, Workflow: "feature"})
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
	if _, err := s.Claim(ctx, ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session", AuthSessionID: "developer-binding", DispatchID: d.ID}); err != nil {
		t.Fatal(err)
	}
	f := &prFixture{t: t, ctx: ctx, store: s, path: path, git: g, host: host, rt: &handoffRuntime{}, config: c, id: ticket.ID}
	for _, stage := range []string{"implement", "pull-request"} {
		if _, err := s.TransitionAs(ctx, ticket.ID, stage, "developer-session"); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *prFixture) agentRequest() (tickets.VerificationResult, error) {
	f.t.Helper()
	_, err := f.store.TransitionAs(f.ctx, f.id, "", "developer-session")
	var failure *tickets.VerificationFailure
	if errors.As(err, &failure) {
		return failure.Result, err
	}
	return tickets.VerificationResult{}, err
}

// open registers the PR on GitHub for the branch.
func (f *prFixture) open(mutate ...func(*github.Observation)) {
	f.t.Helper()
	o := baseObservation()
	for _, m := range mutate {
		m(o)
	}
	f.host.prs[7] = o
	f.host.found[prBranch] = []github.Found{{Number: 7, URL: o.URL, State: "OPEN", Author: "bot", AuthorType: "User", HeadBranch: prBranch, HeadOID: prHead1, BaseBranch: "main"}}
}

func (f *prFixture) start() tickets.VerificationResult {
	f.t.Helper()
	if f.host.prs[7] == nil {
		f.open()
	}
	result, err := f.agentRequest()
	if err == nil || result.Status != "waiting_for_pull_request" {
		f.t.Fatalf("expected the watch to start: %+v %v", result, err)
	}
	return result
}

func (f *prFixture) edit(mutate func(*github.Observation)) { mutate(f.host.prs[7]) }

func (f *prFixture) poll() {
	f.t.Helper()
	if err := f.store.PollPullRequests(f.ctx); err != nil {
		f.t.Fatal(err)
	}
}

func (f *prFixture) deliver() {
	f.t.Helper()
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", f.rt); err != nil {
		f.t.Fatal(err)
	}
}

func (f *prFixture) watch() tickets.PullRequestSummary {
	f.t.Helper()
	list, err := f.store.PullRequests(f.ctx, f.id)
	if err != nil || len(list) == 0 {
		f.t.Fatalf("watches: %v %v", list, err)
	}
	return list[len(list)-1]
}

func (f *prFixture) detail() tickets.PullRequest {
	f.t.Helper()
	pr, err := f.store.PullRequest(f.ctx, f.id, f.watch().ID)
	if err != nil {
		f.t.Fatal(err)
	}
	return pr
}

func (f *prFixture) ticket() tickets.Ticket {
	f.t.Helper()
	ticket, err := f.store.Get(f.ctx, f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	ticket.ApplyStatus(nil, time.Now())
	return ticket
}

func (f *prFixture) sql(statement string) {
	f.t.Helper()
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		f.t.Fatal(err)
	}
}

func item(t *testing.T, p tickets.PullRequest, label string) tickets.PullRequestItem {
	t.Helper()
	for _, it := range p.Items {
		if it.Label == label {
			return it
		}
	}
	t.Fatalf("no item %s in %+v", label, p.Items)
	return tickets.PullRequestItem{}
}

func at(d time.Duration) time.Time { return time.Now().UTC().Add(d).Truncate(time.Second) }

func comment(id, author, body string, when time.Time) github.ThreadComment {
	return github.ThreadComment{ID: id, DatabaseID: int64(len(id)) * 1000, Author: author, AuthorType: "User", Body: body, URL: "https://github.com/example/project/pull/7#discussion_" + id, CreatedAt: when}
}

func threadOf(id string, comments ...github.ThreadComment) github.Thread {
	return github.Thread{ID: id, Path: "a.go", Line: 3, Comments: comments}
}

// failedCheck is a failed "unit" check of a CI run.
func failedCheck(run string) github.Check {
	return github.Check{Name: "unit", Status: "completed", Conclusion: "failure", RunID: run, URL: "https://github.com/example/project/actions/runs/" + run}
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Fatalf("expected %q in:\n%s", p, text)
		}
	}
}

func TestStartingTheWatchChecksTheWorktreeAndThePullRequest(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(f *prFixture)
		expect string
	}{
		{"dirty worktree", func(f *prFixture) { f.git.snap.Clean, f.git.snap.Status = false, "?? notes.txt" }, "uncommitted changes"},
		{"detached head", func(f *prFixture) { f.git.snap.Branch = "" }, "not on a branch"},
		{"no pull request", func(f *prFixture) { f.host.found = map[string][]github.Found{} }, "No open PR has head " + prBranch + ". Push the branch and open it with gh pr create --base main"},
		{"two pull requests", func(f *prFixture) {
			f.host.found[prBranch] = append(f.host.found[prBranch], github.Found{Number: 8, State: "OPEN", HeadOID: prHead1, BaseBranch: "main"})
		}, "Several open PRs"},
		{"fork", func(f *prFixture) { f.host.found[prBranch][0].CrossRepository = true }, "comes from a fork"},
		{"wrong base", func(f *prFixture) { f.host.found[prBranch][0].BaseBranch = "develop" }, "targets develop, but this ticket was dispatched from main"},
		{"local is ahead", func(f *prFixture) { f.host.found[prBranch][0].HeadOID = prHead2 }, "Run git push"},
		{"remote is ahead", func(f *prFixture) {
			f.host.found[prBranch][0].HeadOID = prHead2
			f.git.notAncestors[prHead2] = true
		}, "git pull --no-rebase"},
		{"lookup failure", func(f *prFixture) { f.host.findErr = errors.New("gh: HTTP 401: Bad credentials") }, "Bad credentials"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newPRFixture(t, 5)
			f.open()
			c.setup(f)
			result, err := f.agentRequest()
			if err == nil || result.Status != "failed" {
				t.Fatalf("expected a failure: %+v %v", result, err)
			}
			contains(t, result.Error, c.expect)
			list, _ := f.store.PullRequests(f.ctx, f.id)
			if len(list) != 0 || f.ticket().Stage != "pull-request" {
				t.Fatalf("a failed start must not create a watch or move the ticket: %+v", list)
			}
			if _, err := f.store.TransitionAs(f.ctx, f.id, "", "developer-session"); err == nil {
				t.Fatal("the agent never moves the ticket")
			}
		})
	}
}

func TestStartingTheWatchRecordsTheAuthorAndYields(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	result := f.start()
	contains(t, result.Error, "Agency is watching PR #7", "bot")
	w := f.watch()
	if w.Number != 7 || w.AgentLogin != "bot" || w.Round != 0 || w.RoundOpen || w.Status != "watching" || w.MaxRounds != 5 || w.BaseBranch != "main" || w.StageAgent != "developer" {
		t.Fatalf("watch: %+v", w)
	}
	ticket := f.ticket()
	if ticket.Stage != "pull-request" || ticket.NextAction != "yield" || ticket.PullRequest == nil || ticket.Status != tickets.StatusAwaitingExternal {
		t.Fatalf("ticket: %+v", ticket)
	}
	if ticket.Verification == nil || ticket.Verification.Status != "waiting_for_pull_request" || ticket.Verification.PullRequest == nil {
		t.Fatalf("verification: %+v", ticket.Verification)
	}
	// A second request while no round is open changes nothing.
	again, err := f.agentRequest()
	if err == nil || again.Status != "waiting_for_pull_request" {
		t.Fatalf("again: %+v %v", again, err)
	}
	contains(t, again.Error, "No round is open")
	list, _ := f.store.PullRequests(f.ctx, f.id)
	if len(list) != 1 {
		t.Fatalf("watches: %+v", list)
	}
}

func TestOnlyTheStageAgentStartsAWatch(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	if _, err := f.store.TransitionAs(f.ctx, f.id, "", "someone-else"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("got %v", err)
	}
}

func TestObservationOpensARoundWithItemsAndConditions(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{
			threadOf("TH1", comment("c1", "alice", "Please rename this function to something clearer", at(-time.Hour))),
			threadOf("TH2", comment("c2", "alice", "Looks fine", at(-3*time.Hour)), comment("c3", "bot", "Fixed in abc", at(-2*time.Hour))),
			threadOf("TH3", comment("c4", "alice", "Already done", at(-time.Hour))),
			threadOf("TH4", comment("c5", "coverage-bot", "Coverage dropped", at(-time.Hour))),
		}
		o.Threads[2].IsResolved = true
		o.Threads[3].Comments[0].AuthorType = "Bot"
		o.Comments = []github.Comment{
			{ID: "IC1", Kind: "comment", Author: "alice", AuthorType: "User", Body: "Could you also update the docs?", URL: "https://github.com/x/pull/7#issuecomment-1", CreatedAt: at(-time.Hour)},
			{ID: "IC2", Kind: "comment", Author: "dependabot", AuthorType: "Bot", Body: "Preview deployed", URL: "u", CreatedAt: at(-time.Hour)},
			{ID: "IC3", Kind: "comment", Author: "bot", AuthorType: "User", Body: "My own comment", URL: "u", CreatedAt: at(-2 * time.Hour)},
			{ID: "RV1", Kind: "review", Author: "bob", AuthorType: "User", Body: "Overall: needs tests", URL: "https://github.com/x/pull/7#pullrequestreview-1", CreatedAt: at(-time.Hour)},
		}
		o.Checks = []github.Check{failedCheck("11"), {Name: "lint", Status: "in_progress"}, {Name: "e2e", Status: "completed", Conclusion: "success"}}
		o.Mergeable, o.MergeStateStatus = "CONFLICTING", "BEHIND"
	})
	f.poll()
	pr := f.detail()
	labels := map[string]string{}
	for _, it := range pr.Items {
		labels[it.Label] = it.Kind + ":" + it.Status
	}
	// TH2 was answered by the agent and TH3 is resolved; TH4 is a bot thread, which counts.
	want := map[string]string{"T1": "thread:open", "T2": "thread:open", "C1": "comment:open", "C2": "comment:open", "K1": "check:open"}
	if len(labels) != len(want) {
		t.Fatalf("items: %v", labels)
	}
	for label, status := range want {
		if labels[label] != status {
			t.Fatalf("items: %v, want %v", labels, want)
		}
	}
	if item(t, pr, "T2").Author != "coverage-bot" {
		t.Fatalf("review threads count whoever the author: %+v", pr.Items)
	}
	for _, it := range pr.Items {
		if it.Author == "dependabot" || it.Author == "bot" {
			t.Fatalf("bot conversation comments and the agent's own comments are ignored: %+v", it)
		}
	}
	if item(t, pr, "T1").ReplyTo == "" || item(t, pr, "K1").RunID != "11" {
		t.Fatalf("items: %+v", pr.Items)
	}
	w := pr.Summary
	if !w.RoundOpen || w.Round != 1 || len(w.Conditions) != 2 || w.Conditions[0] != "conflict" || w.Conditions[1] != "behind" {
		t.Fatalf("round: %+v", w)
	}
	if w.Checks.Total != 3 || w.Checks.Failed != 1 || w.Checks.Pending != 1 || w.Checks.Passed != 1 {
		t.Fatalf("checks: %+v", w.Checks)
	}
	if len(pr.Rounds) != 1 || pr.Rounds[0].StartHead != prHead1 || len(pr.Rounds[0].Items) != 5 {
		t.Fatalf("rounds: %+v", pr.Rounds)
	}
	ticket := f.ticket()
	if ticket.Status != tickets.StatusWorking || !strings.Contains(ticket.StatusReason, "waking the developer agent") {
		t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
	}
	f.deliver()
	if len(f.rt.messages) != 1 {
		t.Fatalf("messages: %v", f.rt.messages)
	}
	message := f.rt.messages[0]
	contains(t, message, "round 1 of 5", "https://github.com/example/project/pull/7", "T1 alice on a.go:3", "reply to comment ID", "C1 alice", "K1 unit failure", "workflow run 11", "merge origin/main", "agency ticket transition 1", "agency ticket pr escalate 1")
	if f.rt.jobs[0].Purpose != "pull_request" || f.rt.jobs[0].PullRequestID != w.ID {
		t.Fatalf("job: %+v", f.rt.jobs[0])
	}
	ticket = f.ticket()
	if ticket.Status != tickets.StatusWorking || !strings.Contains(ticket.StatusReason, "round 1/5") || !strings.Contains(ticket.StatusReason, "handling") {
		t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
	}
	// A poll in the middle of a round opens no second round.
	f.poll()
	if got := f.watch(); got.Round != 1 {
		t.Fatalf("round: %+v", got)
	}
}

func TestResolvedThreadsAndOutdatedThreads(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Fix this", at(-time.Hour)))}
	})
	f.poll()
	if got := item(t, f.detail(), "T1").Status; got != "open" {
		t.Fatal(got)
	}
	// A fix makes the thread outdated; the reviewer decides, so nothing changes.
	f.edit(func(o *github.Observation) { o.Threads[0].IsOutdated = true })
	f.poll()
	if got := item(t, f.detail(), "T1").Status; got != "open" {
		t.Fatalf("outdated threads stay open: %s", got)
	}
	f.edit(func(o *github.Observation) { o.Threads[0].IsResolved = true })
	f.poll()
	if got := item(t, f.detail(), "T1").Status; got != "resolved" {
		t.Fatalf("resolving the thread resolves its item: %s", got)
	}
}

func TestAgentCommentsNeverCreateItems(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "bot", "I explain why", at(-time.Hour)))}
		o.Checks = []github.Check{{Name: "unit", Status: "in_progress"}}
	})
	f.poll()
	pr := f.detail()
	if len(pr.Items) != 0 || pr.Summary.Round != 0 {
		t.Fatalf("nothing to do: %+v", pr)
	}
}

func TestHeadMovedOpensARoundOnlyWhenNoRoundIsOpen(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead2, prHead2 })
	f.poll()
	w := f.watch()
	if !w.RoundOpen || len(w.Conditions) != 1 || w.Conditions[0] != "head_moved" {
		t.Fatalf("someone else pushed: %+v", w)
	}
	rounds := f.detail().Rounds
	if rounds[0].StartHead != prHead1 || rounds[0].RemoteHead != prHead2 {
		t.Fatalf("round: %+v", rounds[0])
	}
	f.deliver()
	contains(t, f.rt.messages[0], "someone else pushed", "git pull --no-rebase")
	// During the round the agent pushes on purpose: no new condition.
	f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead3, prHead3 })
	f.poll()
	if w := f.watch(); w.Round != 1 {
		t.Fatalf("a push during a round is not a new round: %+v", w)
	}
}

func TestAnObservationOlderThanTheStoredOneIsIgnored(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.poll()
	// A poll that read the branch before the stored observation was taken
	// must not report a push that is already accounted for.
	f.host.observedAt = time.Now().Add(-time.Minute)
	f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead2, prHead2 })
	f.poll()
	if w := f.watch(); w.RoundOpen || w.Round != 0 {
		t.Fatalf("a stale observation opened a round: %+v", w)
	}
	f.host.observedAt = time.Time{}
	f.poll()
	if w := f.watch(); !w.RoundOpen || len(w.Conditions) != 1 || w.Conditions[0] != "head_moved" {
		t.Fatalf("a fresh observation is applied: %+v", w)
	}
}

func TestSubmissionRules(t *testing.T) {
	setup := func(t *testing.T) *prFixture {
		f := newPRFixture(t, 5)
		f.open()
		f.start()
		f.edit(func(o *github.Observation) {
			o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename this", at(-time.Hour)))}
			o.Comments = []github.Comment{{ID: "IC1", Kind: "comment", Author: "alice", AuthorType: "User", Body: "Docs?", URL: "u", CreatedAt: at(-time.Hour)}}
			o.Checks = []github.Check{failedCheck("11")}
			o.Mergeable = "CONFLICTING"
		})
		f.poll()
		f.deliver()
		if !f.watch().RoundOpen {
			t.Fatal("round must be open")
		}
		return f
	}
	// fix applies everything the agent is asked to do.
	fix := func(f *prFixture) {
		f.git.snap.Head = prHead2
		f.edit(func(o *github.Observation) {
			o.HeadOID, o.ChecksHead = prHead2, prHead2
			o.Mergeable = "MERGEABLE"
			o.Checks = []github.Check{{Name: "unit", Status: "in_progress"}}
			o.Threads[0].Comments = append(o.Threads[0].Comments, comment("c9", "bot", "Fixed in a222", at(time.Hour)))
			o.Comments = append(o.Comments, github.Comment{ID: "IC9", Kind: "comment", Author: "bot", AuthorType: "User", Body: "Docs updated", URL: "u", CreatedAt: at(time.Hour)})
		})
	}
	expectProblem := func(t *testing.T, f *prFixture, parts ...string) {
		t.Helper()
		result, err := f.agentRequest()
		if err == nil || result.Status != "failed" {
			t.Fatalf("expected the submission to fail: %+v %v", result, err)
		}
		contains(t, result.Error, parts...)
		contains(t, result.Error, "the round stays open")
		if w := f.watch(); !w.RoundOpen || w.Round != 1 {
			t.Fatalf("the round must stay open: %+v", w)
		}
	}
	t.Run("nothing done", func(t *testing.T) {
		f := setup(t)
		expectProblem(t, f, "T1 (https://github.com/example/project/pull/7#discussion_c1) has no reply from bot newer than alice's comment", "gh api user", "C1", "K1 (unit) still fails on the same commit", "gh run rerun 11", "merge origin/main")
	})
	t.Run("everything done", func(t *testing.T) {
		f := setup(t)
		fix(f)
		result, err := f.agentRequest()
		if err == nil || result.Status != "waiting_for_pull_request" || !strings.Contains(result.Error, "Round 1 of PR #7 is complete") {
			t.Fatalf("result: %+v %v", result, err)
		}
		w := f.watch()
		if w.RoundOpen || w.Round != 1 {
			t.Fatalf("round: %+v", w)
		}
		pr := f.detail()
		if pr.Rounds[0].SubmittedHead != prHead2 || pr.Rounds[0].SubmittedAt == nil {
			t.Fatalf("round: %+v", pr.Rounds[0])
		}
		if got := item(t, pr, "T1").Status; got != "answered" {
			t.Fatalf("T1: %s", got)
		}
		if got := item(t, pr, "K1").Status; got != "resolved" {
			t.Fatalf("a new head supersedes the failed check: %s", got)
		}
		if f.ticket().Stage != "pull-request" || f.ticket().NextAction != "yield" {
			t.Fatalf("ticket: %+v", f.ticket())
		}
		// The next poll opens no round: the CI run is pending.
		f.poll()
		if got := f.watch(); got.RoundOpen || got.Round != 1 {
			t.Fatalf("round: %+v", got)
		}
	})
	t.Run("dirty worktree", func(t *testing.T) {
		f := setup(t)
		fix(f)
		f.git.snap.Clean, f.git.snap.Status = false, " M a.go"
		expectProblem(t, f, "uncommitted changes")
	})
	t.Run("not pushed", func(t *testing.T) {
		f := setup(t)
		fix(f)
		f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead1, prHead1 })
		expectProblem(t, f, "is ahead of the PR head", "git push")
	})
	t.Run("remote is ahead", func(t *testing.T) {
		f := setup(t)
		fix(f)
		f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead3, prHead3 })
		f.git.notAncestors[prHead3] = true
		expectProblem(t, f, "is not in your branch", "git pull --no-rebase origin "+prBranch)
	})
	t.Run("rewritten history", func(t *testing.T) {
		f := setup(t)
		fix(f)
		f.git.notAncestors[prHead1] = true
		expectProblem(t, f, "not an ancestor of HEAD", "no rebase and no force-push")
	})
	t.Run("conflict needs a new commit", func(t *testing.T) {
		f := setup(t)
		fix(f)
		f.git.snap.Head = prHead1
		f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead1, prHead1 })
		expectProblem(t, f, "in conflict with its base branch", "needs a new commit")
	})
	t.Run("a thread resolved on GitHub needs no reply", func(t *testing.T) {
		f := setup(t)
		fix(f)
		f.edit(func(o *github.Observation) {
			o.Threads[0].Comments = o.Threads[0].Comments[:1]
			o.Threads[0].IsResolved = true
		})
		result, err := f.agentRequest()
		if err == nil || result.Status != "waiting_for_pull_request" {
			t.Fatalf("result: %+v %v", result, err)
		}
	})
	t.Run("a re-run satisfies a failed check on the same commit", func(t *testing.T) {
		f := setup(t)
		fix(f)
		f.git.snap.Head = prHead1
		f.edit(func(o *github.Observation) {
			o.HeadOID, o.ChecksHead = prHead1, prHead1
			o.Mergeable = "MERGEABLE"
			o.Checks = []github.Check{{Name: "unit", Status: "in_progress"}}
		})
		result, err := f.agentRequest()
		if err == nil || result.Status != "failed" {
			t.Fatalf("an unchanged head fails only on conflicts: %+v %v", result, err)
		}
		// Drop the conflict condition by making the round conflict-free.
		f.sql(`UPDATE pull_request_rounds SET conditions = '[]'`)
		result, err = f.agentRequest()
		if err == nil || result.Status != "waiting_for_pull_request" {
			t.Fatalf("a re-run counts: %+v %v", result, err)
		}
		if got := item(t, f.detail(), "K1").Status; got != "rerun" {
			t.Fatalf("K1: %s", got)
		}
		// The re-run fails again on the same head: the item reopens and a round follows.
		f.edit(func(o *github.Observation) { o.Checks = []github.Check{failedCheck("12")} })
		f.poll()
		pr := f.detail()
		if item(t, pr, "K1").Status != "open" || item(t, pr, "K1").RunID != "12" || pr.Summary.Round != 2 || !pr.Summary.RoundOpen {
			t.Fatalf("the failed re-run must open another round: %+v", pr)
		}
	})
	t.Run("a poll during the round does not hide a re-run", func(t *testing.T) {
		f := setup(t)
		f.git.snap.Head = prHead1
		f.sql(`UPDATE pull_request_rounds SET conditions = '[]'`)
		f.edit(func(o *github.Observation) {
			o.Mergeable = "MERGEABLE"
			o.Threads[0].Comments = append(o.Threads[0].Comments, comment("c9", "bot", "Reply", at(time.Hour)))
			o.Comments = append(o.Comments, github.Comment{ID: "IC9", Kind: "comment", Author: "bot", AuthorType: "User", Body: "Answer", URL: "u", CreatedAt: at(time.Hour)})
			o.Checks = []github.Check{failedCheck("12")}
		})
		f.poll() // the agent re-ran the check and it failed again, all within the round
		result, err := f.agentRequest()
		if err == nil || result.Status != "waiting_for_pull_request" {
			t.Fatalf("a re-run that fails again still counts as a re-run: %+v %v", result, err)
		}
		// The next round handles the repeated failure.
		f.poll()
		if w := f.watch(); !w.RoundOpen || w.Round != 2 {
			t.Fatalf("round: %+v", w)
		}
	})
}

func TestEscalatedRoundSkipsTheSubmissionChecks(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	f.deliver()
	if _, err := f.store.EscalatePullRequest(f.ctx, f.id, f.watch().ID, tickets.ReviewActor{Agent: "developer"}, ""); err == nil {
		t.Fatal("a message is required")
	}
	summary, err := f.store.EscalatePullRequest(f.ctx, f.id, f.watch().ID, tickets.ReviewActor{Agent: "developer", Subject: "agent"}, "CI is broken on main")
	if err != nil || summary.Status != "escalated" || !strings.Contains(summary.Escalation, "the developer agent asks for help: CI is broken on main") {
		t.Fatalf("escalate: %+v %v", summary, err)
	}
	ticket := f.ticket()
	if ticket.Status != tickets.StatusAwaitingGate || !strings.Contains(ticket.StatusReason, "asks for help") {
		t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
	}
	// Idempotent.
	if again, err := f.store.EscalatePullRequest(f.ctx, f.id, f.watch().ID, tickets.ReviewActor{Agent: "developer"}, "again"); err != nil || again.Status != "escalated" {
		t.Fatalf("again: %+v %v", again, err)
	}
	f.git.snap.Clean = false
	result, err := f.agentRequest()
	if err == nil || result.Status != "waiting_for_pull_request" || !strings.Contains(result.Error, "escalated") {
		t.Fatalf("the transition after escalating skips the checks: %+v %v", result, err)
	}
	if f.watch().RoundOpen {
		t.Fatal("the round ends")
	}
	// No round opens while escalated.
	f.poll()
	if got := f.watch(); got.Round != 1 || got.Status != "escalated" {
		t.Fatalf("watch: %+v", got)
	}
}

func TestEscalationPermissions(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	id := f.watch().ID
	if _, err := f.store.EscalatePullRequest(f.ctx, f.id, id, tickets.ReviewActor{Agent: "developer"}, "help"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("no round is open: %v", err)
	}
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	for _, actor := range []tickets.ReviewActor{{Admin: true, Subject: "admin/ops"}, {Agent: "tester"}, {}} {
		if _, err := f.store.EscalatePullRequest(f.ctx, f.id, id, actor, "help"); !errors.Is(err, tickets.ErrForbidden) {
			t.Fatalf("%+v: %v", actor, err)
		}
	}
	if _, err := f.store.ResumePullRequest(f.ctx, f.id, id, tickets.ReviewActor{Agent: "developer"}, 0, ""); !errors.Is(err, tickets.ErrForbidden) && !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("agents cannot resume: %v", err)
	}
	if _, err := f.store.PullRequest(f.ctx, 999, id); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestTheRoundLimitEscalatesAndResumeGrantsRounds(t *testing.T) {
	f := newPRFixture(t, 1)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	f.deliver()
	f.edit(func(o *github.Observation) {
		o.Threads[0].Comments = append(o.Threads[0].Comments, comment("c2", "bot", "No: it is the established name", at(time.Hour)))
	})
	if result, err := f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" {
		t.Fatalf("%+v %v", result, err)
	}
	f.edit(func(o *github.Observation) {
		o.Threads[0].Comments = append(o.Threads[0].Comments, comment("c3", "alice", "Still disagree", at(2*time.Hour)))
	})
	f.poll()
	w := f.watch()
	if w.Status != "escalated" || w.RoundOpen || w.Round != 1 || w.Escalation != "PR #7: all 1 rounds used; 1 item still need work" {
		t.Fatalf("watch: %+v", w)
	}
	ticket := f.ticket()
	if ticket.Status != tickets.StatusAwaitingGate || ticket.StatusReason != w.Escalation {
		t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
	}
	admin := tickets.ReviewActor{Admin: true, Subject: "admin/ops"}
	resumed, err := f.store.ResumePullRequest(f.ctx, f.id, w.ID, admin, 0, "Alice has the final say, answer her once more")
	if err != nil || resumed.Status != "watching" || resumed.MaxRounds != 2 {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	f.poll()
	w = f.watch()
	if !w.RoundOpen || w.Round != 2 {
		t.Fatalf("watch: %+v", w)
	}
	rounds := f.detail().Rounds
	if rounds[1].GrantedBy != "admin/ops" || !strings.Contains(rounds[1].Message, "final say") {
		t.Fatalf("round: %+v", rounds[1])
	}
	f.deliver()
	contains(t, f.rt.messages[len(f.rt.messages)-1], "Message from admin/ops", "Alice has the final say")
	// Extra rounds can be granted explicitly.
	if _, err := f.store.ResumePullRequest(f.ctx, f.id, w.ID, admin, 0, ""); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("a watching PR cannot be resumed: %v", err)
	}
}

func TestResumeWithExplicitRoundsAfterEscalation(t *testing.T) {
	f := newPRFixture(t, 3)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	f.deliver()
	id := f.watch().ID
	if _, err := f.store.EscalatePullRequest(f.ctx, f.id, id, tickets.ReviewActor{Agent: "developer"}, "I need a decision"); err != nil {
		t.Fatal(err)
	}
	// Resuming closes the open round and grants the rounds.
	resumed, err := f.store.ResumePullRequest(f.ctx, f.id, id, tickets.ReviewActor{Admin: true, Subject: "admin/ops"}, 4, "decided: rename it")
	if err != nil || resumed.MaxRounds != 7 || resumed.RoundOpen {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	f.poll()
	if w := f.watch(); !w.RoundOpen || w.Round != 2 {
		t.Fatalf("watch: %+v", w)
	}
}

func TestClosedPullRequestWaitsForAHumanAndReopenContinues(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) { o.State = "CLOSED" })
	f.poll()
	ticket := f.ticket()
	if f.watch().Status != "closed" || ticket.Status != tickets.StatusAwaitingInput || ticket.StatusReason != "PR #7 was closed without merging" {
		t.Fatalf("closed: %+v %s %q", f.watch(), ticket.Status, ticket.StatusReason)
	}
	// The agent is not woken, whatever the PR looks like.
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	if got := f.watch(); got.RoundOpen || got.Round != 0 {
		t.Fatalf("a closed PR wakes nobody: %+v", got)
	}
	result, err := f.agentRequest()
	if err == nil || result.Status != "waiting_for_pull_request" || !strings.Contains(result.Error, "closed without merging") {
		t.Fatalf("%+v %v", result, err)
	}
	f.edit(func(o *github.Observation) { o.State = "OPEN" })
	f.poll()
	if got := f.watch(); got.Status != "watching" || !got.RoundOpen {
		t.Fatalf("reopening continues the watch: %+v", got)
	}
}

func TestResumeAfterClosedStartsOver(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) { o.State = "CLOSED" })
	f.poll()
	old := f.watch()
	admin := tickets.ReviewActor{Admin: true, Subject: "admin/ops"}
	if _, err := f.store.ResumePullRequest(f.ctx, f.id, old.ID, tickets.ReviewActor{Subject: "x"}, 0, "x"); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("got %v", err)
	}
	resumed, err := f.store.ResumePullRequest(f.ctx, f.id, old.ID, admin, 0, "Reviewers rejected X; do Y and open a new PR")
	if err != nil || resumed.Status != "abandoned" {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	f.deliver()
	if len(f.rt.messages) != 1 {
		t.Fatalf("messages: %v", f.rt.messages)
	}
	contains(t, f.rt.messages[0], "start over", "Reviewers rejected X; do Y", "gh pr create")
	if f.ticket().Stage != "pull-request" {
		t.Fatal("the ticket stays in the stage")
	}
	// The agent opens a new PR; the next request starts a new watch with fresh rounds.
	f.host.prs[8] = baseObservation()
	f.host.prs[8].Number = 8
	f.host.found[prBranch] = []github.Found{{Number: 8, URL: "https://github.com/example/project/pull/8", State: "OPEN", Author: "bot", HeadBranch: prBranch, HeadOID: prHead1, BaseBranch: "main"}}
	f.start()
	list, _ := f.store.PullRequests(f.ctx, f.id)
	if len(list) != 2 || list[1].Number != 8 || list[1].Round != 0 || list[0].Status != "abandoned" {
		t.Fatalf("watches: %+v", list)
	}
}

func TestAdminTransitionOnlyWithoutAnOpenPullRequest(t *testing.T) {
	t.Run("only to the next stage", func(t *testing.T) {
		f := newPRFixture(t, 5)
		ctx := tickets.WithActor(f.ctx, "admin/ops")
		if _, err := f.store.TransitionAs(ctx, f.id, "backlog", ""); !errors.Is(err, tickets.ErrInvalid) {
			t.Fatalf("an admin moved the ticket out of order: %v", err)
		}
		if f.ticket().Stage != "pull-request" {
			t.Fatal("nothing changes")
		}
	})
	t.Run("no watch was started", func(t *testing.T) {
		f := newPRFixture(t, 5)
		ctx := tickets.WithActor(f.ctx, "admin/ops")
		moved, err := f.store.TransitionAs(ctx, f.id, "", "")
		if err != nil || moved.Stage != "testing" {
			t.Fatalf("an admin can move on without a PR: %+v %v", moved, err)
		}
		if v, _ := f.store.Verifications(f.ctx, f.id); v[len(v)-1].Actor != "admin/ops" {
			t.Fatalf("attempt: %+v", v[len(v)-1])
		}
	})
	t.Run("open pull request", func(t *testing.T) {
		f := newPRFixture(t, 5)
		f.open()
		f.start()
		_, err := f.store.TransitionAs(f.ctx, f.id, "", "")
		if !errors.Is(err, tickets.ErrConflict) || !strings.Contains(err.Error(), "Merge or close it on GitHub first") {
			t.Fatalf("got %v", err)
		}
		if f.ticket().Stage != "pull-request" || f.watch().Status != "watching" {
			t.Fatal("nothing changes")
		}
	})
	t.Run("closed pull request", func(t *testing.T) {
		f := newPRFixture(t, 5)
		f.open()
		f.start()
		f.edit(func(o *github.Observation) { o.State = "CLOSED" })
		f.poll()
		moved, err := f.store.TransitionAs(tickets.WithActor(f.ctx, "admin/ops"), f.id, "", "")
		if err != nil || moved.Stage != "testing" {
			t.Fatalf("moved: %+v %v", moved, err)
		}
		if f.watch().Status != "abandoned" {
			t.Fatalf("the watch ends: %+v", f.watch())
		}
		if f.ticket().Handoff == nil || f.ticket().Handoff.ToAgent != "tester" {
			t.Fatalf("the next stage's handoff is queued: %+v", f.ticket().Handoff)
		}
	})
}

func TestMergeMovesTheTicketAndHandsOff(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	merged := at(-time.Minute)
	f.edit(func(o *github.Observation) {
		o.State, o.Merged, o.MergedAt, o.MergedBy, o.MergeCommit = "MERGED", true, &merged, "alice", "m000000000000000000000000000000000000000"
	})
	f.poll()
	ticket := f.ticket()
	w := f.watch()
	if ticket.Stage != "testing" || w.Status != "merged" || w.MergeCommit == "" || w.MergedBy != "alice" || w.Warning != "" || w.FinishedAt == nil {
		t.Fatalf("merge: %+v %+v", ticket, w)
	}
	if ticket.Handoff == nil || ticket.Handoff.ToAgent != "tester" || ticket.Handoff.Purpose != "" && ticket.Handoff.Purpose != "stage" {
		t.Fatalf("handoff: %+v", ticket.Handoff)
	}
	verifications, _ := f.store.Verifications(f.ctx, f.id)
	last := verifications[len(verifications)-1]
	if last.Actor != "agency/pull-request" || last.Status != "passed" || last.From != "pull-request" || last.To != "testing" || last.PullRequest == nil {
		t.Fatalf("attempt: %+v", last)
	}
	// Idempotent: another poll changes nothing.
	f.poll()
	if got := f.ticket(); got.Stage != "testing" {
		t.Fatalf("stage: %s", got.Stage)
	}
	if n := len(f.host.observeCalls); n != 1 {
		t.Fatalf("a merged watch is no longer polled: %d calls", n)
	}
	transitions := 0
	vs, _ := f.store.Verifications(f.ctx, f.id)
	for _, v := range vs {
		if v.Actor == "agency/pull-request" {
			transitions++
		}
	}
	if transitions != 1 {
		t.Fatalf("one move only: %d", transitions)
	}
}

func TestMergeByTheAgentRecordsAWarning(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) { o.State, o.Merged, o.MergedBy = "MERGED", true, "bot" })
	f.poll()
	w := f.watch()
	if f.ticket().Stage != "testing" || !strings.Contains(w.Warning, "was merged by the agent's bot account") {
		t.Fatalf("watch: %+v", w)
	}
	verifications, _ := f.store.Verifications(f.ctx, f.id)
	if p := verifications[len(verifications)-1].PullRequest; p == nil || p.Warning == "" {
		t.Fatalf("the transition carries the warning: %+v", verifications[len(verifications)-1])
	}
}

func TestMergeWaitsForARunningTransitionAndNotifiesTheSameAgent(t *testing.T) {
	f := newPRFixture(t, 5)
	// The next stage has the same agent: the stage agent is told to stop.
	c := f.config
	w := c.Spec.Workflows["feature"]
	w.Stages[2].Agent = "developer"
	c.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(f.ctx, c); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.start()
	f.edit(func(o *github.Observation) { o.State, o.Merged, o.MergedBy = "MERGED", true, "alice" })
	f.sql(`INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES ('busy', 1, 'running', '{}', '2026-01-01T00:00:00Z')`)
	f.poll()
	if f.ticket().Stage != "pull-request" || f.watch().Status != "watching" {
		t.Fatalf("a running transition defers the move: %s %s", f.ticket().Stage, f.watch().Status)
	}
	f.sql(`DELETE FROM transition_attempts WHERE id = 'busy'`)
	f.poll()
	if f.ticket().Stage != "testing" || f.watch().Status != "merged" {
		t.Fatalf("the next poll moves the ticket: %s %s", f.ticket().Stage, f.watch().Status)
	}
	ticket := f.ticket()
	if ticket.Handoff == nil || ticket.Handoff.Purpose != "pull_request_merged" || ticket.Handoff.ToAgent != "developer" {
		t.Fatalf("handoff: %+v", ticket.Handoff)
	}
	f.deliver()
	if len(f.rt.messages) != 1 {
		t.Fatalf("messages: %v", f.rt.messages)
	}
	contains(t, f.rt.messages[0], "was MERGED", "Stop working on it", "moved on to stage testing")
}

func TestMergeToDoneNotifiesTheAgent(t *testing.T) {
	f := newPRFixture(t, 5)
	c := f.config
	w := c.Spec.Workflows["feature"]
	w.Stages = w.Stages[:2]
	c.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(f.ctx, c.Normalized()); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.start()
	f.edit(func(o *github.Observation) { o.State, o.Merged, o.MergedBy = "MERGED", true, "alice" })
	f.poll()
	if f.ticket().Stage != "done" {
		t.Fatalf("stage: %s", f.ticket().Stage)
	}
	f.deliver()
	if len(f.rt.messages) != 1 || !strings.Contains(f.rt.messages[0], "The ticket is done") {
		t.Fatalf("messages: %v", f.rt.messages)
	}
}

// An answer or message waiting for the worker must not swallow the merge
// notice: a merged pull request is not revisited.
func TestMergeNotifiesTheAgentWhileAMessageIsPending(t *testing.T) {
	f := newPRFixture(t, 5)
	c := f.config
	w := c.Spec.Workflows["feature"]
	w.Stages = w.Stages[:2]
	c.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(f.ctx, c.Normalized()); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.start()
	if _, err := f.store.SendMessage(f.ctx, f.ticket().ID, tickets.Caller{Role: tickets.RoleAdmin, Subject: "admin/alice"}, "Mind the changelog.", false); err != nil {
		t.Fatal(err)
	}
	f.edit(func(o *github.Observation) { o.State, o.Merged, o.MergedBy = "MERGED", true, "alice" })
	f.poll()
	if f.ticket().Stage != "done" {
		t.Fatalf("stage: %s", f.ticket().Stage)
	}
	f.deliver()
	f.deliver()
	var merged bool
	for _, m := range f.rt.messages {
		merged = merged || strings.Contains(m, "The ticket is done")
	}
	if !merged {
		t.Fatalf("the merge notice was not delivered: %v", f.rt.messages)
	}
}

func TestPullRequestAlreadyMergedWhenTheWatchStarts(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open(func(o *github.Observation) { o.State, o.Merged, o.MergedBy = "MERGED", true, "alice" })
	f.host.found[prBranch][0].State = "MERGED"
	f.start()
	f.poll()
	if f.ticket().Stage != "testing" || f.watch().Status != "merged" {
		t.Fatalf("stage %s, watch %+v", f.ticket().Stage, f.watch())
	}
}

func TestReadiness(t *testing.T) {
	ready := func(t *testing.T, mutate func(*github.Observation), polls int) tickets.PullRequestSummary {
		f := newPRFixture(t, 5)
		f.open()
		f.start()
		f.edit(mutate)
		for range polls {
			f.poll()
		}
		return f.watch()
	}
	if w := ready(t, func(o *github.Observation) {}, 1); !w.Ready {
		t.Fatalf("a green PR is ready: %+v", w)
	}
	for name, mutate := range map[string]func(*github.Observation){
		"draft":             func(o *github.Observation) { o.IsDraft = true },
		"failed check":      func(o *github.Observation) { o.Checks = []github.Check{failedCheck("1")} },
		"pending check":     func(o *github.Observation) { o.Checks = []github.Check{{Name: "unit", Status: "queued"}} },
		"review required":   func(o *github.Observation) { o.ReviewDecision = "REVIEW_REQUIRED" },
		"changes requested": func(o *github.Observation) { o.ReviewDecision = "CHANGES_REQUESTED" },
		"blocked":           func(o *github.Observation) { o.MergeStateStatus = "BLOCKED" },
		"dirty":             func(o *github.Observation) { o.MergeStateStatus = "DIRTY" },
		"unknown mergeable": func(o *github.Observation) { o.MergeStateStatus = "UNKNOWN" },
		"conflict":          func(o *github.Observation) { o.Mergeable = "CONFLICTING" },
		"head moved":        func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead2, prHead2 },
	} {
		if w := ready(t, mutate, 1); w.Ready {
			t.Fatalf("%s: must not be ready: %+v", name, w)
		}
	}
	// No checks: wait one more poll after the head changed.
	noChecks := func(o *github.Observation) { o.Checks = nil }
	if w := ready(t, noChecks, 1); w.Ready {
		t.Fatalf("checks register with a delay: %+v", w)
	}
	if w := ready(t, noChecks, 2); !w.Ready {
		t.Fatalf("no checks reported twice is green: %+v", w)
	}
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.poll()
	ticket := f.ticket()
	if ticket.Status != tickets.StatusAwaitingGate || ticket.StatusReason != "PR #7 is ready to merge" {
		t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
	}
}

func TestWaitingReasonsAndStatus(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*github.Observation)
		status tickets.Status
		reason string
	}{
		{"checks running", func(o *github.Observation) {
			o.Checks = []github.Check{{Name: "unit", Status: "completed", Conclusion: "success"}, {Name: "lint", Status: "in_progress"}}
		}, tickets.StatusAwaitingExternal, "PR #7: waiting for CI (1 of 2 checks finished)"},
		{"waiting for a review", func(o *github.Observation) { o.ReviewDecision, o.ReviewRequests = "REVIEW_REQUIRED", []string{"alice"} }, tickets.StatusAwaitingExternal, "PR #7: waiting for review from alice"},
		{"disputed thread", func(o *github.Observation) {
			o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-2*time.Hour)), comment("c2", "bot", "No, because", at(-time.Hour)))}
			o.ReviewDecision = "REVIEW_REQUIRED"
		}, tickets.StatusAwaitingExternal, "PR #7: waiting for alice to answer T1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newPRFixture(t, 5)
			f.open()
			f.start()
			if c.name == "disputed thread" {
				// The thread was open once and answered by the agent.
				f.edit(func(o *github.Observation) {
					o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-2*time.Hour)))}
				})
				f.poll()
				f.deliver()
			}
			f.edit(c.mutate)
			if c.name == "disputed thread" {
				if result, err := f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" {
					t.Fatalf("%+v %v", result, err)
				}
			}
			f.poll()
			ticket := f.ticket()
			if ticket.Status != c.status || ticket.StatusReason != c.reason {
				t.Fatalf("got %s %q, want %s %q", ticket.Status, ticket.StatusReason, c.status, c.reason)
			}
		})
	}
}

func TestPollFailuresBackOffAndRecover(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.host.batchErr = errors.New("gh: HTTP 401: Bad credentials")
	f.poll()
	w := f.watch()
	if w.PollError != "gh: HTTP 401: Bad credentials" || w.Status != "watching" {
		t.Fatalf("watch: %+v", w)
	}
	calls := len(f.host.observeCalls)
	// The failure backs the watch off: the next poll skips it.
	f.poll()
	if len(f.host.observeCalls) != calls {
		t.Fatal("a failing watch must back off")
	}
	for i := 0; i < tickets.PullRequestPollFailureLimit-1; i++ {
		f.sql(`UPDATE pull_requests SET next_poll_at = NULL`)
		f.poll()
	}
	w = f.watch()
	ticket := f.ticket()
	if w.Status != "failed" || ticket.Status != tickets.StatusFailed || ticket.StatusReason != "PR #7: gh: HTTP 401: Bad credentials" {
		t.Fatalf("after five failures: %+v %s %q", w, ticket.Status, ticket.StatusReason)
	}
	// Polling continues and the status recovers on the next successful observation.
	f.host.batchErr = nil
	f.sql(`UPDATE pull_requests SET next_poll_at = NULL`)
	f.poll()
	if w = f.watch(); w.Status != "watching" || w.PollError != "" {
		t.Fatalf("recovered: %+v", w)
	}
}

func TestPollFailureOfOnePullRequestOnly(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.host.errs[7] = errors.New("gh: example/project#7: Could not resolve to a PullRequest")
	f.poll()
	if w := f.watch(); !strings.Contains(w.PollError, "Could not resolve") {
		t.Fatalf("watch: %+v", w)
	}
}

func TestRateLimitDelaysThePoll(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.host.batchErr = &github.RateLimitError{Message: "gh: API rate limit exceeded", Reset: time.Now().Add(10 * time.Minute)}
	f.poll()
	calls := len(f.host.observeCalls)
	f.poll()
	if len(f.host.observeCalls) != calls {
		t.Fatal("the poll waits for the reset")
	}
}

func TestOnePollObservesAllWatchesTogether(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.poll()
	if len(f.host.observeCalls) != 1 || len(f.host.observeCalls[0]) != 1 || f.host.observeCalls[0][0].Number != 7 || f.host.observeCalls[0][0].Owner != "example" {
		t.Fatalf("calls: %+v", f.host.observeCalls)
	}
}

func TestRoundsAreNotOpenedWhileAHandoffIsPending(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.sql(`INSERT INTO agent_handoffs (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, status, next_attempt_at, created_at)
 VALUES ('h1', 1, 'developer', 'tester', 'pull-request', 'x', 'y', '{}', 'pending', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
	f.poll()
	if w := f.watch(); w.RoundOpen || w.Round != 0 {
		t.Fatalf("a pending handoff delays the round: %+v", w)
	}
	f.sql(`UPDATE agent_handoffs SET status = 'sent'`)
	f.poll()
	if w := f.watch(); !w.RoundOpen || w.Round != 1 {
		t.Fatalf("the round opens once the handoff is done: %+v", w)
	}
}

func TestRoundWakeupsSurviveWorkflowChangesAndRestarts(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	// A changed pullRequest block applies to the existing watch.
	c := f.config
	w := c.Spec.Workflows["feature"]
	w.Stages[1].PullRequest = &workflow.PullRequest{MaxRounds: 9}
	c.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(f.ctx, c); err != nil {
		t.Fatal(err)
	}
	if got := f.watch(); got.MaxRounds != 9 || !got.RoundOpen {
		t.Fatalf("watch: %+v", got)
	}
	// A restart keeps the open round and its pending wake-up.
	f.store.Close()
	reopened, err := tickets.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	f.store = reopened
	f.store.UseGitInspector(f.git)
	f.store.UsePullRequestHost(f.host)
	f.deliver()
	if len(f.rt.messages) != 1 {
		t.Fatalf("the wake-up is delivered after the workflow changed and the server restarted: %v", f.rt.messages)
	}
	if !f.watch().RoundOpen {
		t.Fatal("the round persists")
	}
}

func TestStatusWhileTheRoundIsInProgressDefersToTheAgentState(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	f.deliver()
	ticket, err := f.store.Get(f.ctx, f.id)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	observe := func(state agentstate.State, since time.Time) tickets.AgentObserver {
		return func(string) (agentstate.Observation, bool) {
			return agentstate.Observation{AgentID: "developer-session", State: state, Since: since, ObservedAt: now}, true
		}
	}
	ticket.ApplyStatus(observe(agentstate.Running, now), now)
	if ticket.Status != tickets.StatusWorking || !strings.Contains(ticket.StatusReason, "PR #7 round 1/5: the developer agent is handling 1 thread") {
		t.Fatalf("working: %s %q", ticket.Status, ticket.StatusReason)
	}
	ticket.ApplyStatus(observe(agentstate.Error, now), now)
	if ticket.Status != tickets.StatusFailed {
		t.Fatalf("the agent's own state takes precedence: %s %q", ticket.Status, ticket.StatusReason)
	}
	ticket.ApplyStatus(observe(agentstate.Idle, now.Add(-time.Hour)), now)
	if ticket.Status != tickets.StatusAwaitingInput {
		t.Fatalf("an idle agent that did not answer: %s %q", ticket.Status, ticket.StatusReason)
	}
}

func TestArchiveAndDeleteEndTheWatch(t *testing.T) {
	f := newPRFixture(t, 5)
	f.open()
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	if _, err := f.store.Archive(f.ctx, f.id, true); err != nil {
		t.Fatal(err)
	}
	if w := f.watch(); w.Status != "abandoned" || w.RoundOpen {
		t.Fatalf("archiving ends the watch: %+v", w)
	}
	calls := len(f.host.observeCalls)
	f.poll()
	if len(f.host.observeCalls) != calls {
		t.Fatal("an archived ticket is not polled")
	}
	if err := f.store.Delete(f.ctx, f.id); err != nil {
		t.Fatal(err)
	}
	f.sql(`SELECT 1`)
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"pull_requests", "pull_request_rounds", "pull_request_items"} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: %d %v", table, n, err)
		}
	}
}

func TestShowRemainsInTheStageAndYieldsWhileWaiting(t *testing.T) {
	f := newPRFixture(t, 5)
	// Before the PR exists the agent gets the pull request guidance.
	ticket := f.ticket()
	contains(t, ticket.Prompt, "gh pr create --base main", "Never merge, close or re-target the PR", "agency ticket pr escalate")
	if ticket.NextAction == "yield" {
		t.Fatal("the agent must open the PR")
	}
	f.open()
	f.start()
	ticket = f.ticket()
	if ticket.NextAction != "yield" || ticket.Prompt != "" || len(ticket.NextStages) != 0 {
		t.Fatalf("while no round is open the agent yields: %+v", ticket)
	}
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
	})
	f.poll()
	f.deliver()
	ticket = f.ticket()
	if ticket.NextAction == "yield" || ticket.PullRequest == nil || !ticket.PullRequest.RoundOpen || len(ticket.PullRequest.Items) != 1 {
		t.Fatalf("during a round the agent works: %+v", ticket)
	}
}
