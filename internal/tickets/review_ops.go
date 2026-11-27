package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"strings"
	"time"
	"unicode/utf8"

	"agency/internal/agentruntime"
	"agency/internal/tracing"
	"agency/internal/workflow"
)

// GitInspector observes the worker workspace of a ticket agent.
type GitInspector interface {
	Snapshot(context.Context, Agent, agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error)
}

type paseoGit struct{}

func (paseoGit) Snapshot(ctx context.Context, a Agent, req agentruntime.GitSnapshotRequest) (agentruntime.GitSnapshot, error) {
	if a.Runtime != "paseo" {
		return agentruntime.GitSnapshot{}, errors.New("review requires a claimed Paseo workspace")
	}
	return (agentruntime.Paseo{}).GitSnapshot(ctx, a.HostID, a.WorkspaceID, a.AgentID, req)
}

// UseGitInspector replaces how Agency observes Git; tests use it.
func (s *Store) UseGitInspector(g GitInspector) { s.git = g }

func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}
func forbidden(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrForbidden, fmt.Sprintf(format, args...))
}

type FindingInput struct {
	Severity, File string
	Line           int
	Title, Body    string
}

type FindingPatch struct {
	Severity, File, Title, Body *string
	Line                        *int
}

func validSeverity(s string) bool { return s == "blocking" || s == "suggestion" }

func validateFinding(severity, file string, line int, title, body string) error {
	if !validSeverity(severity) {
		return invalid("severity must be blocking or suggestion")
	}
	if strings.TrimSpace(title) == "" || utf8.RuneCountInString(title) > 200 || strings.ContainsAny(title, "\r\n") {
		return invalid("title is required, must be one line and at most 200 characters")
	}
	if len(body) > 20000 {
		return invalid("body must be at most 20000 characters")
	}
	if len(file) > 512 || strings.HasPrefix(file, "/") || strings.ContainsAny(file, "\x00\r\n") {
		return invalid("file must be a repository-relative path")
	}
	for _, part := range strings.Split(file, "/") {
		if part == ".." {
			return invalid("file must be a repository-relative path")
		}
	}
	if line < 0 || (line > 0 && file == "") {
		return invalid("line must be positive and requires a file")
	}
	return nil
}

type reviewTx struct {
	s    *Store
	log  *spanLog
	tx   *sql.Tx
	t    Ticket
	c    workflow.Config
	r    Review
	role string
}

// beginReview opens a write transaction and checks that the review belongs to
// the ticket and still matches its stage and workflow. The caller's role is
// derived from the named agent and the review, never from the request.
func (s *Store) beginReview(ctx context.Context, ticketID int64, reviewID string, a ReviewActor) (*reviewTx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	rt := &reviewTx{tx: tx, s: s}
	if s.trace != nil {
		rt.log = &spanLog{}
	}
	fail := func(err error) (*reviewTx, error) { tx.Rollback(); return nil, err }
	if rt.t, err = readTicket(ctx, tx, ticketID); err != nil {
		return fail(err)
	}
	if rt.t.Project == "" {
		return fail(ErrNotFound)
	}
	if rt.c, err = projectConfig(ctx, tx, rt.t.Project); err != nil {
		return fail(err)
	}
	if rt.r, err = loadReview(ctx, tx, reviewID); err != nil {
		return fail(err)
	}
	if rt.r.TicketID != ticketID {
		return fail(ErrNotFound)
	}
	if !reviewCurrent(rt.r.ReviewSummary, rt.t, rt.c) {
		return fail(conflict("this review no longer matches the ticket's stage or workflow; refresh the ticket"))
	}
	switch {
	case a.Admin:
		rt.role = "admin"
	case a.Agent != "" && a.Agent == rt.r.ReviewerAgent:
		rt.role = "reviewer"
	case a.Agent != "" && a.Agent == rt.r.StageAgent:
		rt.role = "stage_agent"
	}
	return rt, nil
}

// scope makes durable span changes of this transaction collect in rt's log.
func (rt *reviewTx) scope(ctx context.Context) context.Context {
	if rt.log == nil {
		return ctx
	}
	return context.WithValue(ctx, spanLogKey{}, rt.log)
}

