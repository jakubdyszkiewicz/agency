package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
)

type ApprovalNotifier func(context.Context, Agent, string) error

// DeliverApprovalNotifications leases one durable delivery. Failed or interrupted
// sends are retried; approval IDs in messages let workers tolerate duplicates.
func (s *Store) DeliverApprovalNotifications(ctx context.Context, notify ApprovalNotifier) error {
	ctx = s.spanScope(ctx)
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
		var traceParent string
		_ = tx.QueryRowContext(ctx, `SELECT trace_parent FROM approval_notifications WHERE approval_id = ?`, g.ID).Scan(&traceParent)
		_, cspan := s.deliverySpan(ctx, g.TicketID, traceParent, "approval.notify", 0, attribute.String("agency.approval.id", g.ID))
		cspan.SetAttributes(attribute.String(tracing.KeyDeliveryOutcome, "canceled"))
		tracing.End(cspan, nil)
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
	// The decision wakes the agent that waited for it: a new turn, unless one is open.
	// A stage or review handoff pending for the ticket means another agent is about to hold it.
	startedTurn := false
	var pending int
	_ = tx.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs WHERE ticket_id=? AND status IN ('pending','delivering','failed') AND `+stageHandoffPurposes+notReminder, g.TicketID).Scan(&pending)
	if pending == 0 {
		startedTurn = traceTurnStart(ctx, tx, turnStart{Ticket: g.TicketID, Agent: *g.agent, Session: agentSessionOf(ctx, tx, g.TicketID, g.agent.AgentID),
			Reason: turnStartWakeup, WakeReason: "approval", StartedBy: tracing.SpanContext(ctx)})
	}
	if err := s.commit(ctx, tx); err != nil {
		return err
	}

	message := fmt.Sprintf("Agency human approval %s was accepted for ticket %d, stage %s, check %s, transition to %s.\n\nThe decision is saved in Agency. Acceptance did not move the ticket. Read `agency ticket show %d` and confirm it is still assigned to your agent. If the assignment changed, stop. If this is still your current stage, retry:\n\nagency ticket transition %d\n\nFollow the response and any remaining checks. If the ticket has already advanced, do not repeat earlier work. This notification may be delivered more than once; approval ID %s identifies the same decision.", g.ID, g.TicketID, g.Stage, g.Name, g.To, g.TicketID, g.TicketID, g.ID)
	var traceParent string
	_ = s.db.QueryRowContext(ctx, `SELECT trace_parent FROM approval_notifications WHERE approval_id = ?`, g.ID).Scan(&traceParent)
	spanCtx, span := s.deliverySpan(ctx, g.TicketID, traceParent, "approval.notify", g.Wakeup.Attempts+1,
		attribute.String("agency.approval.id", g.ID), attribute.String(tracing.KeyAgentName, g.agent.Name))
	span.SetAttributes(tracing.PaseoAgent(g.agent.HostID, g.agent.WorkspaceID, g.agent.AgentID)...)
	sendCtx, cancel := context.WithTimeout(spanCtx, 30*time.Second)
	if notify == nil {
		notify = func(ctx context.Context, agent Agent, message string) error {
			return (agentruntime.Paseo{}).Notify(ctx, agent.HostID, agent.AgentID, message)
		}
	}
	sendErr := notify(sendCtx, *g.agent, message)
	cancel()
	if sendErr == nil && !startedTurn {
		s.traceWake(ctx, g.TicketID, g.agent.AgentID, attribute.String("agency.approval.id", g.ID))
	}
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
	outcome := "sent"
	if sendErr != nil {
		outcome = "retry"
	}
	endDelivery(span, outcome, sendErr, backoff, err)
	return err
}

func (s *Store) RunApprovalNotifications(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.DeliverApprovalNotifications(ctx, nil); err != nil && ctx.Err() == nil {
			slog.Error("approval notification delivery", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
