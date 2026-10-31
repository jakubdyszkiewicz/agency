package tickets

import (
	"context"
	"encoding/json"

	"awf/internal/workflow"
)

// Board is one consistent read of the applied definitions and their tickets.
type Board struct {
	Projects []workflow.Config `json:"projects"`
	Tickets  []Ticket          `json:"tickets"`
}

func (s *Store) Board(ctx context.Context) (Board, error) {
	board := Board{Projects: []workflow.Config{}, Tickets: []Ticket{}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return board, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT config FROM projects ORDER BY name`)
	if err != nil {
		return board, err
	}
	byProject := map[string]workflow.Config{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return board, err
		}
		var config workflow.Config
		if err := json.Unmarshal([]byte(raw), &config); err != nil {
			rows.Close()
			return board, err
		}
		board.Projects = append(board.Projects, config)
		byProject[config.Metadata.Project] = config
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return board, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT id, title, description, project, workflow, stage, created_at, updated_at FROM tickets ORDER BY id DESC`)
	if err != nil {
		return board, err
	}
	defer rows.Close()
	for rows.Next() {
		ticket, err := scanTicket(rows)
		if err != nil {
			return board, err
		}
		if ticket.Project != "" {
			addGuidance(&ticket, byProject[ticket.Project].Spec.Workflows[ticket.Workflow])
		}
		board.Tickets = append(board.Tickets, ticket)
	}
	return board, rows.Err()
}
