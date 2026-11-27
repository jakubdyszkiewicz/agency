package tickets_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"agency/internal/github"
	"agency/internal/tickets"
	"agency/internal/verification"
	"agency/internal/workflow"
)

const prBaseHead = "b111111111111111111111111111111111111111"

// upToDateRunner records and answers the checks Agency runs after an update.
type upToDateRunner struct {
	mu     sync.Mutex
	calls  [][]workflow.Check
	fail   map[string]bool
	block  chan struct{}
	called chan struct{}
}

func (r *upToDateRunner) run(_ context.Context, _, _, _ string, checks []workflow.Check) (string, []verification.CheckResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, checks)
	r.mu.Unlock()
	if r.called != nil {
		r.called <- struct{}{}
	}
	if r.block != nil {
		<-r.block
	}
	var results []verification.CheckResult
	for _, c := range checks {
		status := "passed"
		if r.fail[c.Name] {
			status = "failed"
		}
		results = append(results, verification.CheckResult{Name: c.Name, Kind: c.Kind, Status: status, Command: c.Command.Run})
		if status != "passed" {
			return "/workspace", results, errors.New("check " + c.Name + " failed")
		}
	}
	return "/workspace", results, nil
}

func (r *upToDateRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func upToDateConfig(t *testing.T, on bool, withChecks bool) workflow.Config {
	c := prDefinition(t, 5)
	w := c.Spec.Workflows["feature"]
	w.Stages[1].PullRequest.RequireUpToDate = on
	if withChecks {
		w.Stages[0].Verification = workflow.Verification{Execution: "worker-workspace", Checks: []workflow.Check{
			{Name: "unit-tests", Kind: "command", Command: &workflow.Command{Run: "go test ./..."}}}}
	}
	c.Spec.Workflows["feature"] = w
	return c.Normalized()
}

func newUpToDateFixture(t *testing.T, on, withChecks bool) (*prFixture, *upToDateRunner) {
	t.Helper()
	runner := &upToDateRunner{fail: map[string]bool{}}
	f := newPRFixtureWith(t, upToDateConfig(t, on, withChecks), runner.run)
	// Entering the pull request stage already ran the implement stage's checks.
	runner.calls = nil
	f.open()
	return f, runner
}

// compared reports the comparison GitHub gives for the PR's current head.
func compared(behindBy int) func(*github.Observation) {
	return func(o *github.Observation) {
		o.Comparison = &github.Comparison{BaseOID: prBaseHead, HeadOID: o.HeadOID, Status: "DIVERGED", AheadBy: 1, BehindBy: behindBy}
	}
}

func TestRequireUpToDateOffKeepsTodaysBehavior(t *testing.T) {
	f, _ := newUpToDateFixture(t, false, true)
	f.start()
	f.edit(compared(3))
	f.poll()
	w := f.watch()
	if !w.Ready || len(w.Conditions) != 0 || w.RoundOpen || w.RequireUpToDate || w.BehindBy != nil || w.BaseHead != "" {
		t.Fatalf("a branch behind without GitHub's BEHIND is ready when the setting is off: %+v", w)
	}
	for _, call := range f.host.observeCalls {
		for _, ref := range call {
			if ref.CompareHead != "" {
				t.Fatalf("no comparison is asked for: %+v", ref)
			}
		}
	}
	f.edit(func(o *github.Observation) { o.MergeStateStatus = "BEHIND" })
	f.poll()
	if w := f.watch(); !w.RoundOpen || len(w.Conditions) != 1 || w.Conditions[0] != "behind" {
		t.Fatalf("GitHub's BEHIND still opens a round: %+v", w)
	}
	f.deliver()
	contains(t, f.rt.messages[0], "the branch is behind main: it must contain main's latest commit")
	if strings.Contains(f.rt.messages[0], "branch protection") || strings.Contains(f.rt.messages[0], "Agency runs the") {
		t.Fatalf("message: %s", f.rt.messages[0])
	}
}

func TestRequireUpToDateAsksForTheComparison(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, true)
	f.start()
	f.poll()
	last := f.host.observeCalls[len(f.host.observeCalls)-1]
	if len(last) != 1 || last[0].CompareHead != prBranch {
		t.Fatalf("refs: %+v", last)
	}
}

