package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/github"
	"agency/internal/tracing"
	"agency/internal/verification"
	"agency/internal/workflow"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type actorKey struct{}

// WithActor records who asks for an admin operation, for the history.
func WithActor(ctx context.Context, subject string) context.Context {
	return context.WithValue(ctx, actorKey{}, subject)
}

func actorOf(ctx context.Context) string {
	if s, _ := ctx.Value(actorKey{}).(string); s != "" {
		return s
	}
	return "admin"
}

const waitingForPullRequest = "waiting_for_pull_request"

func newPullRequestResult(t Ticket, target string, config workflow.Config) VerificationResult {
	return VerificationResult{ID: rand.Text(), TicketID: t.ID, From: t.Stage, To: target, Status: waitingForPullRequest, WorkflowDigest: configDigest(config),
		Agent: t.Agent, Checks: []verification.CheckResult{}, StartedAt: time.Now().UTC()}
}

func saveAttempt(ctx context.Context, db dbq, r VerificationResult, update bool) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if update {
		_, err = db.ExecContext(ctx, `UPDATE transition_attempts SET status = ?, result = ? WHERE id = ? AND status = 'running'`, r.Status, string(data), r.ID)
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES (?, ?, ?, ?, ?)`, r.ID, r.TicketID, r.Status, string(data), timeText(r.StartedAt))
	return err
}

func watchSummary(ctx context.Context, db dbq, t Ticket, c workflow.Config, w *prRow) (*PullRequestSummary, error) {
	items, err := loadItems(ctx, db, w.ID)
	if err != nil {
		return nil, err
	}
	rounds, err := loadRounds(ctx, db, w.ID)
	if err != nil {
		return nil, err
	}
	s := w.summary(c, t, items, rounds)
	return &s, nil
}

// pullRequestTransition handles a transition request in a pull request stage.
// An agent starts the watch or submits a round; an admin moves the ticket on
// when no PR is open. Only Agency moves the ticket on a merge.
func (s *Store) pullRequestTransition(ctx context.Context, tx *sql.Tx, t Ticket, config workflow.Config, target, actor, session string) (Ticket, error) {
	byAgent := actor != ""
	w, err := activeWatch(ctx, tx, t.ID)
	if err != nil {
		return Ticket{}, err
	}
	if w != nil {
		current, err := watchCurrent(ctx, tx, t, config, w)
		if err != nil {
			return Ticket{}, err
		}
		if !current {
			if err := abandonWatch(ctx, tx, w, "The ticket left the pull request stage"); err != nil {
				return Ticket{}, err
			}
			w = nil
		}
	}
	if !byAgent {
		return s.adminMoveOn(ctx, tx, t, config, target, w)
	}
	stageAgent := assignedAgentName(t, config)
	if t.Agent == nil || t.Agent.Name != stageAgent {
		return Ticket{}, fmt.Errorf("%w: this stage is assigned to the %s agent; end your turn", ErrAgentConflict, stageAgent)
	}
	result := newPullRequestResult(t, target, config)
	quick := func(message string) (Ticket, error) {
		result.Error = message
		if w != nil {
			if result.PullRequest, err = watchSummary(ctx, tx, t, config, w); err != nil {
				return Ticket{}, err
			}
		}
		now := time.Now().UTC()
		result.FinishedAt = &now
		if err := saveAttempt(ctx, tx, result, false); err != nil {
			return Ticket{}, err
		}
		// The agent yields: its turn ends and the ticket waits for the PR's human review.
		traceHumanWait(ctx, tx, t.ID, actor, turnEndWaitingForPullRequest, waitForPullRequest, pullRequestWaitAttrs(w)...)
		if err := s.commit(ctx, tx); err != nil {
			return Ticket{}, err
		}
		return Ticket{}, &VerificationFailure{Result: result}
	}
	switch {
	case w == nil:
		return s.startWatch(ctx, tx, t, config, result)
	case w.Status == PRClosed:
		return quick(fmt.Sprintf("PR #%d was closed without merging. A human decides what happens next; Agency does not wake you. End your turn now.", w.Number))
	case !w.RoundOpen:
		return quick(fmt.Sprintf("No round is open for PR #%d, so there is nothing to submit. Agency wakes you when the PR needs you. End your turn now; do not poll GitHub.", w.Number))
	case w.Status == PREscalated:
		// An escalated round skips the submission checks.
		now := timeText(time.Now().UTC())
		if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET round_open = 0 WHERE id = ?`, w.ID); err != nil {
			return Ticket{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pull_request_rounds SET submitted_at = ? WHERE pull_request_id = ? AND number = ?`, now, w.ID, w.Round); err != nil {
			return Ticket{}, err
		}
		w.RoundOpen = false
		return quick(fmt.Sprintf("PR #%d is escalated: an admin was asked to act. End your turn now; Agency wakes you if the admin resumes it.", w.Number))
	}
	return s.submitRound(ctx, tx, t, config, result, w, actor, session)
}

// adminMoveOn moves the ticket to the next stage without a merge, only when no
// PR is open, so that a moved-on ticket never leaves a PR Agency stopped watching.
func (s *Store) adminMoveOn(ctx context.Context, tx *sql.Tx, t Ticket, config workflow.Config, target string, w *prRow) (Ticket, error) {
	if !slices.ContainsFunc(config.Spec.Workflows[t.Workflow].Transitions, func(e workflow.Transition) bool { return e.From == t.Stage && e.To == target }) {
		return Ticket{}, invalid("transition from %s to %s is not the next stage", t.Stage, target)
	}
	if w != nil && w.Status != PRClosed {
		return Ticket{}, conflict("PR #%d is still open. Merge or close it on GitHub first: Agency moves the ticket when it sees the merge, and an admin can move it on once the PR is closed", w.Number)
	}
	var summary *PullRequestSummary
	if w != nil {
		if err := abandonWatch(ctx, tx, w, "The ticket was moved on by "+actorOf(ctx)); err != nil {
			return Ticket{}, err
		}
		w.Status = PRAbandoned
		var err error
		if summary, err = watchSummary(ctx, tx, t, config, w); err != nil {
			return Ticket{}, err
		}
	}
	// A queued or failed round-0 reminder would hold the next stage's handoff
	// back (both count as the ticket's active handoff).
	if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = 'The ticket was moved on' WHERE ticket_id = ? AND purpose = ? AND status IN ('pending', 'failed')`, t.ID, purposePullRequestOpen); err != nil {
		return Ticket{}, err
	}
	if err := s.moveTicket(ctx, tx, t, config, target, actorOf(ctx), summary, nil); err != nil {
		return Ticket{}, err
	}
	t, err := readTicket(ctx, tx, t.ID)
	if err != nil {
		return Ticket{}, err
	}
	t.PreviousStage = ""
	for _, e := range config.Spec.Workflows[t.Workflow].Transitions {
		if e.To == t.Stage {
			t.PreviousStage = e.From
		}
	}
	addGuidance(&t, config)
	if err := loadExecution(ctx, tx, &t); err != nil {
		return Ticket{}, err
	}
	return t, s.commit(ctx, tx)
}

