package tickets

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tracing"
	"agency/internal/verification"
	"agency/internal/workflow"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

var ErrVerificationBusy = errors.New("transition verification is already running")

type VerificationResult struct {
	ID             string                     `json:"id" yaml:"id"`
	TicketID       int64                      `json:"ticket_id" yaml:"ticket_id"`
	From           string                     `json:"from" yaml:"from"`
	To             string                     `json:"to" yaml:"to"`
	Status         string                     `json:"status" yaml:"status"`
	Workspace      string                     `json:"workspace,omitempty" yaml:"workspace,omitempty"`
	Commit         string                     `json:"commit,omitempty" yaml:"commit,omitempty"`
	WorkflowDigest string                     `json:"workflow_digest" yaml:"workflow_digest"`
	Definition     workflow.Verification      `json:"definition" yaml:"definition"`
	Agent          *Agent                     `json:"agent,omitempty" yaml:"agent,omitempty"`
	Gates          []HumanGate                `json:"gates,omitempty" yaml:"gates,omitempty"`
	Review         *ReviewSummary             `json:"review,omitempty" yaml:"review,omitempty"`
	PullRequest    *PullRequestSummary        `json:"pull_request,omitempty" yaml:"pull_request,omitempty"`
	Actor          string                     `json:"actor,omitempty" yaml:"actor,omitempty"`
	Checks         []verification.CheckResult `json:"checks" yaml:"checks"`
	Error          string                     `json:"error,omitempty" yaml:"error,omitempty"`
	// ChecksFrom is the attempt whose passed checks this attempt relied on when it skipped them.
	ChecksFrom string     `json:"checks_from,omitempty" yaml:"checks_from,omitempty"`
	StartedAt  time.Time  `json:"started_at" yaml:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty" yaml:"finished_at,omitempty"`
}

type VerificationFailure struct {
	Result VerificationResult `json:"verification"`
}

func (f *VerificationFailure) Error() string {
	if f.Result.Status == "waiting_for_human" {
		return "human approval required: " + f.Result.Error
	}
	if f.Result.Status == "waiting_for_review" {
		return "review required: " + f.Result.Error
	}
	if f.Result.Status == "waiting_for_pull_request" {
		return "pull request: " + f.Result.Error
	}
	return "transition verification failed: " + f.Result.Error
}

func checkTransitionIdle(ctx context.Context, db querier, id int64) error {
	var running int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM transition_attempts WHERE ticket_id = ? AND status = 'running'`, id).Scan(&running); err != nil {
		return err
	}
	if running > 0 {
		return busyHint(id)
	}
	var delivering int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs WHERE ticket_id=? AND status='delivering'`+notReminder, id).Scan(&delivering); err != nil {
		return err
	}
	if delivering > 0 {
		return fmt.Errorf("%w: agent handoff is being delivered", ErrAgentConflict)
	}
	return nil
}

func latestVerification(ctx context.Context, db querier, id int64) (*VerificationResult, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT result FROM transition_attempts WHERE ticket_id = ? ORDER BY created_at DESC LIMIT 1`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result VerificationResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// runningVerifications maps ticket IDs to their running transition attempt.
func runningVerifications(ctx context.Context, db *sql.Tx) (map[int64]*VerificationResult, error) {
	rows, err := db.QueryContext(ctx, `SELECT ticket_id, result FROM transition_attempts WHERE status = 'running'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	running := map[int64]*VerificationResult{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var result VerificationResult
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			return nil, err
		}
		running[id] = &result
	}
	return running, rows.Err()
}