// commitTx commits and publishes the durable span changes made in the transaction.
func (rt *reviewTx) commitTx() error {
	if err := rt.tx.Commit(); err != nil {
		return err
	}
	if rt.log != nil {
		rt.s.trace.Publish(rt.log.take()...)
	}
	return nil
}

func (rt *reviewTx) requireRole(role, what string) error {
	if rt.role != role {
		return forbidden("only the %s can %s", strings.ReplaceAll(role, "_", " "), what)
	}
	return nil
}

func (rt *reviewTx) requireStatus(status, hint string) error {
	if rt.r.Status != status {
		return conflict("review %s is %s, not %s; %s", rt.r.ID, rt.r.Status, status, hint)
	}
	return nil
}

// requireStageAgentPhase accepts the phases in which it is the stage agent's
// turn: changes requested, or approved.
func (rt *reviewTx) requireStageAgentPhase() error {
	if rt.r.Status != ReviewChangesRequested && rt.r.Status != ReviewApproved {
		return conflict("review %s is %s; the stage agent can reply only after the reviewer requested changes or approved", rt.r.ID, rt.r.Status)
	}
	return nil
}

// latestDecisionRound is the round of the stage agent's latest applied or
// declined reply, or 0.
func latestDecisionRound(f Finding) int {
	for i := len(f.Comments) - 1; i >= 0; i-- {
		if c := f.Comments[i]; c.Role == "stage_agent" && (c.Action == "applied" || c.Action == "declined") {
			return c.Round
		}
	}
	return 0
}

// checkFile enforces the changed-files rule: after round 1 a finding must name
// a file that changed in the current round.
func (rt *reviewTx) checkFile(file string) error {
	if rt.r.Round < 2 {
		return nil
	}
	for _, round := range rt.r.Rounds {
		if round.Number != rt.r.Round {
			continue
		}
		if file == "" {
			return invalid("in round %d a finding must name a file changed in this round (git diff --name-only %s)", rt.r.Round, round.DiffRange)
		}
		for _, changed := range round.ChangedFiles {
			if changed == file || changed == allFilesMarker {
				return nil
			}
		}
		return invalid("%s was not changed in round %d, so it cannot receive new findings (git diff --name-only %s); earlier rounds already reviewed it", file, rt.r.Round, round.DiffRange)
	}
	return nil
}

func addComment(ctx context.Context, db dbq, findingID int64, round int, actor, role, action, message string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO review_comments (finding_id, round, actor, role, action, commit_hash, message, created_at) VALUES (?, ?, ?, ?, ?, '', ?, ?)`,
		findingID, round, actor, role, action, message, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (rt *reviewTx) finding(number int64) (*Finding, error) {
	f, ok := rt.r.finding(number)
	if !ok {
		return nil, fmt.Errorf("%w: finding F%d does not exist in review %s", ErrNotFound, number, rt.r.ID)
	}
	return f, nil
}

// reload commits and returns the review as stored.
func (rt *reviewTx) commit(ctx context.Context) (Review, error) {
	r, err := loadReview(ctx, rt.tx, rt.r.ID)
	if err != nil {
		return Review{}, err
	}
	return r, rt.commitTx()
}

func (s *Store) CreateFinding(ctx context.Context, ticketID int64, reviewID string, a ReviewActor, in FindingInput) (Finding, error) {
	ctx, span := tracing.Start(ctx, "review.finding.create", trace.WithAttributes(attribute.String("agency.review.id", reviewID), attribute.String(tracing.KeyActor, a.Subject)))
	return withSpan(func(traceRes Finding, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.Int64("agency.finding.number", traceRes.Number))
		}
		tracing.End(span, retErr)
	}, func() (Finding, error) {
		if err := validateFinding(in.Severity, in.File, in.Line, in.Title, in.Body); err != nil {
			return Finding{}, err
		}
		rt, err := s.beginReview(ctx, ticketID, reviewID, a)
		if err != nil {
			return Finding{}, err
		}
		defer rt.tx.Rollback()
		if err := rt.requireRole("reviewer", "add findings"); err != nil {
			return Finding{}, err
		}
		if err := rt.requireStatus(ReviewReviewing, "findings can only be added during the reviewer's round"); err != nil {
			return Finding{}, err
		}
		if err := rt.checkFile(in.File); err != nil {
			return Finding{}, err
		}
		var number int64
		if err := rt.tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM review_findings WHERE review_id = ?`, rt.r.ID).Scan(&number); err != nil {
			return Finding{}, err
		}
		var line any
		if in.Line > 0 {
			line = in.Line
		}
		if _, err := rt.tx.ExecContext(ctx, `INSERT INTO review_findings (review_id, number, reviewer, round_opened, severity, status, file, line, title, body) VALUES (?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?)`,
			rt.r.ID, number, rt.r.Reviewer, rt.r.Round, in.Severity, in.File, line, strings.TrimSpace(in.Title), in.Body); err != nil {
			return Finding{}, err
		}
		return rt.commitFinding(ctx, number)
	})
}

