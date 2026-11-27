package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/workflow"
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
	active, err := s.activeDispatches(ctx, tx, id)
	if err != nil {
		return Dispatch{}, err
	}
	if len(active) > 0 {
		return Dispatch{}, fmt.Errorf("%w: %s", ErrDispatchConflict, active[0].blocks())
	}
	dispatch := Dispatch{ID: rand.Text(), Ticket: t, Project: config}
	addGuidance(&dispatch.Ticket, config)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	dres, err := tx.ExecContext(ctx, `INSERT INTO ticket_dispatches (id, ticket_id, status, created_at, updated_at, base_ref, dispatched_by) VALUES (?, ?, 'preparing', ?, ?, ?, ?)`, dispatch.ID, id, now, now, base, actorSubject(ctx))
	if err != nil {
		return Dispatch{}, err
	}
	stampTraceParent(ctx, tx, "ticket_dispatches", dres)
	// Own the dispatch before it is visible, so that reconciliation never sees it
	// without an owner.
	s.inflight.Store(dispatch.ID, struct{}{})
	if err := tx.Commit(); err != nil {
		s.inflight.Delete(dispatch.ID)
		return Dispatch{}, err
	}
	return dispatch, nil
}

// ReleaseDispatch ends the request's ownership of the dispatch. A dispatch that
// is still active afterwards is unconfirmed and left to reconciliation.
func (s *Store) ReleaseDispatch(dispatchID string) { s.inflight.Delete(dispatchID) }

// activeDispatch is a dispatch that blocks others for its ticket.
type activeDispatch struct {
	ID, Status, Error, HostID, WorkspaceID string
	TicketID                               int64
	Project                                string
	CreatedAt                              time.Time
	TraceParent                            string
	// InFlight is set while a live request owns the dispatch.
	InFlight bool
}

func (d activeDispatch) blocks() string {
	if d.InFlight {
		return fmt.Sprintf("dispatch %s is in progress", d.ID)
	}
	return fmt.Sprintf("dispatch %s has an unconfirmed launch outcome; Agency is reconciling it with Paseo, or archive the ticket to abandon it", d.ID)
}

const activeDispatchStatuses = `('preparing', 'launching', 'unconfirmed')`

// activeDispatches lists the ticket's dispatches that are reserved: in flight,
// or unconfirmed because no request owns them any more.
func (s *Store) activeDispatches(ctx context.Context, db dbq, ticketID int64) ([]activeDispatch, error) {
	return s.queryDispatches(ctx, db, `d.ticket_id = ? AND d.status IN `+activeDispatchStatuses, ticketID)
}