// Verifications returns every recorded transition attempt for a ticket, oldest first.
func (s *Store) Verifications(ctx context.Context, id int64) ([]VerificationResult, error) {
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM tickets WHERE id = ?`, id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT result FROM transition_attempts WHERE ticket_id = ? ORDER BY created_at, rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := []VerificationResult{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var result VerificationResult
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, rows.Err()
}

func configDigest(config workflow.Config) string {
	data, _ := json.Marshal(config)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// verificationBudget bounds a transition's whole verification: the review
// snapshots, every command check and the gates.
func verificationBudget(spec workflow.Verification) time.Duration {
	return spec.Budget()
}

// Reserve in SQLite, release the transaction while commands run, and atomically
// record the result with any accepted stage change. No client verdict is trusted.
func (s *Store) verifiedTransition(ctx context.Context, tx *sql.Tx, ticket Ticket, target, actor, session string, config workflow.Config, spec workflow.Verification) (Ticket, error) {
	result := VerificationResult{ID: rand.Text(), TicketID: ticket.ID, From: ticket.Stage, To: target, Status: "running", WorkflowDigest: configDigest(config), Definition: spec, Agent: ticket.Agent, StartedAt: time.Now().UTC(), Checks: []verification.CheckResult{}}
	data, err := json.Marshal(result)
	if err != nil {
		return Ticket{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES (?, ?, 'running', ?, ?)`, result.ID, ticket.ID, string(data), result.StartedAt.Format(time.RFC3339Nano)); err != nil {
		return Ticket{}, err
	}
	if err := tx.Commit(); err != nil {
		return Ticket{}, err
	}

	// The attempt outlives the request: its span is a child of the request's
	// transition span and ends when the verification does.
	ctx, span := tracing.Start(ctx, "transition.attempt", trace.WithAttributes(
		attribute.String(tracing.KeyAttemptID, result.ID), attribute.String(tracing.KeyTransitionFrom, ticket.Stage), attribute.String(tracing.KeyTransitionTo, target)))
	if ticket.Agent != nil {
		span.SetAttributes(tracing.PaseoAgent(ticket.Agent.HostID, ticket.Agent.WorkspaceID, ticket.Agent.AgentID)...)
	}
	return s.detachAttempt(ctx, ticket.ID, target, actor, session, span.SpanContext(), func(detached context.Context) (Ticket, error) {
		t, err := s.runVerification(detached, ticket, target, actor, config, spec, result)
		endAttemptSpan(span, err)
		return t, err
	})
}

// verificationStatus is the outcome of a transition request: the attempt's
// status when verification refused it, passed otherwise.
func verificationStatus(err error) string {
	var failure *VerificationFailure
	if errors.As(err, &failure) {
		return failure.Result.Status
	}
	if err == nil {
		return "passed"
	}
	return "failed"
}

// endAttemptSpan ends error only for a failed attempt; waiting for a review,
// a human or a pull request is a normal outcome.
func endAttemptSpan(span trace.Span, err error) {
	status := verificationStatus(err)
	span.SetAttributes(attribute.String("agency.attempt.status", status))
	if status == "passed" || strings.HasPrefix(status, "waiting_for_") {
		tracing.End(span, nil)
		return
	}
	tracing.End(span, err)
}

// detachAttempt runs a reserved attempt in a goroutine of the store. From here
// the attempt belongs to the store, not to the request: a client that
// disconnects (an agent's shell tool timing out) must not abort it. Only server
// shutdown or the verification budget stop it.
func (s *Store) detachAttempt(ctx context.Context, ticketID int64, target, actor, session string, sc trace.SpanContext, run func(ctx context.Context) (Ticket, error)) (Ticket, error) {
	att := &attempt{target: target, actor: actor, session: session, done: make(chan struct{}), span: sc}
	s.attemptsMu.Lock()
	if s.attempts == nil {
		s.attempts = map[int64]*attempt{}
	}
	s.attempts[ticketID] = att
	s.attemptsMu.Unlock()
	s.attemptWG.Add(1)
	detached := context.WithoutCancel(ctx)
	go func() {
		defer s.attemptWG.Done()
		att.ticket, att.err = run(detached)
		s.attemptsMu.Lock()
		delete(s.attempts, ticketID)
		s.attemptsMu.Unlock()
		close(att.done)
	}()
	return att.wait(ctx)
}

// CheckRunner runs command checks in a worker workspace.
type CheckRunner func(ctx context.Context, hostID, workspaceID, agentID string, checks []workflow.Check) (string, []verification.CheckResult, error)

// UseCheckRunner replaces how Agency runs command checks; tests use it.
func (s *Store) UseCheckRunner(r CheckRunner) { s.checkRunner = r }

func (s *Store) runChecks(ctx context.Context, hostID, workspaceID, agentID string, checks []workflow.Check) (string, []verification.CheckResult, error) {
	if s.checkRunner != nil {
		return s.checkRunner(ctx, hostID, workspaceID, agentID, checks)
	}
	return (agentruntime.Paseo{}).RunChecks(ctx, hostID, workspaceID, agentID, checks)
}

// attempt is a running verification. Requests wait on it; none owns it.
type attempt struct {
	target, actor, session string
	done                   chan struct{}
	span                   trace.SpanContext
	ticket                 Ticket
	err                    error
}

