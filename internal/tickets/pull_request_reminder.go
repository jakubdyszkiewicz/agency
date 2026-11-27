package tickets

import (
	"agency/internal/tracing"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"log/slog"
	"strings"
	"time"

	"agency/internal/agentstate"
)

// purposePullRequestOpen marks the wake-up that tells the stage agent of a
// pull-request stage to open the PR (round 0). When the same named agent runs
// the stage before, entering the stage sends no handoff, and before the PR is
// opened there is no watch whose rounds could wake the agent.
const purposePullRequestOpen = "pull_request_open"

// notReminder excludes round-0 reminders from the checks that hold back an
// agent's own transition: the reminder asks the agent to do exactly that.
const notReminder = ` AND purpose <> '` + purposePullRequestOpen + `'`

// SetIdleGrace sets how long an agent must be idle in a pull-request stage
// before Agency reminds it to open the PR; it matches the server's idle grace.
func (s *Store) SetIdleGrace(d time.Duration) { s.idleGrace = d }

func (s *Store) graceOrDefault() time.Duration {
	if s.idleGrace > 0 {
		return s.idleGrace
	}
	return IdleGrace
}

// stageEntryTime is when the ticket last entered its current stage, or the
// zero time when no transition is recorded.
func stageEntryTime(ctx context.Context, db dbq, ticketID int64, stage string) (time.Time, error) {
	var entered sql.NullString
	err := db.QueryRowContext(ctx, `SELECT created_at FROM ticket_transitions WHERE ticket_id = ? AND to_stage = ? ORDER BY id DESC LIMIT 1`, ticketID, stage).Scan(&entered)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return parseTime(entered.String)
}

// entryWatchExists reports whether a watch was created in the ticket's
// current visit to the stage.
func entryWatchExists(ctx context.Context, db dbq, ticketID int64, stage string, entered time.Time) (bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT created_at FROM pull_requests WHERE ticket_id = ? AND stage = ?`, ticketID, stage)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var stamp string
		if err := rows.Scan(&stamp); err != nil {
			return false, err
		}
		at, err := parseTime(stamp)
		if err != nil {
			return false, err
		}
		if !at.Before(entered) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// entryReminded reports whether a reminder that counts was created in the
// ticket's current visit to the stage. A reminder canceled before any delivery
// attempt does not count: its recipient never saw it.
func entryReminded(ctx context.Context, db dbq, ticketID int64, stage string, entered time.Time) (bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT created_at FROM agent_handoffs WHERE ticket_id = ? AND stage = ? AND purpose = ?
 AND (status IN ('pending', 'delivering', 'failed', 'sent') OR attempts > 0)`, ticketID, stage, purposePullRequestOpen)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var stamp string
		if err := rows.Scan(&stamp); err != nil {
			return false, err
		}
		at, err := parseTime(stamp)
		if err != nil {
			return false, err
		}
		if !at.Before(entered) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// loadReminded sets whether the latest stage handoff is this visit's round-0
// reminder, for the status reason.
func loadReminded(ctx context.Context, db dbq, t *Ticket, h AgentHandoff) error {
	t.reminded = false
	if h.Purpose != purposePullRequestOpen || h.Stage != t.Stage {
		return nil
	}
	entered, err := stageEntryTime(ctx, db, t.ID, t.Stage)
	if err != nil {
		return err
	}
	t.reminded, err = entryReminded(ctx, db, t.ID, t.Stage, entered)
	return err
}

// remindPullRequests queues one round-0 reminder for every ticket whose stage
// agent stopped in a pull-request stage without opening the PR.
func (s *Store) remindPullRequests(ctx context.Context) error {
	if s.observe == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id FROM tickets t JOIN ticket_agents a ON a.ticket_id = t.id AND a.released_at IS NULL
 WHERE t.archived_at IS NULL AND t.project <> '' AND t.stage NOT IN ('backlog', 'done') AND a.runtime = 'paseo' AND a.workspace_id <> '' ORDER BY t.id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var firstErr error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.remindPullRequest(ctx, id); err != nil {
			// Failed reminders are otherwise only in slog, and only the first.
			_, span := s.trace.Continue(ctx, id, s.TraceParent(ctx, id, TraceCaller{}), "pull_request.remind")
			tracing.End(span, err)
			if firstErr == nil {
				firstErr = fmt.Errorf("ticket %d: %w", id, err)
			}
		}
	}
	return firstErr
}