func (rt *reviewTx) commitFinding(ctx context.Context, number int64) (Finding, error) {
	r, err := loadReview(ctx, rt.tx, rt.r.ID)
	if err != nil {
		return Finding{}, err
	}
	f, ok := r.finding(number)
	if !ok {
		return Finding{}, ErrNotFound
	}
	return *f, rt.commitTx()
}

func (s *Store) UpdateFinding(ctx context.Context, ticketID int64, reviewID string, number int64, a ReviewActor, patch FindingPatch) (Finding, error) {
	ctx, span := tracing.Start(ctx, "review.finding.update", trace.WithAttributes(attribute.String("agency.review.id", reviewID), attribute.Int64("agency.finding.number", number), attribute.String(tracing.KeyActor, a.Subject)))
	return withSpan(func(traceRes Finding, retErr error) {
		tracing.End(span, retErr)
	}, func() (Finding, error) {
		rt, err := s.beginReview(ctx, ticketID, reviewID, a)
		if err != nil {
			return Finding{}, err
		}
		defer rt.tx.Rollback()
		if err := rt.requireRole("reviewer", "edit findings"); err != nil {
			return Finding{}, err
		}
		if err := rt.requireStatus(ReviewReviewing, "findings can only be edited during the reviewer's round"); err != nil {
			return Finding{}, err
		}
		f, err := rt.finding(number)
		if err != nil {
			return Finding{}, err
		}
		if f.Status != "pending" {
			return Finding{}, conflict("F%d was already submitted; only pending findings can be edited", number)
		}
		merged := *f
		if patch.Severity != nil {
			merged.Severity = *patch.Severity
		}
		if patch.File != nil {
			merged.File = *patch.File
		}
		if patch.Line != nil {
			merged.Line = *patch.Line
		}
		if patch.Title != nil {
			merged.Title = *patch.Title
		}
		if patch.Body != nil {
			merged.Body = *patch.Body
		}
		if merged.File == "" {
			merged.Line = 0
		}
		if err := validateFinding(merged.Severity, merged.File, merged.Line, merged.Title, merged.Body); err != nil {
			return Finding{}, err
		}
		if patch.File != nil {
			if err := rt.checkFile(merged.File); err != nil {
				return Finding{}, err
			}
		}
		var line any
		if merged.Line > 0 {
			line = merged.Line
		}
		if _, err := rt.tx.ExecContext(ctx, `UPDATE review_findings SET severity = ?, file = ?, line = ?, title = ?, body = ? WHERE id = ?`,
			merged.Severity, merged.File, line, strings.TrimSpace(merged.Title), merged.Body, f.id); err != nil {
			return Finding{}, err
		}
		return rt.commitFinding(ctx, number)
	})
}

func (s *Store) DeleteFinding(ctx context.Context, ticketID int64, reviewID string, number int64, a ReviewActor) (retErr error) {
	ctx, span := tracing.Start(ctx, "review.finding.delete", trace.WithAttributes(attribute.String("agency.review.id", reviewID), attribute.Int64("agency.finding.number", number), attribute.String(tracing.KeyActor, a.Subject)))
	defer func() {
		tracing.End(span, retErr)
	}()
	rt, err := s.beginReview(ctx, ticketID, reviewID, a)
	if err != nil {
		return err
	}
	defer rt.tx.Rollback()
	if err := rt.requireRole("reviewer", "delete findings"); err != nil {
		return err
	}
	if err := rt.requireStatus(ReviewReviewing, "findings can only be deleted during the reviewer's round"); err != nil {
		return err
	}
	f, err := rt.finding(number)
	if err != nil {
		return err
	}
	if f.Status != "pending" {
		return conflict("F%d was already submitted; only pending findings can be deleted", number)
	}
	if _, err := rt.tx.ExecContext(ctx, `DELETE FROM review_findings WHERE id = ?`, f.id); err != nil {
		return err
	}
	return rt.commitTx()
}

