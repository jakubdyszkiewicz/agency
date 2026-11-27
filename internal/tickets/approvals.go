package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"agency/internal/tracing"
	"agency/internal/workflow"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type Wakeup struct {
	Status   string `json:"status" yaml:"status"`
	Attempts int    `json:"attempts" yaml:"attempts"`
	Error    string `json:"error,omitempty" yaml:"error,omitempty"`
}

type HumanGate struct {
	ID                                      string     `json:"id" yaml:"id"`
	TicketID                                int64      `json:"ticket_id" yaml:"ticket_id"`
	Stage                                   string     `json:"stage" yaml:"stage"`
	To                                      string     `json:"to" yaml:"to"`
	Name                                    string     `json:"name" yaml:"name"`
	AttemptID                               string     `json:"attempt_id" yaml:"attempt_id"`
	Status                                  string     `json:"status" yaml:"status"`
	CreatedAt                               time.Time  `json:"created_at" yaml:"created_at"`
	AcceptedAt                              *time.Time `json:"accepted_at,omitempty" yaml:"accepted_at,omitempty"`
	Wakeup                                  *Wakeup    `json:"wakeup,omitempty" yaml:"wakeup,omitempty"`
	stageVersion, workflowDigest, agentJSON string
	agent                                   *Agent
}

type Acceptance struct {
	Approval HumanGate `json:"approval" yaml:"approval"`
	Changed  bool      `json:"changed" yaml:"changed"`
}

func agentJSON(agent *Agent) string     { data, _ := json.Marshal(agent); return string(data) }
func stageVersion(ticket Ticket) string { return ticket.UpdatedAt.UTC().Format(time.RFC3339Nano) }

const gateColumns = `g.id, g.ticket_id, g.stage, g.target, g.check_name, g.attempt_id, g.created_at, g.accepted_at,
g.stage_version, g.workflow_digest, g.agent, COALESCE(n.status, ''), COALESCE(n.attempts, 0), COALESCE(n.last_error, '')`
const gateTables = `human_approvals g LEFT JOIN approval_notifications n ON n.approval_id = g.id`

func scanGate(row interface{ Scan(...any) error }) (HumanGate, error) {
	var g HumanGate
	var created string
	var accepted sql.NullString
	var wakeup Wakeup
	err := row.Scan(&g.ID, &g.TicketID, &g.Stage, &g.To, &g.Name, &g.AttemptID, &created, &accepted, &g.stageVersion, &g.workflowDigest, &g.agentJSON, &wakeup.Status, &wakeup.Attempts, &wakeup.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return g, ErrNotFound
	}
	if err != nil {
		return g, err
	}
	if err := json.Unmarshal([]byte(g.agentJSON), &g.agent); err != nil {
		return g, err
	}
	g.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return g, err
	}
	g.Status = "pending"
	if accepted.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, accepted.String)
		if err != nil {
			return g, err
		}
		g.AcceptedAt, g.Status = &stamp, "accepted"
		if wakeup.Status == "" {
			wakeup.Status = "not_applicable"
		}
		g.Wakeup = &wakeup
	}
	return g, nil
}

func gateCurrent(g HumanGate, t Ticket, c workflow.Config) bool {
	return t.ArchivedAt == nil && g.Stage == t.Stage && g.stageVersion == stageVersion(t) && g.workflowDigest == configDigest(c) && g.agentJSON == agentJSON(t.Agent)
}

func currentGates(ctx context.Context, tx *sql.Tx, t Ticket, c workflow.Config) ([]HumanGate, error) {
	if t.ArchivedAt != nil {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+gateColumns+` FROM `+gateTables+` WHERE g.ticket_id = ? AND g.stage_version = ? AND g.workflow_digest = ? AND g.agent = ? ORDER BY g.created_at`, t.ID, stageVersion(t), configDigest(c), agentJSON(t.Agent))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var gates []HumanGate
	for rows.Next() {
		g, err := scanGate(rows)
		if err != nil {
			return nil, err
		}
		gates = append(gates, g)
	}
	return gates, rows.Err()
}

func (s *Store) humanGate(ctx context.Context, t Ticket, result VerificationResult, name string) (HumanGate, error) {
	ctx, span := tracing.Start(ctx, "transition.gate", trace.WithAttributes(attribute.String("agency.gate.name", name)))
	g, err := s.evaluateGate(ctx, t, result, name)
	if err == nil {
		span.SetAttributes(attribute.String("agency.approval.id", g.ID), attribute.String("agency.gate.status", g.Status))
	}
	tracing.End(span, err)
	return g, err
}

