package tickets

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"awf/internal/workflow"
)

var ErrDispatchConflict = errors.New("ticket dispatch conflicts")

type Dispatch struct {
	ID      string          `json:"id"`
	Ticket  Ticket          `json:"ticket"`
	Project workflow.Config `json:"project"`
}

func (s *Store) BeginDispatch(ctx context.Context, id int64) (Dispatch, error) {
	return s.BeginDispatchWithBase(ctx, id, "")
}

// BeginDispatchWithBase reserves a dispatch and records the Git revision the
// worktree branches from; reviews diff against its merge base.
func (s *Store) BeginDispatchWithBase(ctx context.Context, id int64, base string) (Dispatch, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Dispatch{}, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return Dispatch{}, err
	}
	if err := checkProjectScope(ctx, t); err != nil {
		return Dispatch{}, err
	}
	if t.ArchivedAt != nil {
		return Dispatch{}, fmt.Errorf("%w: archived tickets cannot be dispatched", ErrDispatchConflict)
	}
	if t.Project == "" || t.Stage != "backlog" {
		return Dispatch{}, invalid("only backlog tickets with a project workflow can be dispatched")
	}
	if t.Agent != nil {
		return Dispatch{}, fmt.Errorf("%w: ticket already has an agent", ErrDispatchConflict)
	}
	config, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return Dispatch{}, err
	}
	if config.Spec.AgentRuntime == nil || config.Spec.AgentRuntime.Paseo == nil {
		return Dispatch{}, invalid("configure spec.agentRuntime (type paseo) before dispatching")
	}
	w := config.Spec.Workflows[t.Workflow]
	if _, ok := config.Agent(w.StageDefinition(w.StartStage).Agent); !ok {
		return Dispatch{}, invalid("start stage must reference a configured agent before dispatching")
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ticket_dispatches WHERE ticket_id = ? AND status IN ('preparing', 'launching')`, id).Scan(&active); err != nil {
		return Dispatch{}, err
	}
	if active > 0 {
		return Dispatch{}, fmt.Errorf("%w: an earlier dispatch is in progress or its launch outcome is unconfirmed", ErrDispatchConflict)
	}
	dispatch := Dispatch{ID: rand.Text(), Ticket: t, Project: config}
	addGuidance(&dispatch.Ticket, config)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_dispatches (id, ticket_id, status, created_at, updated_at, base_ref, dispatched_by) VALUES (?, ?, 'preparing', ?, ?, ?, ?)`, dispatch.ID, id, now, now, base, actorSubject(ctx)); err != nil {
		return Dispatch{}, err
	}
	return dispatch, tx.Commit()
}

func (s *Store) UpdateDispatch(ctx context.Context, ticketID int64, dispatchID, status, message string) error {
	if status != "launching" && status != "failed" {
		return invalid("dispatch status must be launching or failed")
	}
	if len(message) > 2000 {
		message = message[:2000]
	}
	result, err := s.db.ExecContext(ctx, `UPDATE ticket_dispatches SET status = ?, error = ?, updated_at = ? WHERE id = ? AND ticket_id = ? AND status = 'preparing'`, status, message, time.Now().UTC().Format(time.RFC3339Nano), dispatchID, ticketID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: dispatch is no longer preparing", ErrDispatchConflict)
	}
	return nil
}