// beginPullRequestAttempt reserves the ticket like a verification does, so that
// transitions, archiving and applying the project wait while Agency inspects Git
// and GitHub without holding a database transaction.
func beginPullRequestAttempt(ctx context.Context, tx *sql.Tx, r VerificationResult) error {
	r.Status = "running"
	if err := saveAttempt(ctx, tx, r, false); err != nil {
		return err
	}
	return tx.Commit()
}

// finishPullRequestAttempt records the result and, when the ticket is
// unchanged, applies the plan in the same transaction.
func (s *Store) finishPullRequestAttempt(ctx context.Context, t Ticket, result VerificationResult, apply func(ctx context.Context, tx *sql.Tx, current Ticket) (*PullRequestSummary, error)) error {
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	finishCtx = s.spanScope(finishCtx)
	tx, err := s.db.BeginTx(finishCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := readTicket(finishCtx, tx, t.ID)
	if err != nil {
		return err
	}
	switch {
	case ctx.Err() != nil:
		result.Status, result.Error = "failed", ctx.Err().Error()
	case current.Stage != t.Stage || !current.UpdatedAt.Equal(t.UpdatedAt) || !reflect.DeepEqual(current.Agent, t.Agent) || current.ArchivedAt != nil:
		result.Status, result.Error = "failed", "ticket or worker association changed during the check; request the transition again"
	case apply != nil:
		if _, err := tx.ExecContext(finishCtx, `SAVEPOINT pull_request_plan`); err != nil {
			return err
		}
		summary, err := apply(finishCtx, tx, current)
		if err != nil {
			if _, rollbackErr := tx.ExecContext(finishCtx, `ROLLBACK TO pull_request_plan`); rollbackErr != nil {
				return rollbackErr
			}
			result.Status, result.Error = "failed", "could not record the pull request: "+err.Error()
		} else {
			result.PullRequest = summary
		}
		if _, err := tx.ExecContext(finishCtx, `RELEASE pull_request_plan`); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	result.FinishedAt = &now
	if err := saveAttempt(finishCtx, tx, result, true); err != nil {
		return err
	}
	if result.Status == waitingForPullRequest && t.Agent != nil {
		// The round or the new watch is recorded: the agent yields to the human review.
		var kv []attribute.KeyValue
		if result.PullRequest != nil {
			kv = append(kv, attribute.Int(tracing.KeyWaitPR, result.PullRequest.Number))
		}
		traceHumanWait(finishCtx, tx, t.ID, t.Agent.AgentID, turnEndWaitingForPullRequest, waitForPullRequest, kv...)
	}
	if err := s.commit(finishCtx, tx); err != nil {
		return err
	}
	return &VerificationFailure{Result: result}
}

func (s *Store) snapshotFor(ctx context.Context, t Ticket, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	if t.Agent == nil || t.Agent.Runtime != "paseo" {
		return agentruntime.GitSnapshot{}, errors.New("a pull request stage requires a claimed Paseo workspace")
	}
	snap, err := s.tracedSnapshot(ctx, t, req)
	if err != nil {
		return snap, fmt.Errorf("could not inspect the worktree: %w", err)
	}
	return snap, nil
}

func (s *Store) startWatch(ctx context.Context, tx *sql.Tx, t Ticket, config workflow.Config, result VerificationResult) (Ticket, error) {
	repo, repoErr := github.ParseRepository(config.Spec.Repository)
	base := baseBranchOf(dispatchBase(ctx, tx, t.ID))
	if err := beginPullRequestAttempt(ctx, tx, result); err != nil {
		return Ticket{}, err
	}
	var found *github.Found
	var snap agentruntime.GitSnapshot
	problem := func() string {
		if repoErr != nil {
			return "The project has no github.com repository: " + repoErr.Error() + ". Ask an admin to set spec.repository and apply the project again."
		}
		var err error
		if snap, err = s.snapshotFor(ctx, t, agentruntime.GitSnapshotRequest{Branch: true}); err != nil {
			return err.Error()
		}
		if !snap.Clean {
			return fmt.Sprintf("The worktree has uncommitted changes (%s). Commit your work and push it, then request the transition again.", firstLines(snap.Status))
		}
		if snap.Branch == "" {
			return "HEAD is not on a branch. Check out the ticket branch (git switch BRANCH), push it and open the PR from it, then request the transition again."
		}
		if s.host == nil {
			return "Agency cannot read GitHub: no GitHub host is configured"
		}
		list, err := s.host.FindPullRequests(ctx, repo, snap.Branch)
		if err != nil {
			return "Agency could not look for the PR: " + err.Error() + ". Report this to an admin; do not retry in a loop."
		}
		var open, merged []github.Found
		for _, p := range list {
			switch p.State {
			case "OPEN":
				open = append(open, p)
			case "MERGED":
				merged = append(merged, p)
			}
		}
		createBase := "gh pr create"
		if base != "" {
			createBase += " --base " + base
		}
		switch {
		case len(open) > 1:
			var numbers []string
			for _, p := range open {
				numbers = append(numbers, fmt.Sprintf("#%d", p.Number))
			}
			return fmt.Sprintf("Several open PRs have head %s: %s. Only one PR per ticket is supported; ask a human to close the extra ones, then request the transition again.", snap.Branch, strings.Join(numbers, ", "))
		case len(open) == 1:
			found = &open[0]
		default:
			for i := range merged {
				if merged[i].HeadOID == snap.Head && !merged[i].CrossRepository {
					found = &merged[i]
					break
				}
			}
			if found == nil {
				return fmt.Sprintf("No open PR has head %s. Push the branch and open it with %s, then request the transition again.", snap.Branch, createBase)
			}
		}
		switch {
		case found.CrossRepository:
			return fmt.Sprintf("PR #%d comes from a fork. Agency watches only PRs from branches of %s; push the ticket branch there and open the PR from it.", found.Number, config.Spec.Repository)
		case base != "" && found.BaseBranch != base:
			return fmt.Sprintf("PR #%d targets %s, but this ticket was dispatched from %s. Change its base with gh pr edit %d --base %s, then request the transition again.", found.Number, found.BaseBranch, base, found.Number, base)
		case found.HeadOID != snap.Head:
			ahead, err := s.snapshotFor(ctx, t, agentruntime.GitSnapshotRequest{Ancestors: []string{found.HeadOID}})
			if err == nil && ahead.AncestorOf[found.HeadOID] {
				return fmt.Sprintf("HEAD is %s but PR #%d is at %s. Run git push, then request the transition again.", short(snap.Head), found.Number, short(found.HeadOID))
			}
			return fmt.Sprintf("PR #%d is at %s, which your branch does not contain (HEAD is %s). Run git pull --no-rebase origin %s, resolve any conflicts, push, then request the transition again.", found.Number, short(found.HeadOID), short(snap.Head), snap.Branch)
		}
		return ""
	}()
	if problem != "" || found == nil {
		result.Status, result.Error = "failed", problem
		if err := s.finishPullRequestAttempt(ctx, t, result, nil); err != nil {
			return Ticket{}, err
		}
	}
	chosen, head := *found, snap.Head
	err := s.finishPullRequestAttempt(ctx, t, result, func(ctx context.Context, tx *sql.Tx, current Ticket) (*PullRequestSummary, error) {
		active, err := activeWatch(ctx, tx, t.ID)
		if err != nil {
			return nil, err
		}
		if active != nil {
			return nil, errors.New("another pull request watch started in the meantime")
		}
		w := &prRow{ID: rand.Text(), TicketID: t.ID, Stage: t.Stage, StageVersion: stageVersion(t), StageAgent: t.Agent.Name, Repository: config.Spec.Repository, Number: chosen.Number,
			URL: chosen.URL, AgentLogin: chosen.Author, HeadBranch: chosen.HeadBranch, BaseBranch: chosen.BaseBranch, Status: PRWatching, SubmittedHead: head, CreatedAt: time.Now().UTC()}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pull_requests (id, ticket_id, stage, stage_version, stage_agent, repository, number, url, agent_login, head_branch, base_branch, status, round, submitted_head, created_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'watching', 0, ?, ?)`, w.ID, w.TicketID, w.Stage, w.StageVersion, w.StageAgent, w.Repository, w.Number, w.URL, w.AgentLogin, w.HeadBranch, w.BaseBranch, w.SubmittedHead, timeText(w.CreatedAt)); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = 'The pull request was opened' WHERE ticket_id = ? AND purpose = ? AND status IN ('pending', 'failed')`, t.ID, purposePullRequestOpen); err != nil {
			return nil, err
		}
		return watchSummary(ctx, tx, t, config, w)
	})
	var failure *VerificationFailure
	if errors.As(err, &failure) && failure.Result.Status == waitingForPullRequest {
		failure.Result.Error = fmt.Sprintf("Agency is watching PR #%d (%s) as %s. Agency polls GitHub and wakes you when a check fails, a review comment needs an answer, the branch conflicts or someone else pushes. End your turn now; do not poll GitHub or change repository files while waiting. Agency moves the ticket when a human merges the PR.", chosen.Number, chosen.URL, chosen.Author)
		_ = s.rewriteAttemptError(ctx, failure.Result)
		s.WakePullRequests()
	}
	return Ticket{}, err
}

func (s *Store) rewriteAttemptError(ctx context.Context, r VerificationResult) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE transition_attempts SET result = ? WHERE id = ?`, string(data), r.ID)
	return err
}

// updateChecks are the command checks Agency runs on a round that merged the
// base: the checks of the stage before the pull request stage, with the
// stage's execution settings. Only rounds with the behind or conflict
// condition under requireUpToDate run them.
func updateChecks(config workflow.Config, t Ticket, w *prRow, round PullRequestRound) (workflow.Verification, string) {
	if !w.requireUpToDate(config, t) || (!hasCondition(round.Conditions, ConditionBehind) && !hasCondition(round.Conditions, ConditionConflict)) {
		return workflow.Verification{}, ""
	}
	previous, ok := config.Spec.Workflows[t.Workflow].PreviousStage(w.Stage)
	if !ok {
		return workflow.Verification{}, ""
	}
	spec := workflow.Verification{Execution: previous.Verification.Execution}
	for _, c := range previous.Verification.Checks {
		if c.Command != nil {
			spec.Checks = append(spec.Checks, c)
		}
	}
	if len(spec.Checks) == 0 {
		return workflow.Verification{}, ""
	}
	return spec, previous.Name
}

// submitRound validates a stage agent's round against Git and GitHub. A round
// that merged the base also runs the previous stage's checks, which can take
// minutes: it then runs detached from the request, like a verification.
func (s *Store) submitRound(ctx context.Context, tx *sql.Tx, t Ticket, config workflow.Config, result VerificationResult, w *prRow, actor, session string) (Ticket, error) {
	rounds, err := loadRounds(ctx, tx, w.ID)
	if err != nil || len(rounds) == 0 {
		if err == nil {
			err = errors.New("the open round has no record")
		}
		return Ticket{}, err
	}
	round := rounds[len(rounds)-1]
	items, err := loadItems(ctx, tx, w.ID)
	if err != nil {
		return Ticket{}, err
	}
	spec, previous := updateChecks(config, t, w, round)
	if len(spec.Checks) > 0 {
		result.Definition = spec
	}
	if err := beginPullRequestAttempt(ctx, tx, result); err != nil {
		return Ticket{}, err
	}
	req := w.requireUpToDate(config, t)
	if len(spec.Checks) == 0 {
		return s.completeRound(ctx, t, config, result, w, round, items, req, spec, previous)
	}
	ctx, aspan := tracing.Start(ctx, "transition.attempt", trace.WithAttributes(
		attribute.String(tracing.KeyAttemptID, result.ID), attribute.String("agency.pull_request.id", w.ID)))
	return s.detachAttempt(ctx, t.ID, waitingForPullRequest, actor, session, aspan.SpanContext(), func(detached context.Context) (Ticket, error) {
		t, err := s.completeRoundDetached(detached, t, config, result, w, round, items, req, spec, previous)
		endAttemptSpan(aspan, err)
		return t, err
	})
}

func (s *Store) completeRoundDetached(detached context.Context, t Ticket, config workflow.Config, result VerificationResult, w *prRow, round PullRequestRound, items []PullRequestItem, req bool, spec workflow.Verification, previous string) (Ticket, error) {
	{
		base, stop := context.WithCancel(detached)
		defer stop()
		defer context.AfterFunc(s.lifetime, stop)()
		checkCtx, cancel := context.WithTimeout(base, spec.Budget())
		defer cancel()
		return s.completeRound(checkCtx, t, config, result, w, round, items, req, spec, previous)
	}
}

func (s *Store) completeRound(ctx context.Context, t Ticket, config workflow.Config, result VerificationResult, w *prRow, round PullRequestRound, items []PullRequestItem, req bool, spec workflow.Verification, previous string) (Ticket, error) {
	repo, repoErr := github.ParseRepository(w.Repository)
	var obs *github.Observation
	var snap agentruntime.GitSnapshot
	problems := func() []string {
		if repoErr != nil {
			return []string{repoErr.Error()}
		}
		if s.host == nil {
			return []string{"Agency cannot read GitHub: no GitHub host is configured"}
		}
		ref := github.Ref{Repo: repo, Number: w.Number}
		if req {
			ref.CompareHead = w.HeadBranch
		}
		results := s.host.Observe(ctx, []github.Ref{ref})
		if len(results) != 1 || results[0].Err != nil || results[0].Observation == nil {
			failure := errors.New("no result")
			if len(results) == 1 && results[0].Err != nil {
				failure = results[0].Err
			}
			return []string{"Agency could not read PR #" + fmt.Sprint(w.Number) + " on GitHub: " + failure.Error() + ". Report this to an admin; do not retry in a loop."}
		}
		obs = results[0].Observation
		if obs.Merged || obs.State != "OPEN" {
			return nil
		}
		ancestors := []string{round.StartHead, obs.HeadOID}
		if round.RemoteHead != "" {
			ancestors = append(ancestors, round.RemoteHead)
		}
		var err error
		if snap, err = s.snapshotFor(ctx, t, agentruntime.GitSnapshotRequest{Ancestors: ancestors}); err != nil {
			return []string{err.Error()}
		}
		return evaluateRound(w, round, items, obs, snap, req)
	}()
	if len(problems) > 0 {
		result.Status, result.Error = "failed", "PR #"+fmt.Sprint(w.Number)+": "+strings.Join(problems, "\n")+"\nFix this and request the transition again; the round stays open."
		return Ticket{}, s.finishPullRequestAttempt(ctx, t, result, nil)
	}
	if len(spec.Checks) > 0 && !obs.Merged && obs.State == "OPEN" {
		if message := s.runUpdateChecks(ctx, t, &result, spec, previous, w, snap); message != "" {
			result.Status, result.Error = "failed", message
			return Ticket{}, s.finishPullRequestAttempt(ctx, t, result, nil)
		}
	}
	watchID, roundNumber := w.ID, w.Round
	err := s.finishPullRequestAttempt(ctx, t, result, func(ctx context.Context, tx *sql.Tx, current Ticket) (*PullRequestSummary, error) {
		fresh, err := loadPullRequest(ctx, tx, `id = ?`, watchID)
		if err != nil {
			return nil, err
		}
		if fresh.Round != roundNumber || !fresh.RoundOpen || fresh.Status != PRWatching {
			return nil, errors.New("the round changed while it was being checked")
		}
		var submitted string
		if obs.Merged || obs.State != "OPEN" {
			submitted = fresh.SubmittedHead
		} else {
			submitted = snap.Head
		}
		now := timeText(time.Now().UTC())
		if _, err := tx.ExecContext(ctx, `UPDATE pull_request_rounds SET submitted_at = ?, submitted_head = ? WHERE pull_request_id = ? AND number = ?`, now, submitted, watchID, roundNumber); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET round_open = 0, submitted_head = ? WHERE id = ?`, submitted, watchID); err != nil {
			return nil, err
		}
		fresh.RoundOpen, fresh.SubmittedHead = false, submitted
		if err := s.applyObservation(ctx, tx, fresh, obs, time.Now().UTC()); err != nil {
			return nil, err
		}
		return watchSummary(ctx, tx, current, config, fresh)
	})
	var failure *VerificationFailure
	if errors.As(err, &failure) && failure.Result.Status == waitingForPullRequest {
		failure.Result.Error = fmt.Sprintf("Round %d of PR #%d is complete. Agency keeps watching the PR and wakes you if something needs you. End your turn now; do not poll GitHub or change repository files while waiting.", roundNumber, w.Number)
		_ = s.rewriteAttemptError(ctx, failure.Result)
		s.WakePullRequests()
	}
	return Ticket{}, err
}

