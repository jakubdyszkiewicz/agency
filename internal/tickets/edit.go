package tickets

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// EditInput changes the title and description of a backlog ticket.
type EditInput struct {
	Title       *string
	Description *string
}

// Edit changes an unclaimed backlog ticket. Once dispatched the worker has read
// the ticket; corrections go to the worker as messages.
func (s *Store) Edit(ctx context.Context, id int64, in EditInput) (Ticket, error) {
	if in.Title == nil && in.Description == nil {
		return Ticket{}, invalid("supply a title or a description")
	}
	if in.Title != nil && strings.TrimSpace(*in.Title) == "" {
		return Ticket{}, invalid("title is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return Ticket{}, err
	}
	if err := checkProjectScope(ctx, t); err != nil {
		return Ticket{}, err
	}
	var dispatching int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ticket_dispatches WHERE ticket_id = ? AND status IN ('preparing', 'launching')`, id).Scan(&dispatching); err != nil {
		return Ticket{}, err
	}
	if t.ArchivedAt != nil || t.Agent != nil || (t.Project != "" && t.Stage != "backlog") || dispatching > 0 {
		return Ticket{}, fmt.Errorf("%w: only unclaimed backlog tickets can be edited; send the worker a message instead", ErrConflict)
	}
	title, description := t.Title, t.Description
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Description != nil {
		description = *in.Description
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tickets SET title = ?, description = ?, updated_at = ? WHERE id = ?`, title, description, time.Now().UTC().Format(time.RFC3339Nano), id); err != nil {
		return Ticket{}, err
	}
	if err := tx.Commit(); err != nil {
		return Ticket{}, err
	}
	return s.Get(ctx, id)
}