func TestBehindBranchIsNotReadyAndWakesTheAgentOnceOtherwiseReady(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, true)
	f.start()
	f.edit(compared(0))
	f.poll()
	if w := f.watch(); !w.Ready || w.BehindBy == nil || *w.BehindBy != 0 || w.BaseHead != prBaseHead || !w.RequireUpToDate {
		t.Fatalf("up to date: %+v", w)
	}
	f.edit(compared(2))
	f.poll()
	w := f.watch()
	if w.Ready || !w.RoundOpen || w.Round != 1 || len(w.Conditions) != 1 || w.Conditions[0] != "behind" || w.BehindBy == nil || *w.BehindBy != 2 {
		t.Fatalf("a behind branch is not ready and opens a round: %+v", w)
	}
	ticket := f.ticket()
	if ticket.Status == tickets.StatusAwaitingGate {
		t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
	}
	f.deliver()
	contains(t, f.rt.messages[0], "it must contain main's latest commit", "After you merge main, Agency runs the implement stage's checks on your HEAD", "unit-tests (`go test ./...`)", "agency ticket pr escalate")
	ticket = f.ticket()
	contains(t, ticket.StatusReason, "round 1/5", "the developer agent is updating the branch with main")
	// Another poll does not open a second round.
	f.poll()
	if got := f.watch(); got.Round != 1 {
		t.Fatalf("round: %+v", got)
	}
	contains(t, f.ticket().Prompt, "requires the branch to contain the current base branch", "runs the implement stage's checks on the result")
}

func TestBehindBranchWaitsWhileOtherwiseNotReady(t *testing.T) {
	for name, mutate := range map[string]func(*github.Observation){
		"ci pending":      func(o *github.Observation) { o.Checks = []github.Check{{Name: "unit", Status: "in_progress"}} },
		"review required": func(o *github.Observation) { o.ReviewDecision = "REVIEW_REQUIRED" },
		"draft":           func(o *github.Observation) { o.IsDraft = true },
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := newUpToDateFixture(t, true, true)
			f.start()
			f.edit(func(o *github.Observation) { mutate(o); compared(4)(o) })
			f.poll()
			w := f.watch()
			if w.Ready || w.RoundOpen || len(w.Conditions) != 0 {
				t.Fatalf("a PR that is not otherwise ready is not woken for a moved base: %+v", w)
			}
			if f.ticket().Status != tickets.StatusAwaitingExternal {
				t.Fatalf("status: %s %q", f.ticket().Status, f.ticket().StatusReason)
			}
		})
	}
}

func TestBehindIsFoldedIntoARoundThatOpensAnyway(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, true)
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename this", at(-time.Hour)))}
		compared(1)(o)
	})
	f.poll()
	w := f.watch()
	if !w.RoundOpen || len(w.Conditions) != 1 || w.Conditions[0] != "behind" || len(f.detail().Rounds[0].Items) != 1 {
		t.Fatalf("the round carries behind next to the thread: %+v", w)
	}
}

func TestConflictSuppressesComparedBehind(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, true)
	f.start()
	f.edit(func(o *github.Observation) { o.Mergeable, o.MergeStateStatus = "CONFLICTING", "DIRTY"; compared(5)(o) })
	f.poll()
	if w := f.watch(); len(w.Conditions) != 1 || w.Conditions[0] != "conflict" {
		t.Fatalf("conditions: %+v", w.Conditions)
	}
}

func TestGitHubAndComparedBehindGiveOneCondition(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, true)
	f.start()
	f.edit(func(o *github.Observation) { o.MergeStateStatus = "BEHIND"; compared(2)(o) })
	f.poll()
	f.deliver()
	if w := f.watch(); len(w.Conditions) != 1 || w.Conditions[0] != "behind" || w.Round != 1 {
		t.Fatalf("conditions: %+v", w)
	}
	if len(f.rt.messages) != 1 || strings.Count(f.rt.messages[0], "the branch is behind main") != 1 {
		t.Fatalf("one wake-up with one behind: %v", f.rt.messages)
	}
}

