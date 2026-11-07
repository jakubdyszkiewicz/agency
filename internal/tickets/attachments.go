package tickets

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Attachment struct {
	ID        int64  `json:"id"`
	TicketID  int64  `json:"ticket_id"`
	Owner     string `json:"-"`
	Filename  string `json:"filename"`
	MIME      string `json:"mime"`
	Size      int    `json:"size"`
	CreatedAt string `json:"created_at"`
	Stage     string `json:"stage,omitempty"`
	Commit    string `json:"commit,omitempty"`
}

func (s *Store) AddAttachment(ctx context.Context, a Attachment, data []byte) (Attachment, error) {
	a.Size = len(data)
	a.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `INSERT INTO ticket_attachments(ticket_id, filename, mime, size, created_at, stage, commit_hash, data, owner) SELECT id, ?, ?, ?, ?, ?, ?, ?, ? FROM tickets WHERE id = ?`, a.Filename, a.MIME, a.Size, a.CreatedAt, a.Stage, a.Commit, data, a.Owner, a.TicketID)
	if err != nil {
		return a, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return a, err
	}
	if n == 0 {
		return a, ErrNotFound
	}
	a.ID, err = res.LastInsertId()
	return a, err
}
func (s *Store) Attachments(ctx context.Context, ticketID int64) ([]Attachment, error) {
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM tickets WHERE id = ?`, ticketID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ticket_id, filename, mime, size, created_at, stage, commit_hash FROM ticket_attachments WHERE ticket_id = ? ORDER BY id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Attachment{}
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.ID, &a.TicketID, &a.Filename, &a.MIME, &a.Size, &a.CreatedAt, &a.Stage, &a.Commit); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
func (s *Store) Attachment(ctx context.Context, ticketID, id int64) (Attachment, []byte, error) {
	var a Attachment
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT id, ticket_id, filename, mime, size, created_at, stage, commit_hash, data FROM ticket_attachments WHERE ticket_id = ? AND id = ?`, ticketID, id).Scan(&a.ID, &a.TicketID, &a.Filename, &a.MIME, &a.Size, &a.CreatedAt, &a.Stage, &a.Commit, &data)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return a, data, err
}
func (s *Store) DeleteAttachment(ctx context.Context, ticketID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ticket_attachments WHERE ticket_id = ? AND id = ?`, ticketID, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddAttachmentBound verifies active session ownership in the insertion itself.
func (s *Store) AddAttachmentBound(ctx context.Context, a Attachment, data []byte, project, name, session string) (Attachment, error) {
	a.Size = len(data)
	a.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `INSERT INTO ticket_attachments(ticket_id,filename,mime,size,created_at,stage,commit_hash,data,owner) SELECT t.id,?,?,?,?,?,?,?,? FROM tickets t JOIN ticket_agents a ON a.ticket_id=t.id WHERE t.id=? AND t.project=? AND t.archived_at IS NULL AND a.name=? AND a.auth_session_id=? AND a.released_at IS NULL`, a.Filename, a.MIME, a.Size, a.CreatedAt, a.Stage, a.Commit, data, a.Owner, a.TicketID, project, name, session)
	if err != nil {
		return a, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return a, err
	}
	if n != 1 {
		return a, ErrAgentConflict
	}
	a.ID, err = res.LastInsertId()
	return a, err
}

// DeleteAttachmentBound checks both the owner and active agent session atomically.
func (s *Store) DeleteAttachmentBound(ctx context.Context, ticketID, id int64, owner, project, name, session string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ticket_attachments WHERE ticket_id=? AND id=? AND owner=? AND EXISTS (SELECT 1 FROM tickets t JOIN ticket_agents a ON a.ticket_id=t.id WHERE t.id=? AND t.project=? AND t.archived_at IS NULL AND a.name=? AND a.auth_session_id=? AND a.released_at IS NULL)`, ticketID, id, owner, ticketID, project, name, session)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}