// runUpdateChecks runs the previous stage's command checks on the merged
// result in the worker workspace and records them on the attempt. It returns
// the message for the agent when they do not pass, or "".
func (s *Store) runUpdateChecks(ctx context.Context, t Ticket, result *VerificationResult, spec workflow.Verification, previous string, w *prRow, snap agentruntime.GitSnapshot) string {
	if t.Agent == nil || t.Agent.Runtime != "paseo" {
		return "command checks require a claimed Paseo workspace"
	}
	var err error
	result.Workspace, result.Checks, err = s.runChecks(ctx, t.Agent.HostID, t.Agent.WorkspaceID, t.Agent.AgentID, spec.Checks)
	result.Commit = snap.Head
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if s.lifetime.Err() != nil {
			return "Agency shut down during verification; request the transition again"
		}
		var failed []string
		for _, c := range result.Checks {
			if c.Status != "passed" {
				failed = append(failed, c.Name)
			}
		}
		if len(failed) == 0 {
			return fmt.Sprintf("PR #%d: Agency could not run the %s stage's checks: %s. Request the transition again; the round stays open.", w.Number, previous, err.Error())
		}
		return fmt.Sprintf("PR #%d: the %s stage's checks failed on %s after the merge of %s: %s (%s). Fix the failure, commit and push, then request the transition again; the round stays open. If %s itself fails them, escalate with agency ticket pr escalate.",
			w.Number, previous, short(snap.Head), w.BaseBranch, strings.Join(failed, ", "), err.Error(), w.BaseBranch)
	}
	// The checks ran on the worktree: it must still be the commit that was inspected.
	after, err := s.snapshotFor(ctx, t, agentruntime.GitSnapshotRequest{})
	switch {
	case err != nil:
		return fmt.Sprintf("PR #%d: %s", w.Number, err.Error())
	case after.Head != snap.Head || !after.Clean:
		return fmt.Sprintf("PR #%d: HEAD changed while Agency ran the checks; request the transition again.", w.Number)
	}
	return ""
}