func TestUnknownComparisonIsNeverReadyAndOpensNoRound(t *testing.T) {
	for name, mutate := range map[string]func(*github.Observation){
		"absent":   func(o *github.Observation) { o.Comparison = nil },
		"stale":    func(o *github.Observation) { compared(0)(o); o.Comparison.HeadOID = prHead3 },
		"no base":  func(o *github.Observation) { o.Comparison = &github.Comparison{HeadOID: o.HeadOID} },
		"no ahead": func(o *github.Observation) { o.Comparison = &github.Comparison{BaseOID: prBaseHead} },
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := newUpToDateFixture(t, true, true)
			f.start()
			f.edit(mutate)
			f.poll()
			f.poll()
			w := f.watch()
			if w.Ready || w.RoundOpen || len(w.Conditions) != 0 || w.BehindBy != nil {
				t.Fatalf("unknown comparison: %+v", w)
			}
			ticket := f.ticket()
			if ticket.Status != tickets.StatusAwaitingExternal || ticket.StatusReason != "PR #7: waiting for GitHub to compare the branch with main" {
				t.Fatalf("status: %s %q", ticket.Status, ticket.StatusReason)
			}
			f.edit(compared(0))
			f.poll()
			if !f.watch().Ready {
				t.Fatalf("an up to date comparison makes it ready again: %+v", f.watch())
			}
		})
	}
}

func TestTurningTheSettingOffMakesAComparedBehindPullRequestReady(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, true)
	f.start()
	f.edit(compared(1))
	// Not woken: make the PR wait for review while it is behind, then drop the setting.
	f.edit(func(o *github.Observation) { o.ReviewDecision = "REVIEW_REQUIRED" })
	f.poll()
	if f.watch().Ready || f.watch().RoundOpen {
		t.Fatalf("watch: %+v", f.watch())
	}
	f.edit(func(o *github.Observation) { o.ReviewDecision = "APPROVED" })
	off := upToDateConfig(t, false, true)
	if _, err := f.store.Apply(f.ctx, off); err != nil {
		t.Fatal(err)
	}
	f.poll()
	if w := f.watch(); !w.Ready || w.RoundOpen || w.RequireUpToDate {
		t.Fatalf("with the setting off the PR is ready as before: %+v", w)
	}
}

func TestBehindRoundWaitsWhileAHandoffIsPending(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, true)
	f.start()
	f.edit(func(o *github.Observation) {
		o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "x", at(-time.Hour)))}
	})
	f.poll() // round 1 for the thread, handoff pending
	f.edit(compared(1))
	f.poll()
	if w := f.watch(); w.Round != 1 {
		t.Fatalf("no round opens while one is open: %+v", w)
	}
}

func TestBehindEscalatesWhenTheRoundsAreUsed(t *testing.T) {
	c := upToDateConfig(t, true, false)
	w := c.Spec.Workflows["feature"]
	w.Stages[1].PullRequest.MaxRounds = 1
	c.Spec.Workflows["feature"] = w
	f := newPRFixtureWith(t, c.Normalized(), nil)
	f.open()
	f.start()
	f.edit(compared(1))
	f.poll()
	f.deliver()
	f.git.snap.Head = prHead2
	f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead2, prHead2; compared(0)(o) })
	if _, err := f.agentRequest(); err == nil {
		t.Fatal("expected the submission to wait for the pull request")
	}
	f.edit(compared(2))
	f.poll()
	if got := f.watch(); got.Status != tickets.PREscalated || !strings.Contains(got.Escalation, "all 1 rounds used") {
		t.Fatalf("watch: %+v", got)
	}
}

// openUpdateRound opens a round for a branch one commit behind its base.
func openUpdateRound(t *testing.T, f *prFixture) {
	t.Helper()
	f.start()
	f.edit(compared(1))
	f.poll()
	f.deliver()
	if !f.watch().RoundOpen {
		t.Fatal("the update round must be open")
	}
}

// merged is what the agent did: it merged the base and pushed a new head.
func merged(f *prFixture, behindBy int) {
	f.git.snap.Head = prHead2
	f.edit(func(o *github.Observation) { o.HeadOID, o.ChecksHead = prHead2, prHead2; compared(behindBy)(o) })
}