type ReplyInput struct{ Action, Message string }

// ReplyToFinding records a reply and moves the finding along its state machine.
func (s *Store) ReplyToFinding(ctx context.Context, ticketID int64, reviewID string, number int64, a ReviewActor, in ReplyInput) (Finding, error) {
	ctx, span := tracing.Start(ctx, "review.finding.reply", trace.WithAttributes(attribute.String("agency.review.id", reviewID), attribute.Int64("agency.finding.number", number), attribute.String(tracing.KeyActor, a.Subject)))
	return withSpan(func(traceRes Finding, retErr error) {
		tracing.End(span, retErr)
	}, func() (Finding, error) {
		if len(in.Message) > 20000 {
			return Finding{}, invalid("message must be at most 20000 characters")
		}
		rt, err := s.beginReview(ctx, ticketID, reviewID, a)
		if err != nil {
			return Finding{}, err
		}
		defer rt.tx.Rollback()
		f, err := rt.finding(number)
		if err != nil {
			return Finding{}, err
		}
		message := strings.TrimSpace(in.Message)
		next := f.Status
		if (in.Action == "applied" || in.Action == "declined") && rt.role != "stage_agent" {
			return Finding{}, forbidden("only the stage agent can apply or decline suggestions")
		}
		switch rt.role {
		case "stage_agent":
			switch in.Action {
			case "fixed", "disputed":
				if f.Severity == "suggestion" {
					return Finding{}, conflict("F%d is a suggestion; answer it with --applied, or --declined -m REASON", number)
				}
				if err := rt.requireStatus(ReviewChangesRequested, "the stage agent can reply only after the reviewer requested changes"); err != nil {
					return Finding{}, err
				}
				if f.Status != "open" && f.Status != "reopened" && f.Status != "upheld" {
					return Finding{}, conflict("F%d is %s; only open, reopened or upheld blocking findings can be fixed or disputed", number, f.Status)
				}
				if in.Action == "disputed" && f.Status == "upheld" {
					return Finding{}, conflict("F%d was upheld by an admin and cannot be disputed; fix it", number)
				}
				if in.Action == "disputed" && message == "" {
					return Finding{}, invalid("a dispute needs a message explaining why the finding is not valid")
				}
				next = in.Action
			case "applied", "declined":
				if err := rt.requireStageAgentPhase(); err != nil {
					return Finding{}, err
				}
				if f.Severity == "blocking" {
					return Finding{}, conflict("F%d is a blocking finding; answer it with --fixed, or --dispute -m MESSAGE", number)
				}
				if in.Action == "declined" && message == "" {
					return Finding{}, invalid("declining a suggestion needs a reason (-m REASON)")
				}
				switch f.Status {
				case "open":
				case "applied", "declined":
					if round := latestDecisionRound(*f); round != rt.r.Round {
						return Finding{}, conflict("F%d was %s in round %d and is final", number, f.Status, round)
					}
				default:
					return Finding{}, conflict("F%d is %s; only open suggestions can be applied or declined", number, f.Status)
				}
				if err := checkTransitionIdle(ctx, rt.tx, ticketID); err != nil {
					return Finding{}, err
				}
				next = in.Action
			case "comment":
				if err := rt.requireStageAgentPhase(); err != nil {
					return Finding{}, err
				}
				if f.Status == "pending" {
					return Finding{}, conflict("F%d is not submitted yet", number)
				}
				if message == "" {
					return Finding{}, invalid("a comment needs a message")
				}
			default:
				return Finding{}, forbidden("the stage agent may reply fixed, disputed, applied, declined or comment")
			}
		case "reviewer":
			if err := rt.requireStatus(ReviewReviewing, "the reviewer can reply only during its round"); err != nil {
				return Finding{}, err
			}
			switch in.Action {
			case "resolved", "reopened":
				if f.Status != "fixed" && f.Status != "disputed" {
					return Finding{}, conflict("F%d is %s; only fixed or disputed findings can be resolved or reopened", number, f.Status)
				}
				if in.Action == "reopened" && message == "" {
					return Finding{}, invalid("reopening a finding needs a message explaining what is still wrong")
				}
				next = in.Action
			case "comment":
				if f.Status == "pending" {
					return Finding{}, conflict("F%d is still pending; edit it instead", number)
				}
				if message == "" {
					return Finding{}, invalid("a comment needs a message")
				}
			default:
				return Finding{}, forbidden("the reviewer may reply resolved, reopened or comment")
			}
		default:
			return Finding{}, forbidden("only the stage agent or the reviewer can reply to findings")
		}
		if next != f.Status {
			reopen := 0
			if next == "reopened" {
				reopen = 1
			}
			if _, err := rt.tx.ExecContext(ctx, `UPDATE review_findings SET status = ?, reopen_count = reopen_count + ? WHERE id = ?`, next, reopen, f.id); err != nil {
				return Finding{}, err
			}
		}
		if err := addComment(ctx, rt.tx, f.id, rt.r.Round, a.Subject, rt.role, in.Action, message); err != nil {
			return Finding{}, err
		}
		return rt.commitFinding(ctx, number)
	})
}