func (a *attempt) wait(ctx context.Context) (Ticket, error) {
	select {
	case <-a.done:
		return a.ticket, a.err
	case <-ctx.Done():
		return Ticket{}, ctx.Err()
	}
}

// attachAttempt lets the agent that started a running verification repeat its
// request and wait for the same attempt instead of failing with a conflict.
func (s *Store) attachAttempt(ctx context.Context, id int64, target, actor, session string) (Ticket, bool, error) {
	s.attemptsMu.Lock()
	att := s.attempts[id]
	s.attemptsMu.Unlock()
	if att == nil || actor == "" || att.actor != actor || att.session != session || (target != "" && target != att.target) {
		return Ticket{}, false, nil
	}
	if att.span.IsValid() {
		trace.SpanFromContext(ctx).AddLink(trace.Link{SpanContext: att.span, Attributes: []attribute.KeyValue{attribute.String(tracing.KeyLinkReason, "attached_to_attempt")}})
	}
	t, err := att.wait(ctx)
	return t, true, err
}

// interruptedAttempts finishes attempts a stopped process left running.
func interruptedAttempts(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, result FROM transition_attempts WHERE status = 'running'`)
	if err != nil {
		return err
	}
	type row struct{ id, raw string }
	var found []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.raw); err != nil {
			rows.Close()
			return err
		}
		found = append(found, r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, r := range found {
		var result VerificationResult
		if err := json.Unmarshal([]byte(r.raw), &result); err != nil {
			return err
		}
		result.Status, result.Error, result.FinishedAt = "failed", "Agency restarted before verification finished; request the transition again", &now
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE transition_attempts SET status = 'failed', result = ? WHERE id = ? AND status = 'running'`, string(data), r.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) runVerification(ctx context.Context, ticket Ticket, target, actor string, config workflow.Config, spec workflow.Verification, result VerificationResult) (Ticket, error) {
	var err error
	base, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(s.lifetime, stop)()
	checkCtx, cancel := context.WithTimeout(base, verificationBudget(spec))
	defer cancel()
	result.Status = "passed"
	var rev *Review
	var plan reviewPlan
	var snap agentruntime.GitSnapshot
	haveSnap, skipChecks := false, false
	if spec.Review != nil {
		rev, err = reviewFor(checkCtx, s.db, ticket, config)
		if err == nil && rev != nil {
			result.Review = &rev.ReviewSummary
			switch rev.Status {
			case ReviewReviewing, ReviewEscalated:
				result.Status, err = "waiting_for_review", errors.New(waitingMessage(rev.ReviewSummary))
			case ReviewChangesRequested, ReviewApproved:
				// Answers come first: they need no Git snapshot or checks.
				if err = replyGate(rev); err != nil {
					break
				}
				if rev.Status == ReviewChangesRequested {
					break
				}
				// Checks that passed on the approved commit are not repeated.
				if snap, err = s.snapshot(checkCtx, ticket, rev); err == nil {
					haveSnap = true
					skipChecks = snap.Clean && snap.Head == rev.ApprovedCommit && rev.checkedCommit == snap.Head
					if skipChecks {
						// Informational: a failed lookup leaves checks_from empty.
						result.ChecksFrom, _ = reusedChecksAttempt(checkCtx, s.db, ticket.ID, ticket.Stage, snap.Head, ticket.UpdatedAt)
					}
				}
			}
		}
	}
	var commandChecks []workflow.Check
	if err == nil && result.Status == "passed" {
		// Attachment checks come first and always run: they are cheap, and the
		// evidence could have been deleted since an earlier attempt.
		var attachmentChecks []workflow.Check
		for _, c := range spec.Checks {
			if c.Kind == "attachment" {
				attachmentChecks = append(attachmentChecks, c)
			} else {
				commandChecks = append(commandChecks, c)
			}
		}
		var failed bool
		result.Checks, failed, err = s.runAttachmentChecks(checkCtx, ticket, attachmentChecks)
		if err == nil && failed {
			err = errors.New(result.Checks[len(result.Checks)-1].Error)
		}
	}
	if err == nil && result.Status == "passed" && len(commandChecks) > 0 && !skipChecks {
		if ticket.Agent == nil || ticket.Agent.Runtime != "paseo" {
			err = errors.New("command verification requires a claimed Paseo workspace")
		} else {
			var commandResults []verification.CheckResult
			result.Workspace, commandResults, err = s.runChecks(checkCtx, ticket.Agent.HostID, ticket.Agent.WorkspaceID, ticket.Agent.AgentID, commandChecks)
			result.Checks = append(result.Checks, commandResults...)
		}
		haveSnap = false
	}
	if err == nil && spec.Review != nil && result.Status == "passed" {
		// The review covers committed work: Agency inspects Git itself.
		if !haveSnap {
			snap, err = s.snapshot(checkCtx, ticket, rev)
		}
		if err == nil {
			result.Commit = snap.Head
			if plan, err = decideReview(rev, snap); err == nil && plan.kind != "pass" {
				result.Status = "waiting_for_review"
				err = errors.New("Your work is committed and handed to the reviewer. End your turn now; Agency wakes you with the verdict. Do not poll or change repository files while waiting.")
			}
		}
	}
	if err == nil && result.Status == "passed" {
		// Gates are decisions, evaluated only after all command checks and the review pass.
		for _, requirement := range spec.Gates {
			gate, gateErr := s.humanGate(checkCtx, ticket, result, requirement.Name)
			if gateErr != nil {
				err = gateErr
				break
			}
			result.Gates = append(result.Gates, gate)
			if gate.Status != "accepted" {
				result.Status = "waiting_for_human"
			}
		}
		if result.Status == "waiting_for_human" && err == nil {
			err = errors.New("Waiting for a human to accept this stage. End your turn and wait for Agency to wake you. Do not approve the gate yourself, poll, or change repository files while waiting.")
		}
	}
	if err == nil {
		err = checkCtx.Err()
	}
	if err != nil && s.lifetime.Err() != nil {
		err = errors.New("Agency shut down during verification; request the transition again")
	}
	if err != nil {
		if result.Status != "waiting_for_human" && result.Status != "waiting_for_review" {
			result.Status = "failed"
		}
		result.Error = err.Error()
	}

	// Persist even when shutdown canceled the checks. Cancellation never permits a move.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	finishCtx = s.spanScope(finishCtx)
	finish, err := s.db.BeginTx(finishCtx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer finish.Rollback()
	current, err := readTicket(finishCtx, finish, ticket.ID)
	if err != nil {
		return Ticket{}, err
	}
	latest, err := projectConfig(finishCtx, finish, ticket.Project)
	if err != nil {
		return Ticket{}, err
	}
	if current.Stage != ticket.Stage || !current.UpdatedAt.Equal(ticket.UpdatedAt) || !reflect.DeepEqual(current.Agent, ticket.Agent) || configDigest(latest) != result.WorkflowDigest {
		result.Status, result.Error = "failed", "ticket, worker association, or workflow changed during verification; the result cannot authorize this transition"
	}
	if result.Status == "waiting_for_review" && plan.kind != "" {
		// A failed review write must still finish the attempt; otherwise it stays
		// running and blocks every later transition and apply for the project.
		if _, err := finish.ExecContext(finishCtx, `SAVEPOINT review_plan`); err != nil {
			return Ticket{}, err
		}
		planCtx, planSpan := tracing.Start(finishCtx, "review.plan", trace.WithAttributes(attribute.String("agency.review.plan", plan.kind)))
		summary, reason, err := applyReviewPlan(planCtx, finish, ticket, config, *spec.Review, plan, plan.snap.Head)
		planErr := err
		if planErr == nil && reason != "" {
			planErr = errors.New(reason)
		}
		tracing.End(planSpan, planErr)
		if err != nil {
			if _, rollbackErr := finish.ExecContext(finishCtx, `ROLLBACK TO review_plan`); rollbackErr != nil {
				return Ticket{}, rollbackErr
			}
			reason = "could not record the review: " + err.Error()
		}
		if _, err := finish.ExecContext(finishCtx, `RELEASE review_plan`); err != nil {
			return Ticket{}, err
		}
		if reason != "" {
			result.Status, result.Error = "failed", reason
		} else {
			result.Review = &summary
		}
	}
	now := time.Now().UTC()
	result.FinishedAt = &now
	data, err := json.Marshal(result)
	if err != nil {
		return Ticket{}, err
	}
	if _, err := finish.ExecContext(finishCtx, `UPDATE transition_attempts SET status = ?, result = ? WHERE id = ? AND status = 'running'`, result.Status, string(data), result.ID); err != nil {
		return Ticket{}, err
	}
	if result.Status == "passed" {
		if _, err := finish.ExecContext(finishCtx, `UPDATE tickets SET stage = ?, updated_at = ? WHERE id = ?`, target, now.Format(time.RFC3339Nano), ticket.ID); err != nil {
			return Ticket{}, err
		}
		if _, err := finish.ExecContext(finishCtx, `INSERT INTO ticket_transitions (ticket_id, from_stage, to_stage, created_at) VALUES (?, ?, ?, ?)`, ticket.ID, ticket.Stage, target, now.Format(time.RFC3339Nano)); err != nil {
			return Ticket{}, err
		}
		if err := cancelQuestions(finishCtx, finish, ticket.ID, "ticket moved to "+target); err != nil {
			return Ticket{}, err
		}
		traceStageChange(finishCtx, finish, ticket, config, target, "transition", now)
	}
	if result.Status == "waiting_for_human" {
		var names []string
		for _, g := range result.Gates {
			if g.Status != "accepted" {
				names = append(names, g.Name)
			}
		}
		traceHumanWait(finishCtx, finish, ticket.ID, actor, turnEndWaitingForHuman, waitForApproval,
			attribute.StringSlice(tracing.KeyWaitGates, names))
	}
	if result.Status == "passed" {
		ticket.PreviousStage, ticket.Stage, ticket.UpdatedAt, ticket.Verification = ticket.Stage, target, now, &result
		if err := queueHandoff(finishCtx, finish, &ticket, config); err != nil {
			return Ticket{}, err
		}
		traceStageTurn(finishCtx, finish, ticket, config)
		if enteredDone(config, ticket, target) {
			if _, err := queueRetros(finishCtx, finish, ticket, config, nil); err != nil {
				return Ticket{}, err
			}
		}
		addGuidance(&ticket, config)
		if err := loadExecution(finishCtx, finish, &ticket); err != nil {
			return Ticket{}, err
		}
	}
	if err := s.commit(finishCtx, finish); err != nil {
		return Ticket{}, err
	}
	if result.Status != "passed" {
		return Ticket{}, &VerificationFailure{Result: result}
	}
	return ticket, nil
}

// reusedChecksAttempt finds the attempt that ran the checks a later attempt
// skips: the latest attempt of the ticket in the current stage visit (started at
// or after visitStart), from the same stage, with status waiting_for_review,
// commit equal to head, and at least one check, all passed.
func reusedChecksAttempt(ctx context.Context, db *sql.DB, ticketID int64, from, head string, visitStart time.Time) (string, error) {
	rows, err := db.QueryContext(ctx, `SELECT result FROM transition_attempts WHERE ticket_id = ? AND status = 'waiting_for_review' ORDER BY created_at DESC, rowid DESC`, ticketID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return "", err
		}
		var r VerificationResult
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return "", err
		}
		if r.StartedAt.Before(visitStart) {
			break
		}
		if r.From != from || r.Commit != head || len(r.Checks) == 0 {
			continue
		}
		passed := true
		for _, c := range r.Checks {
			if c.Status != "passed" {
				passed = false
			}
		}
		if passed {
			return r.ID, nil
		}
	}
	return "", rows.Err()
}

