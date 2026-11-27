package tickets

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agency/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
)

// EditInput changes the title and description of a backlog ticket.
type EditInput struct {
	Title       *string
	Description *string
}

// Edit changes an unclaimed backlog ticket. Once dispatched the worker has read
// the ticket; corrections go to the worker as messages.
func (s *Store) Edit(ctx context.Context, id int64, in EditInput) (Ticket, error) {
	ctx, span := tracing.Start(ctx, "ticket.edit")
	var changed []string
	if in.Title != nil {
		changed = append(changed, "title")
	}
	if in.Description != nil {
		changed = append(changed, "description")
	}
	span.SetAttributes(attribute.StringSlice("agency.ticket.changed", changed))
	t, err := s.edit(ctx, id, in)
	tracing.End(span, err)
	return t, err
}

func (s *Store) edit(ctx context.Context, id int64, in EditInput) (Ticket, error) {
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
	dispatching, err := s.activeDispatches(ctx, tx, id)
	if err != nil {
		return Ticket{}, err
	}
	if t.ArchivedAt != nil || t.Agent != nil || (t.Project != "" && t.Stage != "backlog") || len(dispatching) > 0 {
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