// SubmitReview ends the reviewer's round. Agency derives the verdict.
func (s *Store) SubmitReview(ctx context.Context, ticketID int64, reviewID string, a ReviewActor, summary string) (Review, error) {
	ctx, span := tracing.Start(ctx, "review.submit", trace.WithAttributes(attribute.String("agency.review.id", reviewID), attribute.String(tracing.KeyActor, a.Subject)))
	return withSpan(func(traceRes Review, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.String("agency.review.status", traceRes.Status))
		}
		tracing.End(span, retErr)
	}, func() (Review, error) {
		if len(summary) > 20000 {
			return Review{}, invalid("summary must be at most 20000 characters")
		}
		// Inspect Git before the write transaction: terminal commands are slow and
		// the reviewer must not have changed the shared worktree.
		pre, err := s.beginReview(ctx, ticketID, reviewID, a)
		if err != nil {
			return Review{}, err
		}
		round, head, agent, role := pre.r.Round, pre.r.HeadCommit, pre.t.Agent, pre.role
		status := pre.r.Status
		pre.tx.Rollback()
		if role != "reviewer" {
			return Review{}, forbidden("only the reviewer can submit a review")
		}
		if status != ReviewReviewing {
			return Review{}, conflict("review %s is %s, not reviewing", reviewID, status)
		}
		if agent == nil {
			return Review{}, conflict("no agent is assigned to this ticket")
		}
		snap, err := s.git.Snapshot(ctx, *agent, agentruntime.GitSnapshotRequest{})
		if err != nil {
			return Review{}, conflict("Agency could not inspect the worktree: %v", err)
		}
		if !snap.Clean {
			return Review{}, conflict("the worktree has uncommitted changes (%s). Reviewers must not change the shared worktree; revert your changes and submit again", firstLines(snap.Status))
		}
		if snap.Head != head {
			return Review{}, conflict("HEAD is %s but round %d reviews %s. Reviewers must not commit or switch branches; restore HEAD and submit again", short(snap.Head), round, short(head))
		}

		rt, err := s.beginReview(ctx, ticketID, reviewID, a)
		if err != nil {
			return Review{}, err
		}
		defer rt.tx.Rollback()
		if err := rt.requireRole("reviewer", "submit a review"); err != nil {
			return Review{}, err
		}
		if err := rt.requireStatus(ReviewReviewing, "it is not the reviewer's turn"); err != nil {
			return Review{}, err
		}
		if rt.r.Round != round || rt.r.HeadCommit != head {
			return Review{}, conflict("the review changed while it was being submitted; try again")
		}
		if left := findingLabels(rt.r.Findings, "fixed", "disputed"); left != "" {
			return Review{}, conflict("resolve or reopen %s before submitting (agency ticket review reply)", left)
		}
		if err := pendingHandoff(ctx, rt.tx, ticketID); err != nil {
			return Review{}, err
		}
		for _, f := range rt.r.Findings {
			if f.Status != "pending" {
				continue
			}
			if _, err := rt.tx.ExecContext(ctx, `UPDATE review_findings SET status = 'open' WHERE id = ?`, f.id); err != nil {
				return Review{}, err
			}
			if err := addComment(ctx, rt.tx, f.id, rt.r.Round, a.Subject, "reviewer", "open", ""); err != nil {
				return Review{}, err
			}
		}
		blocking := 0
		for _, f := range rt.r.Findings {
			if f.Severity == "blocking" && (f.Status == "pending" || f.Status == "open" || f.Status == "reopened" || f.Status == "upheld") {
				blocking++
			}
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		verdict, purpose, to := ReviewApproved, "review_result", rt.r.StageAgent
		switch {
		case blocking == 0:
		case rt.r.Round < rt.r.MaxRounds:
			verdict, purpose = ReviewChangesRequested, "review_response"
		default:
			verdict, purpose = ReviewEscalated, ""
		}
		if _, err := rt.tx.ExecContext(ctx, `UPDATE review_verdicts SET verdict = ?, summary = ?, submitted_at = ? WHERE review_id = ? AND round = ? AND reviewer = ?`,
			verdict, summary, now, rt.r.ID, rt.r.Round, rt.r.Reviewer); err != nil {
			return Review{}, err
		}
		if verdict == ReviewEscalated {
			if _, err := rt.tx.ExecContext(ctx, `UPDATE review_findings SET status = 'escalated' WHERE review_id = ? AND severity = 'blocking' AND status IN ('open', 'reopened', 'upheld')`, rt.r.ID); err != nil {
				return Review{}, err
			}
			for _, f := range rt.r.Findings {
				if f.Severity == "blocking" && (f.Status == "pending" || f.Status == "open" || f.Status == "reopened" || f.Status == "upheld") {
					if err := addComment(ctx, rt.tx, f.id, rt.r.Round, "agency", "reviewer", "comment", fmt.Sprintf("Escalated to an admin: still unresolved after round %d of %d.", rt.r.Round, rt.r.MaxRounds)); err != nil {
						return Review{}, err
					}
				}
			}
		}
		if verdict == ReviewEscalated {
			// The reviewer hands the decision to an admin: its turn ends and the ticket waits.
			actorAgent := ""
			if rt.t.Agent != nil {
				actorAgent = rt.t.Agent.AgentID
			}
			traceHumanWait(rt.scope(ctx), rt.tx, ticketID, actorAgent, turnEndWaitingForReviewDecision, waitForReviewDecision, attribute.String(tracing.KeyWaitReview, rt.r.ID))
		}
		finished := any(nil)
		approved := any(nil)
		if verdict == ReviewApproved {
			finished, approved = now, rt.r.HeadCommit
		}
		if _, err := rt.tx.ExecContext(ctx, `UPDATE reviews SET status = ?, finished_at = ?, approved_commit = ? WHERE id = ?`, verdict, finished, approved, rt.r.ID); err != nil {
			return Review{}, err
		}
		if purpose != "" {
			if err := queueReviewHandoff(rt.scope(ctx), rt.tx, &rt.t, rt.c, to, purpose, rt.r.ID); err != nil {
				return Review{}, err
			}
		}
		return rt.commit(ctx)
	})
}

