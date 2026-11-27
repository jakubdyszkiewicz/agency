package tickets

import (
	"context"
	"database/sql"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"strings"
	"time"

	"agency/internal/github"
	"agency/internal/tracing"
	"agency/internal/workflow"
)

func pullRequestOf(ctx context.Context, db dbq, ticketID int64, id string) (*prRow, error) {
	w, err := loadPullRequest(ctx, db, `id = ? AND ticket_id = ?`, id, ticketID)
	if err != nil {
		return nil, err
	}
	return w, nil
}

// PullRequests lists the pull request watches of a ticket, oldest first.
func (s *Store) PullRequests(ctx context.Context, ticketID int64) ([]PullRequestSummary, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, ticketID)
	if err != nil {
		return nil, err
	}
	var c workflow.Config
	if t.Project != "" {
		if c, err = projectConfig(ctx, tx, t.Project); err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM pull_requests WHERE ticket_id = ? ORDER BY created_at, rowid`, ticketID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	summaries := []PullRequestSummary{}
	for _, id := range ids {
		w, err := loadPullRequest(ctx, tx, `id = ?`, id)
		if err != nil {
			return nil, err
		}
		summary, err := watchSummary(ctx, tx, t, c, w)
		if err != nil {
			return nil, err
		}
		summaries = append(summaries, *summary)
	}
	return summaries, nil
}

// PullRequest reads one watch with its observation, rounds and items.
func (s *Store) PullRequest(ctx context.Context, ticketID int64, id string) (PullRequest, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PullRequest{}, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, ticketID)
	if err != nil {
		return PullRequest{}, err
	}
	var c workflow.Config
	if t.Project != "" {
		if c, err = projectConfig(ctx, tx, t.Project); err != nil {
			return PullRequest{}, err
		}
	}
	w, err := pullRequestOf(ctx, tx, ticketID, id)
	if err != nil {
		return PullRequest{}, err
	}
	items, err := loadItems(ctx, tx, w.ID)
	if err != nil {
		return PullRequest{}, err
	}
	rounds, err := loadRounds(ctx, tx, w.ID)
	if err != nil {
		return PullRequest{}, err
	}
	pr := PullRequest{Summary: w.summary(c, t, items, rounds), CheckRuns: []github.Check{}, Rounds: rounds, Items: items}
	if w.Observation != nil && w.Observation.Checks != nil {
		pr.CheckRuns = w.Observation.Checks
	}
	return pr, nil
}

// ActivePullRequestID is the ID of the ticket's active watch, for clients that
// address it by ticket.
func (s *Store) ActivePullRequestID(ctx context.Context, ticketID int64) (string, error) {
	w, err := activeWatch(ctx, s.db, ticketID)
	if err != nil {
		return "", err
	}
	if w == nil {
		return "", fmt.Errorf("%w: ticket %d has no active pull request watch", ErrNotFound, ticketID)
	}
	return w.ID, nil
}

func (s *Store) beginPullRequestOp(ctx context.Context, ticketID int64, id string) (*sql.Tx, *prRow, Ticket, workflow.Config, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, Ticket{}, workflow.Config{}, err
	}
	fail := func(err error) (*sql.Tx, *prRow, Ticket, workflow.Config, error) {
		tx.Rollback()
		return nil, nil, Ticket{}, workflow.Config{}, err
	}
	t, err := readTicket(ctx, tx, ticketID)
	if err != nil {
		return fail(err)
	}
	if t.Project == "" {
		return fail(ErrNotFound)
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return fail(err)
	}
	w, err := pullRequestOf(ctx, tx, ticketID, id)
	if err != nil {
		return fail(err)
	}
	if t.ArchivedAt != nil {
		return fail(conflict("the ticket is archived"))
	}
	current, err := watchCurrent(ctx, tx, t, c, w)
	if err != nil {
		return fail(err)
	}
	if !current || (w.Status != PRWatching && w.Status != PREscalated && w.Status != PRClosed) {
		return fail(conflict("PR #%d is %s; this watch no longer belongs to the ticket's stage", w.Number, w.Status))
	}
	return tx, w, t, c, nil
}

// EscalatePullRequest stops the loop during a round and asks an admin to act.
// Only the stage agent may do it.
func (s *Store) EscalatePullRequest(ctx context.Context, ticketID int64, id string, a ReviewActor, message string) (PullRequestSummary, error) {
	ctx, span := tracing.Start(ctx, "pull_request.escalate", trace.WithAttributes(attribute.String("agency.pull_request.id", id), attribute.String(tracing.KeyActor, a.Subject)))
	return withSpan(func(traceRes PullRequestSummary, retErr error) {
		tracing.End(span, retErr)
	}, func() (PullRequestSummary, error) {
		message = strings.TrimSpace(message)
		if message == "" || len(message) > 20000 {
			return PullRequestSummary{}, invalid("a message of at most 20000 characters is required: say what blocks you")
		}
		tx, w, t, c, err := s.beginPullRequestOp(ctx, ticketID, id)
		if err != nil {
			return PullRequestSummary{}, err
		}
		defer tx.Rollback()
		if a.Admin || a.Agent == "" || a.Agent != w.StageAgent {
			return PullRequestSummary{}, forbidden("only the %s agent of this pull request stage can escalate", w.StageAgent)
		}
		if w.Status == PREscalated && w.RoundOpen {
			summary, err := watchSummary(ctx, tx, t, c, w)
			if err != nil {
				return PullRequestSummary{}, err
			}
			return *summary, nil
		}
		if w.Status != PRWatching || !w.RoundOpen {
			return PullRequestSummary{}, conflict("no round is open for PR #%d; Agency wakes you when it needs you", w.Number)
		}
		reason := fmt.Sprintf("PR #%d: the %s agent asks for help: %s", w.Number, w.StageAgent, shortText(message, 300))
		if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET status = 'escalated', escalation = ? WHERE id = ?`, reason, w.ID); err != nil {
			return PullRequestSummary{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pull_request_rounds SET message = CASE WHEN message = '' THEN ? ELSE message END WHERE pull_request_id = ? AND number = ?`, message, w.ID, w.Round); err != nil {
			return PullRequestSummary{}, err
		}
		w.Status, w.Escalation = PREscalated, reason
		summary, err := watchSummary(ctx, tx, t, c, w)
		if err != nil {
			return PullRequestSummary{}, err
		}
		return *summary, tx.Commit()
	})
}

// ResumePullRequest lets an admin continue an escalated watch, optionally
// granting rounds, or end the watch of a closed PR so that the stage agent
// opens a new one.
func (s *Store) ResumePullRequest(ctx context.Context, ticketID int64, id string, a ReviewActor, rounds int, message string) (PullRequestSummary, error) {
	ctx, span := tracing.Start(ctx, "pull_request.resume", trace.WithAttributes(attribute.String("agency.pull_request.id", id), attribute.String(tracing.KeyActor, a.Subject)))
	return withSpan(func(traceRes PullRequestSummary, retErr error) {
		tracing.End(span, retErr)
	}, func() (PullRequestSummary, error) {
		message = strings.TrimSpace(message)
		if rounds < 0 || rounds > workflow.MaxPullRequestRounds || len(message) > 20000 {
			return PullRequestSummary{}, invalid("rounds must be between 1 and %d and the message at most 20000 characters", workflow.MaxPullRequestRounds)
		}
		tx, w, t, c, err := s.beginPullRequestOp(ctx, ticketID, id)
		if err != nil {
			return PullRequestSummary{}, err
		}
		defer tx.Rollback()
		if !a.Admin {
			return PullRequestSummary{}, forbidden("only an admin can resume a pull request")
		}
		if err := checkTransitionIdle(ctx, tx, ticketID); err != nil {
			return PullRequestSummary{}, err
		}
		switch w.Status {
		case PREscalated:
			extra := rounds
			if extra == 0 && w.Round >= w.roundLimit(c, t) {
				extra = 1
			}
			if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET status = 'watching', escalation = '', extra_rounds = extra_rounds + ?, round_open = 0, resume_message = ?, resume_by = ?, next_poll_at = NULL WHERE id = ?`,
				extra, message, a.Subject, w.ID); err != nil {
				return PullRequestSummary{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE pull_request_rounds SET submitted_at = COALESCE(submitted_at, ?) WHERE pull_request_id = ? AND number = ?`, timeText(time.Now().UTC()), w.ID, w.Round); err != nil {
				return PullRequestSummary{}, err
			}
			w.Status, w.Escalation, w.ExtraRounds, w.RoundOpen, w.ResumeMessage, w.ResumeBy = PRWatching, "", w.ExtraRounds+extra, false, message, a.Subject
		case PRClosed:
			if err := pendingHandoff(ctx, tx, ticketID); err != nil {
				return PullRequestSummary{}, err
			}
			if err := abandonWatch(ctx, tx, w, "The PR was closed and an admin asked the agent to start over"); err != nil {
				return PullRequestSummary{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET resume_message = ?, resume_by = ? WHERE id = ?`, message, a.Subject, w.ID); err != nil {
				return PullRequestSummary{}, err
			}
			w.Status, w.ResumeMessage, w.ResumeBy = PRAbandoned, message, a.Subject
			if err := wake(ctx, tx, t, c, w, "pull_request"); err != nil {
				return PullRequestSummary{}, err
			}
		default:
			return PullRequestSummary{}, conflict("PR #%d is %s: only an escalated or closed pull request can be resumed", w.Number, w.Status)
		}
		summary, err := watchSummary(ctx, tx, t, c, w)
		if err != nil {
			return PullRequestSummary{}, err
		}
		if err := tx.Commit(); err != nil {
			return PullRequestSummary{}, err
		}
		s.WakePullRequests()
		return *summary, nil
	})
}

// HasPullRequestStages reports whether any applied project has a pull request
// stage, for startup warnings.
func (s *Store) HasPullRequestStages(ctx context.Context) (bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT config FROM projects`)
	if err != nil {
		return false, err
	}
	var configs []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return false, err
		}
		configs = append(configs, raw)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, raw := range configs {
		c, err := decodeStoredProject(raw)
		if err != nil {
			continue
		}
		for _, w := range c.Spec.Workflows {
			for _, stage := range w.Stages {
				if stage.PullRequest != nil {
					return true, nil
				}
			}
		}
	}
	return false, nil
}