func itemByLabel(items []PullRequestItem, label string) *PullRequestItem {
	for i := range items {
		if items[i].Label == label {
			return &items[i]
		}
	}
	return nil
}

// evaluateRound lists what is still missing from a round, as messages for the
// agent. Agency does not judge whether a reply is a fix or a dispute.
func evaluateRound(w *prRow, round PullRequestRound, items []PullRequestItem, obs *github.Observation, snap agentruntime.GitSnapshot, requireUpToDate bool) []string {
	var problems []string
	if !snap.Clean {
		problems = append(problems, fmt.Sprintf("The worktree has uncommitted changes (%s). Commit them and push.", firstLines(snap.Status)))
	}
	switch {
	case obs.HeadOID == snap.Head:
	case snap.AncestorOf[obs.HeadOID]:
		problems = append(problems, fmt.Sprintf("HEAD %s is ahead of the PR head %s. Run git push.", short(snap.Head), short(obs.HeadOID)))
	default:
		problems = append(problems, fmt.Sprintf("The PR head %s is not in your branch (HEAD is %s): someone else pushed, or your push is not on GitHub yet. Run git pull --no-rebase origin %s (merge; never rebase), resolve conflicts, then push.", short(obs.HeadOID), short(snap.Head), w.HeadBranch))
	}
	if !snap.AncestorOf[round.StartHead] {
		problems = append(problems, fmt.Sprintf("The commit %s this round started at is not an ancestor of HEAD. History must not be rewritten: no rebase and no force-push. Restore it with git reset --hard or git revert and request the transition again.", short(round.StartHead)))
	}
	newHead := snap.Head != round.StartHead
	compared := false
	for _, condition := range round.Conditions {
		switch condition {
		case ConditionHeadMoved:
			if round.RemoteHead != "" && !snap.AncestorOf[round.RemoteHead] {
				problems = append(problems, fmt.Sprintf("Someone else pushed %s to the branch. Merge it first: git pull --no-rebase origin %s, then push.", short(round.RemoteHead), w.HeadBranch))
			}
		case ConditionConflict, ConditionBehind:
			if !newHead {
				action := "merge origin/" + w.BaseBranch + " into your branch, resolve the conflicts, commit and push"
				if condition == ConditionBehind {
					action = "merge origin/" + w.BaseBranch + " into your branch (it must contain " + w.BaseBranch + "'s latest commit), commit and push"
				}
				problems = append(problems, fmt.Sprintf("The PR is %s: %s. Do not rebase or force-push; this needs a new commit.", conditionWords(condition), action))
			} else if requireUpToDate && !compared {
				// A new head alone does not prove that the base was merged.
				compared = true
				problems = append(problems, baseNotContained(w, obs)...)
			}
		}
	}
	for _, label := range round.Items {
		it := itemByLabel(items, label)
		if it == nil {
			continue
		}
		switch it.Kind {
		case "thread":
			var thread *github.Thread
			for i := range obs.Threads {
				if obs.Threads[i].ID == it.externalID {
					thread = &obs.Threads[i]
				}
			}
			if thread == nil || thread.IsResolved {
				continue
			}
			lastExternal, replied := -1, false
			for i, c := range thread.Comments {
				if !isAgent(c.Author, w.AgentLogin) && c.CreatedAt.Before(round.OpenedAt.Add(time.Second)) {
					lastExternal = i
				}
			}
			for i, c := range thread.Comments {
				if isAgent(c.Author, w.AgentLogin) && i > lastExternal {
					replied = true
				}
			}
			if !replied {
				problems = append(problems, fmt.Sprintf("%s (%s) has no reply from %s newer than %s's comment. If you replied, check that gh uses the bot account: gh api user.", it.Label, it.URL, w.AgentLogin, it.Author))
			}
		case "comment":
			found, answered := false, false
			for _, c := range obs.Comments {
				if c.ID == it.externalID {
					found = true
				}
			}
			for _, c := range obs.Comments {
				if isAgent(c.Author, w.AgentLogin) && c.ID != it.externalID && !c.CreatedAt.Before(it.lastExternalAt) {
					answered = true
				}
			}
			if found && !answered {
				problems = append(problems, fmt.Sprintf("%s (%s) has no comment from %s newer than %s's. Answer it with gh pr comment %d --body \"…\".", it.Label, it.URL, w.AgentLogin, it.Author, w.Number))
			}
		case "check":
			name := it.externalID[:strings.LastIndex(it.externalID, "@")]
			if !strings.HasSuffix(it.externalID, "@"+obs.HeadOID) {
				continue // a new head
			}
			var check *github.Check
			for i := range obs.Checks {
				if obs.Checks[i].Name == name {
					check = &obs.Checks[i]
				}
			}
			if check == nil || !check.Failed() || (check.RunID != "" && check.RunID != it.RunID) {
				continue
			}
			problems = append(problems, fmt.Sprintf("%s (%s) still fails on the same commit. Push a fix, or re-run it if the failure is unrelated to your change: gh run rerun %s --failed.", it.Label, check.Name, check.RunID))
		}
	}
	return problems
}