// DecideFinding records an admin decision on an escalated finding. The last
// decision approves the review or grants one more round.
func (s *Store) DecideFinding(ctx context.Context, ticketID int64, reviewID string, number int64, a ReviewActor, decision, message string) (Review, error) {
	ctx, span := tracing.Start(ctx, "review.finding.decide", trace.WithAttributes(attribute.String("agency.review.id", reviewID), attribute.Int64("agency.finding.number", number), attribute.String("agency.finding.decision", decision), attribute.String(tracing.KeyActor, a.Subject)))
	return withSpan(func(traceRes Review, retErr error) {
		tracing.End(span, retErr)
	}, func() (Review, error) {
		if decision != "dismiss" && decision != "uphold" {
			return Review{}, invalid("decision must be dismiss or uphold")
		}
		if len(message) > 20000 {
			return Review{}, invalid("message must be at most 20000 characters")
		}
		rt, err := s.beginReview(ctx, ticketID, reviewID, a)
		if err != nil {
			return Review{}, err
		}
		defer rt.tx.Rollback()
		if err := rt.requireRole("admin", "decide escalated findings"); err != nil {
			return Review{}, err
		}
		if err := rt.requireStatus(ReviewEscalated, "only escalated reviews wait for an admin decision"); err != nil {
			return Review{}, err
		}
		f, err := rt.finding(number)
		if err != nil {
			return Review{}, err
		}
		if f.Status != "escalated" {
			return Review{}, conflict("F%d is %s, not escalated", number, f.Status)
		}
		if err := checkTransitionIdle(ctx, rt.tx, ticketID); err != nil {
			return Review{}, err
		}
		status := map[string]string{"dismiss": "dismissed", "uphold": "upheld"}[decision]
		if _, err := rt.tx.ExecContext(ctx, `UPDATE review_findings SET status = ? WHERE id = ?`, status, f.id); err != nil {
			return Review{}, err
		}
		if err := addComment(ctx, rt.tx, f.id, rt.r.Round, a.Subject, "admin", status, strings.TrimSpace(message)); err != nil {
			return Review{}, err
		}
		f.Status = status
		if findingLabels(rt.r.Findings, "escalated") != "" {
			return rt.commit(ctx)
		}
		if err := pendingHandoff(ctx, rt.tx, ticketID); err != nil {
			return Review{}, err
		}
		traceWaitEnd(rt.scope(ctx), rt.tx, ticketID, "decided")
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if rt.r.count("", "upheld") == 0 {
			if _, err := rt.tx.ExecContext(ctx, `UPDATE reviews SET status = 'approved', approved_commit = ?, finished_at = ? WHERE id = ?`, rt.r.HeadCommit, now, rt.r.ID); err != nil {
				return Review{}, err
			}
			if err := queueReviewHandoff(rt.scope(ctx), rt.tx, &rt.t, rt.c, rt.r.StageAgent, "review_result", rt.r.ID); err != nil {
				return Review{}, err
			}
			return rt.commit(ctx)
		}
		if _, err := rt.tx.ExecContext(ctx, `UPDATE reviews SET status = 'changes_requested', max_rounds = max_rounds + 1 WHERE id = ?`, rt.r.ID); err != nil {
			return Review{}, err
		}
		if err := queueReviewHandoff(rt.scope(ctx), rt.tx, &rt.t, rt.c, rt.r.StageAgent, "review_response", rt.r.ID); err != nil {
			return Review{}, err
		}
		return rt.commit(ctx)
	})
}

