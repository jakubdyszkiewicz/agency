package tickets

import (
	"agency/internal/tracing"
	"context"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"strings"
	"time"
)

var ErrAgentConflict = errors.New("ticket agent association conflicts")

type Agent struct {
	Name        string    `json:"name,omitempty" yaml:"name,omitempty"`
	Runtime     string    `json:"runtime" yaml:"runtime"`
	HostID      string    `json:"host_id" yaml:"host_id"`
	WorkspaceID string    `json:"workspace_id,omitempty" yaml:"workspace_id,omitempty"`
	AgentID     string    `json:"agent_id" yaml:"agent_id"`
	ClaimedAt   time.Time `json:"claimed_at" yaml:"claimed_at"`
}

type ClaimInput struct {
	Runtime       string `json:"runtime"`
	HostID        string `json:"host_id"`
	WorkspaceID   string `json:"workspace_id,omitempty"`
	AgentID       string `json:"agent_id"`
	Handoff       bool   `json:"handoff,omitempty"`
	DispatchID    string `json:"dispatch_id,omitempty"`
	AuthSessionID string `json:"-"`
}

func (in ClaimInput) Validate() error {
	if in.Runtime != "paseo" {
		return invalid("runtime must be paseo")
	}
	for name, value := range map[string]string{"host_id": in.HostID, "agent_id": in.AgentID} {
		if strings.TrimSpace(value) == "" || strings.TrimSpace(value) != value || len(value) > 256 {
			return invalid("%s must be a nonempty ID of at most 256 characters without surrounding whitespace", name)
		}
	}
	if strings.TrimSpace(in.WorkspaceID) != in.WorkspaceID || len(in.WorkspaceID) > 256 {
		return invalid("invalid workspace_id")
	}
	return nil
}