func (s *Store) queryDispatches(ctx context.Context, db dbq, where string, args ...any) ([]activeDispatch, error) {
	rows, err := db.QueryContext(ctx, `SELECT d.id, d.status, d.error, d.host_id, d.workspace_id, d.ticket_id, t.project, d.created_at, d.trace_parent FROM ticket_dispatches d JOIN tickets t ON t.id = d.ticket_id WHERE `+where+` ORDER BY d.created_at, d.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []activeDispatch
	for rows.Next() {
		var d activeDispatch
		var created string
		if err := rows.Scan(&d.ID, &d.Status, &d.Error, &d.HostID, &d.WorkspaceID, &d.TicketID, &d.Project, &created, &d.TraceParent); err != nil {
			return nil, err
		}
		if d.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, err
		}
		_, d.InFlight = s.inflight.Load(d.ID)
		d.InFlight = d.InFlight && (d.Status == "preparing" || d.Status == "launching")
		out = append(out, d)
	}
	return out, rows.Err()
}

// dispatchState is a ticket's reserved dispatch, for its status.
type dispatchState struct {
	ID       string
	InFlight bool
	Error    string
}

// attachDispatch sets the ticket's reserved dispatch.
func (s *Store) attachDispatch(ctx context.Context, db dbq, t *Ticket) error {
	t.dispatch = nil
	active, err := s.activeDispatches(ctx, db, t.ID)
	if err != nil || len(active) == 0 {
		return err
	}
	t.dispatch = &dispatchState{ID: active[0].ID, InFlight: active[0].InFlight, Error: active[0].Error}
	return nil
}

// UpdateDispatch moves a dispatch on: preparing to launching or failed, and
// launching to unconfirmed, with the error that left its outcome unknown.
func (s *Store) UpdateDispatch(ctx context.Context, ticketID int64, dispatchID, status, message string) error {
	return s.updateDispatch(ctx, ticketID, dispatchID, status, message, "", "")
}

// DispatchLaunching moves a prepared dispatch to launching and records where
// Paseo placed it, so that its workspace can be found later.
// RecordDispatchBase stores the commit the dispatch's worktree starts from.
// Reviews compare against it, not against the base ref, which can name a
// different commit in the worktree (a local branch behind its remote).
func (s *Store) RecordDispatchBase(ctx context.Context, ticketID int64, dispatchID, commit string) error {
	result, err := s.db.ExecContext(ctx, `UPDATE ticket_dispatches SET base_commit = ?, updated_at = ? WHERE id = ? AND ticket_id = ? AND status = 'preparing'`, commit, time.Now().UTC().Format(time.RFC3339Nano), dispatchID, ticketID)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: dispatch %s is no longer preparing", ErrDispatchConflict, dispatchID)
	}
	return nil
}

func (s *Store) DispatchLaunching(ctx context.Context, ticketID int64, dispatchID, hostID, workspaceID string) error {
	return s.updateDispatch(ctx, ticketID, dispatchID, "launching", "", hostID, workspaceID)
}

func (s *Store) updateDispatch(ctx context.Context, ticketID int64, dispatchID, status, message, hostID, workspaceID string) error {
	var from string
	switch status {
	case "launching", "failed":
		from = "'preparing'"
	case "unconfirmed":
		from = "'launching', 'unconfirmed'"
	default:
		return invalid("dispatch status must be launching, unconfirmed or failed")
	}
	if len(message) > 2000 {
		message = message[:2000]
	}
	query := `UPDATE ticket_dispatches SET status = ?, error = ?, updated_at = ?`
	args := []any{status, message, time.Now().UTC().Format(time.RFC3339Nano)}
	if hostID != "" || workspaceID != "" {
		query += `, host_id = ?, workspace_id = ?`
		args = append(args, hostID, workspaceID)
	}
	result, err := s.db.ExecContext(ctx, query+` WHERE id = ? AND ticket_id = ? AND status IN (`+from+`)`, append(args, dispatchID, ticketID)...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: dispatch is no longer %s", ErrDispatchConflict, strings.ReplaceAll(from, "'", ""))
	}
	return nil
}

// UnconfirmedDispatch is a dispatch that no request owns and that is not yet
// resolved: it is unconfirmed, or abandoned and waiting for its cleanup.
type UnconfirmedDispatch struct {
	Ref       agentruntime.DispatchRef
	Status    string
	Error     string
	CreatedAt time.Time
	// TraceParent is the traceparent of the dispatch span, for its reconciliation.
	TraceParent string
}

// UnconfirmedDispatches lists the dispatches that reconciliation resolves.
func (s *Store) UnconfirmedDispatches(ctx context.Context) ([]UnconfirmedDispatch, error) {
	list, err := s.queryDispatches(ctx, s.db, `d.status IN `+activeDispatchStatuses+` OR d.status = 'abandoned'`)
	if err != nil {
		return nil, err
	}
	var out []UnconfirmedDispatch
	for _, d := range list {
		if !d.InFlight {
			out = append(out, UnconfirmedDispatch{Ref: d.ref(), Status: d.Status, Error: d.Error, CreatedAt: d.CreatedAt, TraceParent: d.TraceParent})
		}
	}
	return out, nil
}

func (d activeDispatch) ref() agentruntime.DispatchRef {
	return agentruntime.DispatchRef{DispatchID: d.ID, Project: d.Project, TicketID: d.TicketID, HostID: d.HostID, WorkspaceID: d.WorkspaceID}
}

// ResolveDispatch ends an unconfirmed dispatch that no request owns: failed
// when Paseo has nothing of it, or abandoned while its workspace is archived.
// It reports false when the dispatch changed meanwhile.
func (s *Store) ResolveDispatch(ctx context.Context, d agentruntime.DispatchRef, status, message string) (bool, error) {
	if status != "abandoned" && status != "failed" && status != "unconfirmed" {
		return false, invalid("dispatch status must be unconfirmed, abandoned or failed")
	}
	if len(message) > 2000 {
		message = message[:2000]
	}
	from := `('preparing', 'launching', 'unconfirmed')`
	if status == "failed" {
		from = `('abandoned')`
	}
	if _, owned := s.inflight.Load(d.DispatchID); owned {
		return false, nil
	}
	result, err := s.db.ExecContext(ctx, `UPDATE ticket_dispatches SET status = ?, error = ?, updated_at = ? WHERE id = ? AND status IN `+from, status, message, time.Now().UTC().Format(time.RFC3339Nano), d.DispatchID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// LoadDispatch returns a ticket's dispatch as BeginDispatch did, to rebuild what
// the dispatched agent is told.
func (s *Store) LoadDispatch(ctx context.Context, ticketID int64, dispatchID string) (Dispatch, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Dispatch{}, err
	}
	defer tx.Rollback()
	var found string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM ticket_dispatches WHERE id = ? AND ticket_id = ?`, dispatchID, ticketID).Scan(&found); errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, ErrNotFound
	} else if err != nil {
		return Dispatch{}, err
	}
	t, err := readTicket(ctx, tx, ticketID)
	if err != nil {
		return Dispatch{}, err
	}
	config, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return Dispatch{}, err
	}
	d := Dispatch{ID: dispatchID, Ticket: t, Project: config}
	addGuidance(&d.Ticket, config)
	return d, nil
}