// baseNotContained says why the observation does not show that the PR head
// contains its base branch, or nothing when it does.
func baseNotContained(w *prRow, obs *github.Observation) []string {
	cmp := observedComparison(obs)
	switch {
	case cmp == nil:
		return []string{fmt.Sprintf("GitHub has not compared %s with %s yet, so Agency cannot confirm that the branch contains %s. Request the transition again in a minute.", short(obs.HeadOID), w.BaseBranch, w.BaseBranch)}
	case cmp.BehindBy > 0:
		return []string{fmt.Sprintf("The branch is still %s behind %s (head %s, %s %s). Merge origin/%s into your branch (git fetch origin, then git merge origin/%s), commit and push; do not rebase or force-push. If %s moved after your merge, merge it again.",
			pullRequestPlural(cmp.BehindBy, "commit", "commits"), w.BaseBranch, short(obs.HeadOID), w.BaseBranch, short(cmp.BaseOID), w.BaseBranch, w.BaseBranch, w.BaseBranch)}
	}
	return nil
}

func conditionWords(c string) string {
	switch c {
	case ConditionConflict:
		return "in conflict with its base branch"
	case ConditionBehind:
		return "behind its base branch"
	case ConditionHeadMoved:
		return "changed by someone else"
	}
	return c
}

// ---- messages