func (s *Store) evaluateGate(ctx context.Context, t Ticket, result VerificationResult, name string) (HumanGate, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return HumanGate{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO human_approvals
(id, ticket_id, stage, stage_version, target, check_name, workflow_digest, agent, attempt_id, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, rand.Text(), t.ID, t.Stage, stageVersion(t), result.To, name, result.WorkflowDigest, agentJSON(t.Agent), result.ID, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return HumanGate{}, err
	}
	g, err := scanGate(tx.QueryRowContext(ctx, `SELECT `+gateColumns+` FROM `+gateTables+` WHERE g.ticket_id = ? AND g.stage_version = ? AND g.target = ? AND g.check_name = ? AND g.workflow_digest = ? AND g.agent = ?`, t.ID, stageVersion(t), result.To, name, result.WorkflowDigest, agentJSON(t.Agent)))
	if err != nil {
		return g, err
	}
	return g, tx.Commit()
}

// Accept saves the operator decision and delivery intent in one transaction.
// It never changes the stage or asks a runtime to send before the commit.
func (s *Store) Accept(ctx context.Context, ticketID int64, approvalID string) (Acceptance, error) {
	ctx, span := tracing.Start(ctx, "gate.accept", trace.WithAttributes(attribute.String("agency.approval.id", approvalID), attribute.String(tracing.KeyActor, actorSubject(ctx))))
	return withSpan(func(traceRes Acceptance, retErr error) {
		tracing.End(span, retErr)
	}, func() (Acceptance, error) {
		if approvalID == "" {
			return Acceptance{}, invalid("approval_id is required; refresh the ticket to get its pending human gate")
		}
		ctx = s.spanScope(ctx)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return Acceptance{}, err
		}
		defer tx.Rollback()
		g, err := scanGate(tx.QueryRowContext(ctx, `SELECT `+gateColumns+` FROM `+gateTables+` WHERE g.id = ? AND g.ticket_id = ?`, approvalID, ticketID))
		if err != nil {
			return Acceptance{}, err
		}
		t, err := readTicket(ctx, tx, ticketID)
		if err != nil {
			return Acceptance{}, err
		}
		c, err := projectConfig(ctx, tx, t.Project)
		if err != nil {
			return Acceptance{}, err
		}
		current := gateCurrent(g, t, c)
		if g.Status == "accepted" {
			if current && g.Wakeup != nil && g.Wakeup.Status == "failed" {
				if _, err := tx.ExecContext(ctx, `UPDATE approval_notifications SET status = 'pending', last_error = '', next_attempt_at = ? WHERE approval_id = ? AND status = 'failed'`, time.Now().UTC().Format(time.RFC3339Nano), g.ID); err != nil {
					return Acceptance{}, err
				}
				g.Wakeup.Status = "pending"
				g.Wakeup.Error = ""
			}
			return Acceptance{Approval: g}, tx.Commit()
		}
		if !current {
			return Acceptance{}, fmt.Errorf("%w: this approval no longer matches the current stage, workflow, or worker; refresh the ticket", ErrConflict)
		}
		if err := checkTransitionIdle(ctx, tx, ticketID); err != nil {
			return Acceptance{}, err
		}
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx, `UPDATE human_approvals SET accepted_at = ? WHERE id = ? AND accepted_at IS NULL`, now.Format(time.RFC3339Nano), g.ID); err != nil {
			return Acceptance{}, err
		}
		g.AcceptedAt, g.Status = &now, "accepted"
		g.Wakeup = &Wakeup{Status: "not_applicable"}
		if g.agent != nil {
			res, err := tx.ExecContext(ctx, `INSERT INTO approval_notifications (approval_id, status, next_attempt_at) VALUES (?, 'pending', ?)`, g.ID, now.Format(time.RFC3339Nano))
			if err != nil {
				return Acceptance{}, err
			}
			stampTraceParent(ctx, tx, "approval_notifications", res)
			g.Wakeup.Status = "pending"
		}
		traceWaitEnd(ctx, tx, ticketID, "approved")
		return Acceptance{Approval: g, Changed: true}, s.commit(ctx, tx)
	})
}
