package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"awf/internal/workflow"
)

var ErrInvalid = errors.New("invalid input")
var ErrConflict = errors.New("workflow conflicts with existing tickets")
var ErrProjectNotFound = errors.New("project not found")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

type ApplyResult struct {
	Project string `json:"project"`
	Changed bool   `json:"changed"`
}

func (s *Store) Apply(ctx context.Context, config workflow.Config) (ApplyResult, error) {
	if err := config.Validate(); err != nil {
		return ApplyResult{}, invalid("%s", err)
	}
	data, err := json.Marshal(config)
	if err != nil {
		return ApplyResult{}, err
	}
	result := ApplyResult{Project: config.Metadata.Project}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var current string
	err = tx.QueryRowContext(ctx, `SELECT config FROM projects WHERE name = ?`, result.Project).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	if current == string(data) {
		return result, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT workflow, stage FROM tickets WHERE project = ?`, result.Project)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var name, stage string
		if err := rows.Scan(&name, &stage); err != nil {
			rows.Close()
			return result, err
		}
		if _, ok := config.Spec.Workflows[name].Stages[stage]; !ok {
			rows.Close()
			return result, fmt.Errorf("%w: cannot remove workflow %q or stage %q while tickets occupy it", ErrConflict, name, stage)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO projects (name, config) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET config = excluded.config`, result.Project, string(data))
	if err != nil {
		return result, err
	}
	result.Changed = true
	return result, tx.Commit()
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func projectConfig(ctx context.Context, db querier, name string) (workflow.Config, error) {
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT config FROM projects WHERE name = ?`, name).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return workflow.Config{}, ErrProjectNotFound
	} else if err != nil {
		return workflow.Config{}, err
	}
	var config workflow.Config
	err := json.Unmarshal([]byte(raw), &config)
	return config, err
}

func (s *Store) Project(ctx context.Context, name string) (workflow.Config, error) {
	return projectConfig(ctx, s.db, name)
}

func readTicket(ctx context.Context, db querier, id int64) (Ticket, error) {
	var t Ticket
	var created, updated string
	err := db.QueryRowContext(ctx, `SELECT id, title, description, project, workflow, stage, created_at, updated_at FROM tickets WHERE id = ?`, id).
		Scan(&t.ID, &t.Title, &t.Description, &t.Project, &t.Workflow, &t.Stage, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return t, err
	}
	t.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	return t, err
}

func (s *Store) Get(ctx context.Context, id int64) (Ticket, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return Ticket{}, err
	}
	if t.Project != "" {
		config, err := projectConfig(ctx, tx, t.Project)
		if err != nil {
			return Ticket{}, err
		}
		t.Prompt = config.Spec.Workflows[t.Workflow].Stages[t.Stage].Prompt
	}
	return t, nil
}

func (s *Store) Transition(ctx context.Context, id int64, target string) (Ticket, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return Ticket{}, err
	}
	if t.Project == "" {
		return Ticket{}, invalid("ticket is not assigned to a project workflow")
	}
	config, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return Ticket{}, err
	}
	stage, ok := config.Spec.Workflows[t.Workflow].Stages[target]
	if !ok {
		return Ticket{}, invalid("stage %q does not exist in workflow %q", target, t.Workflow)
	}
	t.Prompt = stage.Prompt
	// Only membership is checked: edges, terminal markers and prerequisites are not enforced yet.
	if t.Stage == target {
		return t, nil
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `UPDATE tickets SET stage = ?, updated_at = ? WHERE id = ?`, target, now.Format(time.RFC3339Nano), id)
	if err != nil {
		return Ticket{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ticket_transitions (ticket_id, from_stage, to_stage, created_at) VALUES (?, ?, ?, ?)`, id, t.Stage, target, now.Format(time.RFC3339Nano))
	if err != nil {
		return Ticket{}, err
	}
	t.Stage, t.UpdatedAt = target, now
	return t, tx.Commit()
}