func (s *Store) Claim(ctx context.Context, id int64, in ClaimInput) (Ticket, error) {
	ctx, span := tracing.Start(ctx, "ticket.claim", trace.WithAttributes(attribute.String(tracing.KeyAgentName, in.Runtime)))
	return withSpan(func(traceRes Ticket, retErr error) {
		tracing.End(span, retErr)
	}, func() (Ticket, error) {
		if err := in.Validate(); err != nil {
			return Ticket{}, err
		}
		ctx = s.spanScope(ctx)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return Ticket{}, err
		}
		defer tx.Rollback()
		t, err := readTicket(ctx, tx, id)
		if err != nil {
			return Ticket{}, err
		}
		if t.ArchivedAt != nil {
			return Ticket{}, fmt.Errorf("%w: archived tickets cannot be reassigned", ErrConflict)
		}
		if err := checkTransitionIdle(ctx, tx, id); err != nil {
			return Ticket{}, err
		}
		if err := pendingHandoff(ctx, tx, id); err != nil {
			return Ticket{}, err
		}
		var reservation string
		rows, err := tx.QueryContext(ctx, `SELECT id FROM ticket_dispatches WHERE ticket_id = ? AND status IN ('preparing', 'launching', 'unconfirmed')`, id)
		if err != nil {
			return Ticket{}, err
		}
		if rows.Next() {
			err = rows.Scan(&reservation)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return Ticket{}, err
		}
		if reservation != "" && (in.DispatchID != reservation || t.Stage != "backlog") {
			return Ticket{}, fmt.Errorf("%w: ticket has a reserved dispatch", ErrAgentConflict)
		}
		if t.Project != "" {
			config, err := projectConfig(ctx, tx, t.Project)
			if err != nil {
				return Ticket{}, err
			}
			addGuidance(&t, config)
		}
		if t.Agent != nil {
			if t.Agent.Runtime == in.Runtime && t.Agent.HostID == in.HostID && t.Agent.AgentID == in.AgentID && (in.WorkspaceID == "" || t.Agent.WorkspaceID == in.WorkspaceID) {
				return t, nil
			}
			if !in.Handoff {
				return Ticket{}, fmt.Errorf("%w: ticket %d is already linked to %s on %s; use an explicit handoff to replace it", ErrAgentConflict, id, t.Agent.AgentID, t.Agent.HostID)
			}
		}
		name := ""
		if t.Project != "" {
			c, err := projectConfig(ctx, tx, t.Project)
			if err != nil {
				return Ticket{}, err
			}
			name = assignedAgentName(t, c)
		}
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx, `UPDATE ticket_agents SET released_at = ? WHERE ticket_id = ? AND released_at IS NULL`, now.Format(time.RFC3339Nano), id); err != nil {
			return Ticket{}, err
		}
		if err := cancelCollaboration(ctx, tx, id, "ticket agent replaced"); err != nil {
			return Ticket{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_agents (ticket_id, runtime, host_id, workspace_id, agent_id, claimed_at, name, auth_session_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, in.Runtime, in.HostID, in.WorkspaceID, in.AgentID, now.Format(time.RFC3339Nano), name, in.AuthSessionID); err != nil {
			return Ticket{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET updated_at = ? WHERE id = ?`, now.Format(time.RFC3339Nano), id); err != nil {
			return Ticket{}, err
		}
		t.Agent = &Agent{Name: name, Runtime: in.Runtime, HostID: in.HostID, WorkspaceID: in.WorkspaceID, AgentID: in.AgentID, ClaimedAt: now}
		t.UpdatedAt = now
		if _, err := tx.ExecContext(ctx, `UPDATE reviews SET status = 'canceled', finished_at = ? WHERE ticket_id = ? AND status IN ('reviewing', 'changes_requested', 'escalated')`, now.Format(time.RFC3339Nano), id); err != nil {
			return Ticket{}, err
		}
		if reservation != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE ticket_dispatches SET status = 'launched', updated_at = ? WHERE id = ?`, now.Format(time.RFC3339Nano), reservation); err != nil {
				return Ticket{}, err
			}
		}
		turnReason := turnStartClaim
		if reservation != "" {
			turnReason = turnStartDispatch
			// A dispatched agent works in the workflow's first stage, not in backlog.
			// The backlog -> first transition runs no checks, gates or review, and the
			// start stage's agent is the one dispatched, so no handoff is queued.
			if t.Project != "" {
				c, err := projectConfig(ctx, tx, t.Project)
				if err != nil {
					return Ticket{}, err
				}
				if first := c.Spec.Workflows[t.Workflow].StartStage; first != "" && first != t.Stage {
					if _, err := tx.ExecContext(ctx, `UPDATE tickets SET stage = ? WHERE id = ?`, first, id); err != nil {
						return Ticket{}, err
					}
					if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_transitions (ticket_id, from_stage, to_stage, created_at) VALUES (?, ?, ?, ?)`, id, t.Stage, first, now.Format(time.RFC3339Nano)); err != nil {
						return Ticket{}, err
					}
					t.PreviousStage = t.Stage
					traceStageChange(ctx, tx, t, c, first, "dispatched", now)
					t.Stage = first
				}
			}
		}
		traceTurnStart(ctx, tx, turnStart{Ticket: id, Agent: *t.Agent, Session: in.AuthSessionID, Reason: turnReason, StartedBy: tracing.SpanContext(ctx)})
		if t.Project != "" {
			c, err := projectConfig(ctx, tx, t.Project)
			if err != nil {
				return Ticket{}, err
			}
			addGuidance(&t, c)
		}
		return t, s.commit(ctx, tx)
	})
}

const ticketColumns = `t.id, t.title, t.description, t.project, t.workflow, t.stage, t.created_at, t.updated_at, t.archived_at,
 a.name, a.runtime, a.host_id, a.workspace_id, a.agent_id, a.claimed_at, t.created_by`
const ticketTables = `tickets t LEFT JOIN ticket_agents a ON a.ticket_id = t.id AND a.released_at IS NULL`

// AuthAgent resolves an authenticated session to the current runtime agent.
func (s *Store) AuthAgent(ctx context.Context, ticketID int64, project, agentName, sessionID string) (string, error) {
	if sessionID == "" || project == "" || agentName == "" {
		return "", ErrAgentConflict
	}
	var runtimeID string
	err := s.db.QueryRowContext(ctx, `SELECT a.agent_id FROM ticket_agents a JOIN tickets t ON t.id=a.ticket_id WHERE t.id=? AND t.project=? AND t.archived_at IS NULL AND a.name=? AND a.auth_session_id=? AND a.released_at IS NULL`, ticketID, project, agentName, sessionID).Scan(&runtimeID)
	if err != nil {
		return "", ErrAgentConflict
	}
	return runtimeID, nil
}
