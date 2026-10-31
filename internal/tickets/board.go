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
	return s.BoardWithArchived(ctx, false)
}

func (s *Store) BoardWithArchived(ctx context.Context, includeArchived bool) (Board, error) {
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
		config = config.Normalized()
		board.Projects = append(board.Projects, config)
		byProject[config.Metadata.Project] = config
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return board, err
	}
	filter := " WHERE t.archived_at IS NULL"
	if includeArchived {
		filter = ""
	}
	rows, err = tx.QueryContext(ctx, `SELECT `+ticketColumns+` FROM `+ticketTables+filter+` ORDER BY t.id DESC`)
	if err != nil {
		return board, err
	}
	for rows.Next() {
		ticket, err := scanTicket(rows)
		if err != nil {
			rows.Close()
			return board, err
		}
		if ticket.Project != "" {
			addGuidance(&ticket, byProject[ticket.Project].Spec.Workflows[ticket.Workflow])
		}
		board.Tickets = append(board.Tickets, ticket)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return board, err
	}
	for i := range board.Tickets {
		t := &board.Tickets[i]
		if t.Project == "" {
			continue
		}
		t.HumanGates, err = currentGates(ctx, tx, *t, byProject[t.Project])
		if err != nil {
			return board, err
		}
	}
	return board, nil
}