func TestSubmissionNeedsTheMergedBase(t *testing.T) {
	t.Run("new head still behind", func(t *testing.T) {
		f, runner := newUpToDateFixture(t, true, true)
		openUpdateRound(t, f)
		merged(f, 2)
		result, err := f.agentRequest()
		if err == nil || result.Status != "failed" {
			t.Fatalf("%+v %v", result, err)
		}
		contains(t, result.Error, "The branch is still 2 commits behind main", "head a22222222222", "main b11111111111", "do not rebase or force-push", "the round stays open")
		if runner.count() != 0 || !f.watch().RoundOpen {
			t.Fatalf("no checks run and the round stays open: %d %+v", runner.count(), f.watch())
		}
	})
	t.Run("comparison unknown", func(t *testing.T) {
		f, runner := newUpToDateFixture(t, true, true)
		openUpdateRound(t, f)
		merged(f, 0)
		f.edit(func(o *github.Observation) { o.Comparison = nil })
		result, err := f.agentRequest()
		if err == nil || result.Status != "failed" {
			t.Fatalf("%+v %v", result, err)
		}
		contains(t, result.Error, "GitHub has not compared a22222222222 with main yet", "Request the transition again in a minute")
		if runner.count() != 0 || !f.watch().RoundOpen {
			t.Fatalf("round: %+v", f.watch())
		}
		f.edit(compared(0))
		result, err = f.agentRequest()
		if err == nil || result.Status != "waiting_for_pull_request" || runner.count() != 1 {
			t.Fatalf("resubmitting once compared succeeds: %+v %v %d", result, err, runner.count())
		}
	})
	t.Run("no new head", func(t *testing.T) {
		f, runner := newUpToDateFixture(t, true, true)
		openUpdateRound(t, f)
		result, err := f.agentRequest()
		if err == nil || result.Status != "failed" {
			t.Fatalf("%+v %v", result, err)
		}
		contains(t, result.Error, "behind its base branch", "it must contain main's latest commit", "needs a new commit")
		if strings.Contains(result.Error, "branch protection") || runner.count() != 0 {
			t.Fatalf("error: %s", result.Error)
		}
	})
	t.Run("setting off accepts a new head without a comparison or checks", func(t *testing.T) {
		f, runner := newUpToDateFixture(t, false, true)
		f.start()
		f.edit(func(o *github.Observation) { o.MergeStateStatus = "BEHIND" })
		f.poll()
		f.deliver()
		merged(f, 3)
		f.edit(func(o *github.Observation) { o.MergeStateStatus = "CLEAN"; o.Comparison = nil })
		result, err := f.agentRequest()
		if err == nil || result.Status != "waiting_for_pull_request" || runner.count() != 0 || len(result.Checks) != 0 {
			t.Fatalf("%+v %v", result, err)
		}
	})
}

func TestUpdateRoundRunsThePreviousStageChecks(t *testing.T) {
	f, runner := newUpToDateFixture(t, true, true)
	openUpdateRound(t, f)
	merged(f, 0)
	result, err := f.agentRequest()
	if err == nil || result.Status != "waiting_for_pull_request" {
		t.Fatalf("%+v %v", result, err)
	}
	if runner.count() != 1 || runner.calls[0][0].Name != "unit-tests" {
		t.Fatalf("checks: %+v", runner.calls)
	}
	if len(result.Checks) != 1 || result.Checks[0].Status != "passed" || result.Commit != prHead2 || result.Definition.Execution != "worker-workspace" || len(result.Definition.Checks) != 1 {
		t.Fatalf("the attempt records the checks: %+v", result)
	}
	if w := f.watch(); w.RoundOpen || !w.Ready {
		t.Fatalf("the round is closed and the PR ready again: %+v", w)
	}
	latest := f.ticket().Verification
	if latest == nil || latest.Status != waitingForPullRequest || len(latest.Checks) != 1 {
		t.Fatalf("verification: %+v", latest)
	}
}

const waitingForPullRequest = "waiting_for_pull_request"