func conditionAction(c, base, branch string) string {
	switch c {
	case ConditionConflict:
		return fmt.Sprintf("the PR conflicts with %s: merge origin/%s into your branch, resolve the conflicts, commit and push; do not rebase or force-push", base, base)
	case ConditionBehind:
		return fmt.Sprintf("the branch is behind %s: it must contain %s's latest commit before the PR can be merged. Merge origin/%s into your branch, commit and push; do not rebase or force-push", base, base, base)
	case ConditionHeadMoved:
		return fmt.Sprintf("someone else pushed to %s: git pull --no-rebase origin %s first, resolve conflicts, then continue; do not rebase or force-push", branch, branch)
	}
	return c
}

func itemLocation(it PullRequestItem) string {
	if it.Path == "" {
		return ""
	}
	if it.Line > 0 {
		return fmt.Sprintf(" on %s:%d", it.Path, it.Line)
	}
	return " on " + it.Path
}

// pullRequestHandoffMessage tells the stage agent what a wake-up is about.
func pullRequestHandoffMessage(j HandoffJob, t Ticket, w *prRow, round *PullRequestRound, items []PullRequestItem, limit int, update workflow.Verification, updateStage string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Agency handoff %s: you are the named agent %s for ticket %d, stage %s.\n", j.ID, j.ToAgent, t.ID, t.Stage)
	b.WriteString("Agency has already assigned this ticket to your Paseo session. Do not replace or hand off its owner yourself.\n")
	fmt.Fprintf(&b, "Before doing any work, run:\nagency ticket show %d\n", t.ID)
	fmt.Fprintf(&b, "Confirm agent.agent_id is %s (your assigned session ID) and stage is %s. If either differs, stop: this assignment is stale.\n", j.AgentID, t.Stage)
	b.WriteString("This exact handoff ID may be delivered more than once; do not repeat work already completed for this ID.\n\n")
	fmt.Fprintf(&b, "Ticket: %s\n%s\n\n", t.Title, t.Description)
	switch j.Purpose {
	case "pull_request_merged":
		fmt.Fprintf(&b, "PR #%d (%s) was MERGED. Stop working on it: do not push, comment or run gh on it any more.\n", w.Number, w.URL)
		if t.Stage == "done" || t.Terminal {
			b.WriteString("The ticket is done; no further work is required. End your turn.\n")
		} else {
			fmt.Fprintf(&b, "The ticket moved on to stage %s. Run agency ticket show %d and follow that stage's instructions.\n", t.Stage, t.ID)
		}
		return b.String()
	case "pull_request":
		if round == nil {
			fmt.Fprintf(&b, "The earlier PR #%d (%s) was abandoned by an admin, who asks you to start over.\n", w.Number, w.URL)
			if w.ResumeMessage != "" {
				fmt.Fprintf(&b, "\nAdmin %s says:\n%s\n", w.ResumeBy, indent(w.ResumeMessage, "  "))
			}
			fmt.Fprintf(&b, "\nOpen a new PR from the ticket branch with gh pr create (see the stage instructions in agency ticket show %d), then run agency ticket transition %d and end your turn. Agency starts a new watch with fresh rounds.\n", t.ID, t.ID)
			return b.String()
		}
	}
	fmt.Fprintf(&b, "PR #%d needs you: round %d of %d (%d rounds left). PR: %s\nBranch %s into %s. The PR head Agency last saw is %s.\n\n", w.Number, round.Number, limit, max(limit-round.Number, 0), w.URL, w.HeadBranch, w.BaseBranch, short(round.RemoteHead))
	if round.Message != "" {
		who := round.GrantedBy
		if who == "" {
			who = "an admin"
		}
		fmt.Fprintf(&b, "Message from %s:\n%s\n\n", who, indent(round.Message, "  "))
	}
	var threads, comments, checks []PullRequestItem
	for _, label := range round.Items {
		if it := itemByLabel(items, label); it != nil {
			switch it.Kind {
			case "thread":
				threads = append(threads, *it)
			case "comment":
				comments = append(comments, *it)
			default:
				checks = append(checks, *it)
			}
		}
	}
	writeReactionStep(&b, strings.TrimPrefix(w.Repository, "github.com/"), threads, comments)
	if len(round.Conditions) > 0 {
		b.WriteString("Conditions to fix first:\n")
		for _, c := range round.Conditions {
			fmt.Fprintf(&b, "  - %s\n", conditionAction(c, w.BaseBranch, w.HeadBranch))
		}
		b.WriteString("\n")
	}
	if len(update.Checks) > 0 {
		var commands []string
		for _, c := range update.Checks {
			commands = append(commands, fmt.Sprintf("%s (`%s`)", c.Name, c.Command.Run))
		}
		fmt.Fprintf(&b, "After you merge %s, Agency runs the %s stage's checks on your HEAD when you request the transition: %s. Run them before you push. If a check fails because of %s itself, not because of the merge, escalate with agency ticket pr escalate.\n\n", w.BaseBranch, updateStage, strings.Join(commands, ", "), w.BaseBranch)
	}
	if len(checks) > 0 {
		b.WriteString("Failed checks (read them with gh run view RUN --log-failed):\n")
		for _, it := range checks {
			fmt.Fprintf(&b, "  %s %s\n     %s", it.Label, it.Excerpt, it.URL)
			if it.RunID != "" {
				fmt.Fprintf(&b, " (workflow run %s)", it.RunID)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if len(threads) > 0 {
		b.WriteString("Review threads to answer (reply in the thread with gh api repos/OWNER/REPO/pulls/" + fmt.Sprint(w.Number) + "/comments/COMMENT_ID/replies -f body=\"…\"):\n")
		for _, it := range threads {
			fmt.Fprintf(&b, "  %s %s%s: %q\n     %s (reply to comment ID %s)\n", it.Label, it.Author, itemLocation(it), it.Excerpt, it.URL, it.ReplyTo)
		}
		b.WriteString("\n")
	}
	if len(comments) > 0 {
		b.WriteString("Comments to answer (with gh pr comment " + fmt.Sprint(w.Number) + " --body \"…\"; one comment may answer several):\n")
		for _, it := range comments {
			fmt.Fprintf(&b, "  %s %s: %q\n     %s\n", it.Label, it.Author, it.Excerpt, it.URL)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Read the threads and comments in full with gh before you answer. Fix and reply \"Fixed in COMMIT\", or explain why no change is made; disagree when a suggestion is wrong and say what would change your mind. Commit and push (merge the base, never rebase or force-push), then run agency ticket transition %d and end your turn. Agency checks the replies, the push and the worktree.\n", t.ID)
	fmt.Fprintf(&b, "If you cannot make progress, run agency ticket pr escalate %d -m MESSAGE and end your turn. Never merge, close or re-target the PR; never poll GitHub; Agency wakes you.\n", t.ID)
	return b.String()
}

// writeReactionStep tells the agent to react with eyes to every comment and
// thread of the round before doing anything else. Checks and conditions get
// no reaction.
func writeReactionStep(b *strings.Builder, repo string, threads, comments []PullRequestItem) {
	var lines []string
	for _, it := range threads {
		if it.ReplyTo == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("  %s: gh api -X POST repos/%s/pulls/comments/%s/reactions -f content=eyes", it.Label, repo, it.ReplyTo))
	}
	for _, it := range comments {
		if it.externalID == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("  %s: gh api graphql -f query='mutation { addReaction(input: {subjectId: %q, content: EYES}) { reaction { content } } }'", it.Label, it.externalID))
	}
	if len(lines) == 0 {
		return
	}
	b.WriteString("First, before reading code or changing anything, react with 👀 to every comment and review thread below so the reviewer sees you picked them up. Run:\n")
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	b.WriteString("If a reaction fails (for example a permissions error), carry on with the round and mention it in your reply; it never blocks the round.\n\n")
}

// pullRequestHandoffCurrent reports whether a queued wake-up still makes sense.
func pullRequestHandoffCurrent(ctx context.Context, db dbq, j HandoffJob) (bool, error) {
	w, err := loadPullRequest(ctx, db, `id = ?`, j.PullRequestID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch j.Purpose {
	case "pull_request_merged":
		return w.Status == PRMerged, nil
	case "pull_request":
		if w.Status == PRAbandoned && w.ResumeBy != "" {
			return true, nil
		}
		return (w.Status == PRWatching || w.Status == PREscalated) && w.RoundOpen, nil
	}
	return false, nil
}

// pullRequestWaitAttrs names the pull request a ticket waits for.
func pullRequestWaitAttrs(w *prRow) []attribute.KeyValue {
	if w == nil {
		return nil
	}
	return []attribute.KeyValue{attribute.Int(tracing.KeyWaitPR, w.Number)}
}
