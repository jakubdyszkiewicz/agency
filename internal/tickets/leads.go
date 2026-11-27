package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"agency/internal/agentstate"
	"agency/internal/workflow"
)

// ErrLeadConflict reports that the project already has a lead session.
var ErrLeadConflict = errors.New("project lead conflicts")

// ErrNoLead reports that the project has no running lead session to act on.
var ErrNoLead = errors.New("no lead is running")

const (
	LeadPreparing = "preparing"
	LeadLaunching = "launching"
	LeadActive    = "active"
	LeadFailed    = "failed"
	LeadEnded     = "ended"
)

// LeadSession is one run of a project's lead: its Paseo agent and credential.
type LeadSession struct {
	ID          string     `json:"id"`
	Project     string     `json:"project"`
	AgentName   string     `json:"agent_name"`
	Status      string     `json:"status"`
	Runtime     string     `json:"runtime"`
	HostID      string     `json:"host_id"`
	WorkspaceID string     `json:"workspace_id"`
	AgentID     string     `json:"agent_id"`
	Error       string     `json:"error,omitempty"`
	StartedBy   string     `json:"started_by"`
	CreatedAt   time.Time  `json:"created_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	EndedBy     string     `json:"ended_by,omitempty"`
	// ServerURL is the Agency URL the lead was started with. Workers the lead
	// dispatches get it; a lead cannot choose another.
	ServerURL string `json:"-"`
}

// LeadState is the lead of one project with its latest observation.
type LeadState struct {
	Project    string                  `json:"project"`
	Configured bool                    `json:"configured"`
	Session    *LeadSession            `json:"session,omitempty"`
	AgentState *agentstate.Observation `json:"agent_state,omitempty"`
	Recent     []LeadSession           `json:"recent,omitempty"`
}

const leadColumns = `id, project, agent_name, status, runtime, host_id, workspace_id, agent_id, error, started_by, created_at, ended_at, ended_by, server_url`

func scanLead(row interface{ Scan(...any) error }) (LeadSession, error) {
	var l LeadSession
	var created string
	var ended sql.NullString
	err := row.Scan(&l.ID, &l.Project, &l.AgentName, &l.Status, &l.Runtime, &l.HostID, &l.WorkspaceID, &l.AgentID, &l.Error, &l.StartedBy, &created, &ended, &l.EndedBy, &l.ServerURL)
	if err != nil {
		return l, err
	}
	if l.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return l, err
	}
	if ended.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, ended.String)
		if err != nil {
			return l, err
		}
		l.EndedAt = &stamp
	}
	return l, nil
}

func currentLead(ctx context.Context, db dbq, project string) (*LeadSession, error) {
	l, err := scanLead(db.QueryRowContext(ctx, `SELECT `+leadColumns+` FROM lead_sessions WHERE project = ? AND status IN ('preparing','launching','active')`, project))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// activeLead is the lead that can receive questions and messages now.
func activeLead(ctx context.Context, db dbq, project string) (*LeadSession, error) {
	l, err := currentLead(ctx, db, project)
	if err != nil || l == nil || l.Status != LeadActive {
		return nil, err
	}
	return l, nil
}

func leadConfigured(c workflow.Config) bool { return c.Spec.Lead != nil }

// LeadReservation is a lead session reserved for a launch.
type LeadReservation struct {
	Session  LeadSession
	Project  workflow.Config
	Replaced *LeadSession
}

// ReserveLead reserves the project's only lead session, recording the server
// URL its workers will get. A current session is ended first when replace is
// set, and the call fails with ErrLeadConflict otherwise.
func (s *Store) ReserveLead(ctx context.Context, project, startedBy, serverURL string, replace bool) (LeadReservation, error) {
	var r LeadReservation
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	config, err := projectConfig(ctx, tx, project)
	if err != nil {
		return r, err
	}
	if config.Spec.Lead == nil {
		return r, invalid("project %q has no spec.lead", project)
	}
	if rt := config.Spec.AgentRuntime; rt == nil || rt.Paseo == nil {
		return r, invalid("configure spec.agentRuntime (type paseo) before starting the lead")
	}
	now := time.Now().UTC()
	current, err := currentLead(ctx, tx, project)
	if err != nil {
		return r, err
	}
	if current != nil {
		if !replace {
			return r, fmt.Errorf("%w: project %q already has a lead session (%s); use --replace to end it and start a new one", ErrLeadConflict, project, current.Status)
		}
		if err := endLead(ctx, tx, *current, startedBy, false, now); err != nil {
			return r, err
		}
		current.Status, current.EndedAt, current.EndedBy = LeadEnded, &now, startedBy
		r.Replaced = current
	}
	r.Session = LeadSession{ID: rand.Text(), Project: project, AgentName: config.Spec.Lead.Agent, Status: LeadPreparing, Runtime: "paseo", StartedBy: startedBy, CreatedAt: now, ServerURL: serverURL}
	if _, err := tx.ExecContext(ctx, `INSERT INTO lead_sessions (id, project, agent_name, status, runtime, started_by, created_at, server_url) VALUES (?, ?, ?, ?, 'paseo', ?, ?, ?)`,
		r.Session.ID, project, r.Session.AgentName, LeadPreparing, startedBy, now.Format(time.RFC3339Nano), serverURL); err != nil {
		return r, err
	}
	r.Project = config
	return r, tx.Commit()
}

// MarkLeadLaunching records the workspace before the agent is launched.
func (s *Store) MarkLeadLaunching(ctx context.Context, id, hostID, workspaceID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE lead_sessions SET status = 'launching', host_id = ?, workspace_id = ? WHERE id = ? AND status = 'preparing'`, hostID, workspaceID, id)
	return exactlyOne(res, err, "lead session is no longer preparing")
}

