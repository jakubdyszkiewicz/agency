package tickets

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"awf/internal/agentruntime"
)

type ApprovalNotifier func(context.Context, Agent, string) error

// DeliverApprovalNotifications leases one durable delivery. Failed or interrupted
// sends are retried; approval IDs in messages let workers tolerate duplicates.
func (s *Store) DeliverApprovalNotifications(ctx context.Context, notify ApprovalNotifier) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var approvalID string
	err = tx.QueryRowContext(ctx, `SELECT approval_id FROM approval_notifications WHERE
((status = 'pending' OR status = 'failed') AND next_attempt_at <= ?) OR (status = 'sending' AND lease_until <= ?)
ORDER BY next_attempt_at LIMIT 1`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)).Scan(&approvalID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	g, err := scanGate(tx.QueryRowContext(ctx, `SELECT `+gateColumns+` FROM `+gateTables+` WHERE g.id = ?`, approvalID))
	if err != nil {
		return err
	}
	t, err := readTicket(ctx, tx, g.TicketID)
	if err != nil {
		return err
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return err
	}
	if g.Status != "accepted" || g.agent == nil || !gateCurrent(g, t, c) {
		_, err := tx.ExecContext(ctx, `UPDATE approval_notifications SET status = 'canceled', last_error = 'Ticket stage, workflow, or worker changed before delivery' WHERE approval_id = ?`, g.ID)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err = tx.ExecContext(ctx, `UPDATE approval_notifications SET status = 'sending', attempts = attempts + 1, lease_until = ? WHERE approval_id = ?`, now.Add(2*time.Minute).Format(time.RFC3339Nano), g.ID)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	message := fmt.Sprintf("AWF human approval %s was accepted for ticket %d, stage %s, check %s, transition to %s.\n\nThe decision is saved in AWF. Acceptance did not move the ticket. Use the AWF server configured for this assignment. Read `awf ticket show %d` and confirm it is still assigned to your agent. If the assignment changed, stop. If this is still your current stage, retry:\n\nawf ticket transition --to %s %d\n\nFollow the response and any remaining checks. If the ticket has already advanced, do not repeat earlier work. This notification may be delivered more than once; approval ID %s identifies the same decision.", g.ID, g.TicketID, g.Stage, g.Name, g.To, g.TicketID, g.To, g.TicketID, g.ID)
	sendCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	if notify == nil {
		notify = func(ctx context.Context, agent Agent, message string) error {
			return (agentruntime.Paseo{}).Notify(ctx, agent.HostID, agent.AgentID, message)
		}
	}
	sendErr := notify(sendCtx, *g.agent, message)
	cancel()
	status, detail := "sent", ""
	if sendErr != nil {
		status, detail = "failed", sendErr.Error()
		if len(detail) > 2000 {
			detail = detail[:2000]
		}
	}
	attempts := g.Wakeup.Attempts + 1
	backoff := time.Duration(1<<min(attempts, 6)) * time.Second
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	_, err = s.db.ExecContext(finishCtx, `UPDATE approval_notifications SET status = ?, last_error = ?, next_attempt_at = ?, lease_until = '' WHERE approval_id = ? AND status = 'sending'`, status, strings.TrimSpace(detail), time.Now().UTC().Add(backoff).Format(time.RFC3339Nano), g.ID)
	return err
}

func (s *Store) RunApprovalNotifications(ctx context.Context, serverURL ...string) {
	var notify ApprovalNotifier
	if len(serverURL) > 0 {
		notify = func(ctx context.Context, a Agent, message string) error {
			id := fmt.Sprintf("approval-%x", sha256.Sum256([]byte(message)))
			return (agentruntime.Paseo{}).NotifyWithCLI(ctx, a.HostID, a.AgentID, id, serverURL[0], message)
		}
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.DeliverApprovalNotifications(ctx, notify); err != nil && ctx.Err() == nil {
			slog.Error("approval notification delivery", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