func (s *Store) remindPullRequest(ctx context.Context, id int64) (retErr error) {
	s.handoffMu.Lock()
	defer s.handoffMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil || t.Agent == nil || t.ArchivedAt != nil {
		return err
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return err
	}
	if _, ok := pullRequestConfig(c, t, t.Stage); !ok {
		return nil
	}
	stageAgent := assignedAgentName(t, c)
	if t.Agent.Runtime != "paseo" || t.Agent.WorkspaceID == "" || stageAgent == "" || t.Agent.Name != stageAgent {
		return nil
	}
	o, ok := s.observe(t.Agent.AgentID)
	if !ok || (o.State != agentstate.Idle && o.State != agentstate.Closed) || len(o.PendingPermissions) > 0 || time.Since(o.Since) < s.graceOrDefault() {
		return nil
	}
	// Something else is in progress or waiting on a person: the reminder
	// would interleave with it.
	var busy int
	if err := tx.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM transition_attempts WHERE ticket_id = ?1 AND status = 'running') +
 (SELECT count(*) FROM agent_handoffs WHERE ticket_id = ?1 AND status IN ('pending', 'delivering', 'failed')`+notReminder+`) +
 (SELECT count(*) FROM ticket_questions WHERE ticket_id = ?1 AND status IN ('open', 'escalated'))`, id).Scan(&busy); err != nil {
		return err
	}
	if busy > 0 {
		return nil
	}
	gates, err := currentGates(ctx, tx, t, c)
	if err != nil {
		return err
	}
	for _, g := range gates {
		if g.Status == "pending" {
			return nil
		}
	}
	if err := attachReview(ctx, tx, &t, c); err != nil {
		return err
	}
	if t.Review != nil && t.Review.active() {
		return nil
	}
	entered, err := stageEntryTime(ctx, tx, id, t.Stage)
	if err != nil {
		return err
	}
	if watched, err := entryWatchExists(ctx, tx, id, t.Stage, entered); err != nil || watched {
		return err
	}
	if reminded, err := entryReminded(ctx, tx, id, t.Stage, entered); err != nil || reminded {
		return err
	}
	now := timeText(time.Now().UTC())
	handoffID := rand.Text()
	// The pass records a span only for a ticket it reminds.
	ctx, remind := s.trace.Continue(ctx, id, s.parentWithin(ctx, tx, id, TraceCaller{Agent: stageAgent}), "pull_request.remind", trace.WithAttributes(attribute.String(tracing.KeyStage, t.Stage), attribute.String(tracing.KeyAgentName, stageAgent)))
	defer func() { tracing.End(remind, retErr) }()
	res, err := tx.ExecContext(ctx, `INSERT INTO agent_handoffs
 (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, agent_id, purpose, pull_request_id, next_attempt_at, created_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?)`, handoffID, id, stageAgent, stageAgent, t.Stage, stageVersion(t), configDigest(c), agentJSON(t.Agent), t.Agent.AgentID, purposePullRequestOpen, now, now)
	if err != nil {
		return err
	}
	stampHandoffQueue(ctx, tx, res, handoffID, purposePullRequestOpen, stageAgent, stageAgent, t.Stage)
	slog.Info("reminding the agent to open the pull request", "ticket", id, "stage", t.Stage)
	return tx.Commit()
}

// pullRequestOpenCurrent reports whether a queued reminder still makes sense:
// no watch has started in this visit to the stage.
func pullRequestOpenCurrent(ctx context.Context, db dbq, j HandoffJob) (bool, error) {
	entered, err := stageEntryTime(ctx, db, j.Ticket.ID, j.Ticket.Stage)
	if err != nil {
		return false, err
	}
	watched, err := entryWatchExists(ctx, db, j.Ticket.ID, j.Ticket.Stage, entered)
	return !watched, err
}

// pullRequestOpenMessage is the round-0 wake-up: the stage instructions for
// an agent that stopped before opening the PR.
func pullRequestOpenMessage(j HandoffJob, t Ticket) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Agency reminder %s: you are the named agent %s for ticket %d, stage %s, and no pull request has been opened yet.\n", j.ID, j.ToAgent, t.ID, t.Stage)
	fmt.Fprintf(&b, "Before doing any work, run:\nagency ticket show %d\n", t.ID)
	fmt.Fprintf(&b, "Confirm agent.agent_id is %s (your assigned session ID) and stage is %s. If either differs, stop: this reminder is stale. If Agency already watches a PR for this stage, do nothing and end your turn.\n\n", j.AgentID, t.Stage)
	fmt.Fprintf(&b, "Ticket: %s\n%s\n\n", t.Title, t.Description)
	fmt.Fprintf(&b, "Stage instructions:\n%s\n\n", t.Prompt)
	fmt.Fprintf(&b, "Open the PR as the stage instructions describe, then run agency ticket transition %d and end your turn. Agency starts watching the PR and wakes you when it needs you.\n", t.ID)
	b.WriteString(TransitionGuidance(t.ID))
	b.WriteString("\n")
	return b.String()
}