// FailLead releases a reservation whose preparation failed. Worker messages
// held for the lead that did not start go to the admin; the next lead to start
// receives them.
func (s *Store) FailLead(ctx context.Context, id, message string) error {
	if len(message) > 2000 {
		message = message[:2000]
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var project string
	err = tx.QueryRowContext(ctx, `SELECT project FROM lead_sessions WHERE id = ? AND status IN ('preparing','launching')`, id).Scan(&project)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE lead_sessions SET status = 'failed', error = ?, ended_at = ? WHERE id = ?`, message, time.Now().UTC().Format(time.RFC3339Nano), id); err != nil {
		return err
	}
	if err := unrouteLeadMessages(ctx, tx, project); err != nil {
		return err
	}
	return tx.Commit()
}

func exactlyOne(res sql.Result, err error, message string) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: %s", ErrLeadConflict, message)
	}
	return nil
}

// ActivateLead makes a launched agent the project's lead and queues the
// unanswered questions and undelivered worker messages for it.
func (s *Store) ActivateLead(ctx context.Context, id, hostID, workspaceID, agentID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var project string
	res, err := tx.ExecContext(ctx, `UPDATE lead_sessions SET status = 'active', host_id = ?, workspace_id = ?, agent_id = ? WHERE id = ? AND status = 'launching'`, hostID, workspaceID, agentID, id)
	if err := exactlyOne(res, err, "lead session ended before it was activated"); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT project FROM lead_sessions WHERE id = ?`, id).Scan(&project); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// A send still in flight to a previous session reaches an agent that is no
	// longer the lead. Cancel it so the new lead gets its own delivery; a late
	// result cannot overwrite the cancellation, because finishing a send
	// requires the row to still be sending.
	if _, err := tx.ExecContext(ctx, `UPDATE lead_notifications SET status = 'canceled', last_error = 'The project lead was replaced', lease_until = ''
 WHERE status = 'sending' AND lead_session_id <> ? AND kind IN ('question','message') AND (
 question_id IN (SELECT q.id FROM ticket_questions q JOIN tickets t ON t.id = q.ticket_id WHERE q.status = 'open' AND t.project = ?)
 OR message_id IN (SELECT m.id FROM ticket_messages m JOIN tickets t ON t.id = m.ticket_id WHERE m.status = 'pending' AND m.direction = 'to_lead' AND t.project = ?))`, id, project, project); err != nil {
		return err
	}
	// A retro notice in flight to the previous session is not repeated to it:
	// its retros join the project's open batch for the new lead.
	rows, err := tx.QueryContext(ctx, `SELECT id FROM lead_notifications WHERE kind = 'retro' AND project = ? AND status = 'sending' AND lead_session_id <> ?`, project, id)
	if err != nil {
		return err
	}
	var inFlight []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		inFlight = append(inFlight, n)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, n := range inFlight {
		if err := requeueRetroNotice(ctx, tx, n, "The project lead was replaced", time.Now().UTC()); err != nil {
			return err
		}
	}
	// Every open question goes to the new lead, including ones its predecessor
	// already received; skip those that still have a delivery in flight.
	if _, err := tx.ExecContext(ctx, `INSERT INTO lead_notifications (id, kind, question_id, status, next_attempt_at)
 SELECT lower(hex(randomblob(16))), 'question', q.id, 'pending', ? FROM ticket_questions q JOIN tickets t ON t.id = q.ticket_id
 WHERE q.status = 'open' AND t.project = ? AND t.archived_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM lead_notifications n WHERE n.question_id = q.id AND n.kind = 'question' AND n.status IN ('pending','sending','failed'))`, now, project); err != nil {
		return err
	}
	// Messages that stopping the previous lead left undelivered.
	if _, err := tx.ExecContext(ctx, `INSERT INTO lead_notifications (id, kind, message_id, status, next_attempt_at)
 SELECT lower(hex(randomblob(16))), 'message', m.id, 'pending', ? FROM ticket_messages m JOIN tickets t ON t.id = m.ticket_id
 WHERE m.status = 'unrouted' AND m.cancel_reason = ? AND m.direction = 'to_lead' AND t.project = ? AND t.archived_at IS NULL`, now, leadStoppedReason, project); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ticket_messages SET status = 'pending', cancel_reason = '' WHERE status = 'unrouted' AND cancel_reason = ? AND direction = 'to_lead' AND ticket_id IN (SELECT id FROM tickets WHERE project = ? AND archived_at IS NULL)`, leadStoppedReason, project); err != nil {
		return err
	}
	// Worker messages still waiting for a lead without a delivery: held while
	// this lead started, or whose send to a previous session was canceled.
	if _, err := tx.ExecContext(ctx, `INSERT INTO lead_notifications (id, kind, message_id, status, next_attempt_at)
 SELECT lower(hex(randomblob(16))), 'message', m.id, 'pending', ? FROM ticket_messages m JOIN tickets t ON t.id = m.ticket_id
 WHERE m.status = 'pending' AND m.direction = 'to_lead' AND t.project = ? AND t.archived_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM lead_notifications n WHERE n.message_id = m.id AND n.kind = 'message' AND n.status IN ('pending','sending','failed'))`, now, project); err != nil {
		return err
	}
	return tx.Commit()
}

const leadStoppedReason = "project lead stopped"

// endLead ends a session in the caller's transaction, which also makes its
// credential unusable. With escalate, the questions and messages that waited
// for the lead go to the admin instead; without it, the next lead takes them.
func endLead(ctx context.Context, tx dbq, l LeadSession, by string, escalate bool, now time.Time) error {
	stamp := now.Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE lead_sessions SET status = 'ended', ended_at = ?, ended_by = ? WHERE id = ? AND status IN ('preparing','launching','active')`, stamp, by, l.ID); err != nil {
		return err
	}
	if !escalate {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ticket_questions SET status = 'escalated', escalation = ?, escalated_by = '' WHERE status = 'open' AND ticket_id IN (SELECT id FROM tickets WHERE project = ?)`, "The project lead was stopped", l.Project); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE lead_notifications SET status = 'canceled', last_error = ? WHERE status IN ('pending','sending','failed') AND
 question_id IN (SELECT q.id FROM ticket_questions q JOIN tickets t ON t.id = q.ticket_id WHERE t.project = ?)`, leadStoppedReason, l.Project); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE lead_notifications SET status = 'canceled', last_error = ?, lease_until = '' WHERE kind = 'retro' AND project = ? AND status IN ('pending','sending','failed')`, leadStoppedReason, l.Project); err != nil {
		return err
	}
	return unrouteLeadMessages(ctx, tx, l.Project)
}

// unrouteLeadMessages hands the worker messages waiting for the project's lead
// to the admin, when no lead will take them. The next lead to start receives
// them again.
func unrouteLeadMessages(ctx context.Context, tx dbq, project string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE ticket_messages SET status = 'unrouted', cancel_reason = ? WHERE status = 'pending' AND direction = 'to_lead' AND ticket_id IN (SELECT id FROM tickets WHERE project = ?)`, leadStoppedReason, project); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE lead_notifications SET status = 'canceled', last_error = ? WHERE status IN ('pending','sending','failed') AND
 message_id IN (SELECT m.id FROM ticket_messages m JOIN tickets t ON t.id = m.ticket_id WHERE t.project = ?)`, leadStoppedReason, project)
	return err
}

// StopLead ends the project's current lead session.
func (s *Store) StopLead(ctx context.Context, project, by string) (LeadSession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LeadSession{}, err
	}
	defer tx.Rollback()
	current, err := currentLead(ctx, tx, project)
	if err != nil {
		return LeadSession{}, err
	}
	if current == nil {
		return LeadSession{}, fmt.Errorf("%w for project %q", ErrNoLead, project)
	}
	now := time.Now().UTC()
	if err := endLead(ctx, tx, *current, by, true, now); err != nil {
		return LeadSession{}, err
	}
	current.Status, current.EndedAt, current.EndedBy = LeadEnded, &now, by
	return *current, tx.Commit()
}

// LeadServerURL is the server URL recorded for an active lead session.
func (s *Store) LeadServerURL(ctx context.Context, project, sessionID string) (string, error) {
	var url string
	err := s.db.QueryRowContext(ctx, `SELECT server_url FROM lead_sessions WHERE id = ? AND project = ? AND status = 'active'`, sessionID, project).Scan(&url)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAgentConflict
	}
	return url, err
}

// AuthLead checks that a lead credential's session is the project's active one.
func (s *Store) AuthLead(ctx context.Context, project, agentName, sessionID string) error {
	if project == "" || agentName == "" || sessionID == "" {
		return ErrAgentConflict
	}
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM lead_sessions WHERE id = ? AND project = ? AND agent_name = ? AND status = 'active' AND ended_at IS NULL`, sessionID, project, agentName).Scan(&id)
	if err != nil {
		return ErrAgentConflict
	}
	return nil
}