func TestFailedUpdateChecksKeepTheRoundOpen(t *testing.T) {
	f, runner := newUpToDateFixture(t, true, true)
	runner.fail["unit-tests"] = true
	openUpdateRound(t, f)
	merged(f, 0)
	result, err := f.agentRequest()
	if err == nil || result.Status != "failed" {
		t.Fatalf("%+v %v", result, err)
	}
	contains(t, result.Error, "implement stage's checks failed on a22222222222 after the merge of main: unit-tests", "the round stays open", "escalate")
	if len(result.Checks) != 1 || result.Checks[0].Status != "failed" || !f.watch().RoundOpen {
		t.Fatalf("round: %+v %+v", result, f.watch())
	}
	runner.fail["unit-tests"] = false
	if result, err = f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" || f.watch().RoundOpen {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestUpdateChecksOnlyRunWhenTheyApply(t *testing.T) {
	t.Run("no checks in the previous stage", func(t *testing.T) {
		f, runner := newUpToDateFixture(t, true, false)
		openUpdateRound(t, f)
		f.deliver()
		if strings.Contains(f.rt.messages[0], "Agency runs the") {
			t.Fatalf("message: %s", f.rt.messages[0])
		}
		merged(f, 0)
		if result, err := f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" || runner.count() != 0 {
			t.Fatalf("%+v %v", result, err)
		}
	})
	t.Run("a round without behind or conflict", func(t *testing.T) {
		f, runner := newUpToDateFixture(t, true, true)
		f.start()
		f.edit(func(o *github.Observation) {
			o.Threads = []github.Thread{threadOf("TH1", comment("c1", "alice", "Rename", at(-time.Hour)))}
			compared(0)(o)
		})
		f.poll()
		f.deliver()
		merged(f, 0)
		f.edit(func(o *github.Observation) {
			o.Threads[0].Comments = append(o.Threads[0].Comments, comment("c9", "bot", "Fixed in a222", at(time.Hour)))
		})
		if result, err := f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" || runner.count() != 0 {
			t.Fatalf("%+v %v", result, err)
		}
	})
	t.Run("a conflict round", func(t *testing.T) {
		f, runner := newUpToDateFixture(t, true, true)
		f.start()
		f.edit(func(o *github.Observation) { o.Mergeable, o.MergeStateStatus = "CONFLICTING", "DIRTY" })
		f.poll()
		f.deliver()
		contains(t, f.rt.messages[0], "Agency runs the implement stage's checks")
		merged(f, 0)
		f.edit(func(o *github.Observation) { o.Mergeable, o.MergeStateStatus = "MERGEABLE", "CLEAN" })
		if result, err := f.agentRequest(); err == nil || result.Status != "waiting_for_pull_request" || runner.count() != 1 {
			t.Fatalf("%+v %v", result, err)
		}
	})
}

func TestHeadChangingDuringTheUpdateChecksFailsTheAttempt(t *testing.T) {
	f, runner := newUpToDateFixture(t, true, true)
	openUpdateRound(t, f)
	merged(f, 0)
	runner.block = make(chan struct{})
	runner.called = make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { _, err := f.agentRequest(); done <- err }()
	<-runner.called
	f.git.snap.Head = prHead3
	close(runner.block)
	err := <-done
	var failure *tickets.VerificationFailure
	if !errors.As(err, &failure) || failure.Result.Status != "failed" || !strings.Contains(failure.Result.Error, "HEAD changed while Agency ran the checks") {
		t.Fatalf("%+v", err)
	}
	if !f.watch().RoundOpen {
		t.Fatal("the round stays open")
	}
}

func TestUpdateSubmissionRunsDetachedFromTheRequest(t *testing.T) {
	f, runner := newUpToDateFixture(t, true, true)
	openUpdateRound(t, f)
	merged(f, 0)
	runner.block = make(chan struct{})
	runner.called = make(chan struct{}, 2)
	ctx, cancel := context.WithCancel(f.ctx)
	first := make(chan error, 1)
	go func() {
		_, err := f.store.TransitionAs(ctx, f.id, "", "developer-session")
		first <- err
	}()
	<-runner.called
	// Other requests are told that a verification is running.
	if _, err := f.store.TransitionAs(f.ctx, f.id, "", "someone-else"); err == nil || !strings.Contains(err.Error(), "already running") && !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("other requests wait: %v", err)
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("the canceled request returns: %v", err)
	}
	// The same session attaches to the running attempt.
	attached := make(chan error, 1)
	go func() {
		_, err := f.store.TransitionAs(f.ctx, f.id, "", "developer-session")
		attached <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(runner.block)
	err := <-attached
	var failure *tickets.VerificationFailure
	if !errors.As(err, &failure) || failure.Result.Status != "waiting_for_pull_request" {
		t.Fatalf("the attempt finished: %v", err)
	}
	if runner.count() != 1 || f.watch().RoundOpen {
		t.Fatalf("checks ran once and the round is closed: %d %+v", runner.count(), f.watch())
	}
}

func TestSubmissionWithoutChecksIsNotDetached(t *testing.T) {
	f, _ := newUpToDateFixture(t, true, false)
	openUpdateRound(t, f)
	merged(f, 0)
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	_, err := f.store.TransitionAs(ctx, f.id, "", "developer-session")
	var failure *tickets.VerificationFailure
	if err == nil || (errors.As(err, &failure) && failure.Result.Status == "waiting_for_pull_request") {
		t.Fatalf("a canceled request fails a synchronous submission: %v", err)
	}
}