// queueReviewHandoff passes the turn between the stage agent and the reviewer
// with the usual durable handoff.
func queueReviewHandoff(ctx context.Context, db dbq, t *Ticket, c workflow.Config, to, purpose, reviewID string) error {
	if t.Agent == nil || t.Agent.Runtime != "paseo" || t.Agent.WorkspaceID == "" {
		return invalid("review handoff requires a registered Paseo workspace")
	}
	if c.Spec.AgentRuntime == nil || c.Spec.AgentRuntime.Paseo == nil {
		return invalid("review handoff requires spec.agentRuntime.paseo")
	}
	from := t.Agent.Name
	if from == to {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	id := rand.Text()
	res, err := db.ExecContext(ctx, `INSERT INTO agent_handoffs
 (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, purpose, review_id, next_attempt_at, created_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, t.ID, from, to, t.Stage, stageVersion(*t), configDigest(c), agentJSON(t.Agent), purpose, reviewID, now, now)
	if err == nil {
		stampHandoffQueue(ctx, db, res, id, purpose, from, to, t.Stage)
		// The agent holding the ticket hands it to the other one: its turn ends.
		traceTurnEnd(ctx, db, t.ID, turnEndHandedOn, time.Now())
	}
	return err
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// firstLines joins the first five lines of text, marking any that were cut.
func firstLines(text string) string {
	const n = 5
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	return strings.Join(lines, "; ")
}

func jsonList(files []string) string {
	if files == nil {
		files = []string{}
	}
	data, _ := json.Marshal(files)
	return string(data)
}