// Lead returns the project's current session, if any, and recently ended ones.
// A project without a running lead is not an error: Session is nil.
func (s *Store) Lead(ctx context.Context, project string) (LeadState, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LeadState{}, err
	}
	defer tx.Rollback()
	state, err := leadState(ctx, tx, project)
	if err != nil {
		return state, err
	}
	if state.Session != nil {
		state.applyObservation(s.observe)
	}
	return state, nil
}

func leadState(ctx context.Context, tx dbq, project string) (LeadState, error) {
	state := LeadState{Project: project}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT config FROM projects WHERE name = ?`, project).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return state, ErrProjectNotFound
	}
	if err != nil {
		return state, err
	}
	config, err := decodeStoredProject(raw)
	if err != nil {
		return state, err
	}
	state.Configured = leadConfigured(config)
	if state.Session, err = currentLead(ctx, tx, project); err != nil {
		return state, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+leadColumns+` FROM lead_sessions WHERE status IN ('ended','failed') AND project = ? ORDER BY created_at DESC, rowid DESC LIMIT 5`, project)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		l, err := scanLead(rows)
		if err != nil {
			return state, err
		}
		state.Recent = append(state.Recent, l)
	}
	return state, rows.Err()
}

func (l *LeadState) applyObservation(observe AgentObserver) {
	l.AgentState = nil
	if observe != nil && l.Session != nil && l.Session.Status == LeadActive {
		if o, ok := observe(l.Session.AgentID); ok {
			l.AgentState = &o
		}
	}
}

// Leads summarizes the lead of every project that configures one.
func (s *Store) Leads(ctx context.Context, project string) ([]LeadState, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	query, args := `SELECT name FROM projects ORDER BY name`, []any(nil)
	if project != "" {
		query, args = `SELECT name FROM projects WHERE name = ?`, []any{project}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var states []LeadState
	for _, name := range names {
		state, err := leadState(ctx, tx, name)
		if err != nil {
			return nil, err
		}
		if !state.Configured && state.Session == nil {
			continue
		}
		state.applyObservation(s.observe)
		states = append(states, state)
	}
	return states, nil
}

// ObservedLeads lists the active lead agents.
func (s *Store) observedLeads(ctx context.Context) ([]agentstate.Target, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT host_id, agent_id FROM lead_sessions WHERE status = 'active' AND runtime = 'paseo' AND agent_id <> '' ORDER BY agent_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []agentstate.Target
	for rows.Next() {
		var t agentstate.Target
		if err := rows.Scan(&t.HostID, &t.AgentID); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}
