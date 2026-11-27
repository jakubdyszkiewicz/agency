package tickets

import (
	"agency/internal/tracing"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxRetroText bounds a retro, in bytes after trimming.
const MaxRetroText = 16 << 10

// Retro is a free-text retrospective on a ticket. It is append-only and is
// delivered to nobody.
type Retro struct {
	TicketID  int64     `json:"ticket_id"`
	Number    int       `json:"number"`
	Label     string    `json:"label"`
	Stage     string    `json:"stage"`
	Author    string    `json:"author"`
	AgentName string    `json:"agent_name,omitempty"`
	AgentID   string    `json:"agent_id,omitempty"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

func checkRetro(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", invalid("retro is required")
	}
	if len(body) > MaxRetroText || !utf8.ValidString(body) {
		return "", invalid("retro must be valid UTF-8 of at most %d bytes", MaxRetroText)
	}
	return body, nil
}

// SubmitRetro records a retro on a ticket. Only the ticket's current agent
// session and admins may; it changes nothing else on the ticket.
func (s *Store) SubmitRetro(ctx context.Context, ticketID int64, c Caller, body string) (Retro, error) {
	ctx, span := tracing.Start(ctx, "retro.submit", trace.WithAttributes(attribute.String(tracing.KeyActor, c.Subject)))
	return withSpan(func(traceRes Retro, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.Int("agency.retro.number", traceRes.Number))
		}
		tracing.End(span, retErr)
	}, func() (Retro, error) {
		body, err := checkRetro(body)
		if err != nil {
			return Retro{}, err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return Retro{}, err
		}
		defer tx.Rollback()
		t, err := readTicket(ctx, tx, ticketID)
		if err != nil {
			return Retro{}, err
		}
		if err := checkProjectScope(ctx, t); err != nil {
			return Retro{}, err
		}
		if t.ArchivedAt != nil {
			return Retro{}, fmt.Errorf("%w: archived tickets cannot record retros", ErrConflict)
		}
		r := Retro{TicketID: ticketID, Stage: t.Stage, Author: c.Subject, Body: body, CreatedAt: time.Now().UTC()}
		var agentRow any
		switch c.Role {
		case RoleWorker:
			row, err := workerOf(ctx, tx, t, c)
			if errors.Is(err, ErrAgentConflict) {
				// A released session that Agency asked for a retro may submit it.
				row, err = retroRecipientOf(ctx, tx, t, c)
			}
			if err != nil {
				return Retro{}, err
			}
			agentRow, r.AgentName, r.AgentID = row, c.Agent, c.AgentID
		case RoleAdmin:
		default:
			return Retro{}, forbidden("only the ticket's agent or an admin records a retro")
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM ticket_retros WHERE ticket_id = ?`, ticketID).Scan(&r.Number); err != nil {
			return Retro{}, err
		}
		r.Label = "R" + strconv.Itoa(r.Number)
		res, err := tx.ExecContext(ctx, `INSERT INTO ticket_retros (ticket_id, number, stage, author, agent_name, ticket_agent_id, agent_id, body, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ticketID, r.Number, r.Stage, r.Author, r.AgentName, agentRow, r.AgentID, r.Body, r.CreatedAt.Format(time.RFC3339Nano))
		if err != nil {
			return Retro{}, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return Retro{}, err
		}
		if err := queueRetroNotice(ctx, tx, t.Project, id, s.retroDelay, r.CreatedAt); err != nil {
			return Retro{}, err
		}
		return r, tx.Commit()
	})
}

// Retros lists a ticket's retros, oldest first.
func (s *Store) Retros(ctx context.Context, ticketID int64) ([]Retro, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, ticketID)
	if err != nil {
		return nil, err
	}
	if err := checkProjectScope(ctx, t); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT ticket_id, number, stage, author, agent_name, agent_id, body, created_at FROM ticket_retros WHERE ticket_id = ? ORDER BY number`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Retro{}
	for rows.Next() {
		var r Retro
		var created string
		if err := rows.Scan(&r.TicketID, &r.Number, &r.Stage, &r.Author, &r.AgentName, &r.AgentID, &r.Body, &created); err != nil {
			return nil, err
		}
		r.Label = "R" + strconv.Itoa(r.Number)
		if r.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// countRetros sets RetroCount for readers that may see retros.
func countRetros(ctx context.Context, db dbq, t *Ticket) error {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM ticket_retros WHERE ticket_id = ?`, t.ID).Scan(&n); err != nil && err != sql.ErrNoRows {
		return err
	}
	t.RetroCount = &n
	return nil
}

// ProjectRetro is a retro with the identity of its ticket.
type ProjectRetro struct {
	Retro
	TicketTitle    string `json:"ticket_title"`
	TicketWorkflow string `json:"ticket_workflow"`
	TicketArchived bool   `json:"ticket_archived"`
}

// ProjectRetros lists the retros of every ticket of a project, archived ones
// included, in the order they were recorded. With since, only retros recorded
// at or after it.
func (s *Store) ProjectRetros(ctx context.Context, project string, since *time.Time) ([]ProjectRetro, error) {
	if scope, ok := ProjectScope(ctx); ok && scope != project {
		return nil, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := projectConfig(ctx, tx, project); err != nil {
		return nil, err
	}
	query := `SELECT r.ticket_id, r.number, r.stage, r.author, r.agent_name, r.agent_id, r.body, r.created_at, t.title, t.workflow, t.archived_at IS NOT NULL
 FROM ticket_retros r JOIN tickets t ON t.id = r.ticket_id WHERE t.project = ?`
	args := []any{project}
	if since != nil {
		// Every stored timestamp in this second or later sorts at or after the
		// prefix; the exact comparison follows in Go.
		query += ` AND r.created_at >= ?`
		args = append(args, since.UTC().Truncate(time.Second).Format("2006-01-02T15:04:05"))
	}
	rows, err := tx.QueryContext(ctx, query+` ORDER BY r.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ProjectRetro{}
	for rows.Next() {
		var r ProjectRetro
		var created string
		if err := rows.Scan(&r.TicketID, &r.Number, &r.Stage, &r.Author, &r.AgentName, &r.AgentID, &r.Body, &created, &r.TicketTitle, &r.TicketWorkflow, &r.TicketArchived); err != nil {
			return nil, err
		}
		r.Label = "R" + strconv.Itoa(r.Number)
		if r.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, err
		}
		if since != nil && r.CreatedAt.Before(*since) {
			continue
		}
		result = append(result, r)
	}
	return result, rows.Err()
}