// runAttachmentChecks evaluates attachment checks in order and stops at the
// first that fails, which is the last result returned.
func (s *Store) runAttachmentChecks(ctx context.Context, ticket Ticket, checks []workflow.Check) ([]verification.CheckResult, bool, error) {
	if len(checks) == 0 {
		return nil, false, nil
	}
	found, err := s.StageAttachments(ctx, ticket.ID, ticket.Stage)
	if err != nil {
		return nil, false, err
	}
	var results []verification.CheckResult
	for _, c := range checks {
		start := time.Now()
		r := verification.CheckResult{Name: c.Name, Kind: c.Kind, Status: "passed"}
		var matched []string
		if c.Attachment != nil {
			for _, a := range found {
				if c.Attachment.Matches(a.MIME) {
					matched = append(matched, fmt.Sprintf("#%d %s %s %s", a.ID, a.Filename, a.MIME, humanSize(a.Size)))
				}
			}
		}
		switch {
		case c.Attachment == nil:
			r.Status, r.Error = "failed", "attachment check has no types"
		case len(matched) == 0:
			r.Status = "failed"
			r.Error = fmt.Sprintf("no attachment of type %s was uploaded in stage %s; attach one with agency ticket attachment upload %d FILE", strings.Join(c.Attachment.Types, " or "), ticket.Stage, ticket.ID)
		default:
			r.Stdout = strings.Join(matched, "\n") + "\n"
		}
		r.DurationMS = time.Since(start).Milliseconds()
		results = append(results, r)
		if r.Status != "passed" {
			return results, true, nil
		}
	}
	return results, false, nil
}

func humanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
