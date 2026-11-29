package tickets

import (
	"agency/internal/tracing"
	"context"
	"database/sql"
	"errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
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
	ctx, span := tracing.Start(ctx, "attachment.upload", trace.WithAttributes(attribute.String(tracing.KeyActor, actorSubject(ctx))))
	return withSpan(func(traceRes Attachment, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.Int64("agency.attachment.id", traceRes.ID), attribute.Int("agency.attachment.size", traceRes.Size), attribute.String("agency.attachment.mime", traceRes.MIME), attribute.String(tracing.KeyStage, traceRes.Stage))
		}
		tracing.End(span, retErr)
	}, func() (Attachment, error) {
		a.Size = len(data)
		a.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		err := s.db.QueryRowContext(ctx, `INSERT INTO ticket_attachments(ticket_id, filename, mime, size, created_at, stage, commit_hash, data, owner) SELECT id, ?, ?, ?, ?, COALESCE(stage,''), ?, ?, ? FROM tickets WHERE id = ? RETURNING id, stage`, a.Filename, a.MIME, a.Size, a.CreatedAt, a.Commit, data, a.Owner, a.TicketID).Scan(&a.ID, &a.Stage)
		if errors.Is(err, sql.ErrNoRows) {
			return a, ErrNotFound
		}
		return a, err
	})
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
func (s *Store) DeleteAttachment(ctx context.Context, ticketID, id int64) (retErr error) {
	ctx, span := tracing.Start(ctx, "attachment.delete", trace.WithAttributes(attribute.Int64("agency.attachment.id", id)))
	defer func() {
		tracing.End(span, retErr)
	}()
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
	ctx, span := tracing.Start(ctx, "attachment.upload", trace.WithAttributes(attribute.String(tracing.KeyActor, actorSubject(ctx))))
	return withSpan(func(traceRes Attachment, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.Int64("agency.attachment.id", traceRes.ID), attribute.Int("agency.attachment.size", traceRes.Size), attribute.String("agency.attachment.mime", traceRes.MIME), attribute.String(tracing.KeyStage, traceRes.Stage))
		}
		tracing.End(span, retErr)
	}, func() (Attachment, error) {
		a.Size = len(data)
		a.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		err := s.db.QueryRowContext(ctx, `INSERT INTO ticket_attachments(ticket_id,filename,mime,size,created_at,stage,commit_hash,data,owner) SELECT t.id,?,?,?,?,COALESCE(t.stage,''),?,?,? FROM tickets t JOIN ticket_agents a ON a.ticket_id=t.id WHERE t.id=? AND t.project=? AND t.archived_at IS NULL AND a.name=? AND a.auth_session_id=? AND a.released_at IS NULL RETURNING id, stage`, a.Filename, a.MIME, a.Size, a.CreatedAt, a.Commit, data, a.Owner, a.TicketID, project, name, session).Scan(&a.ID, &a.Stage)
		if errors.Is(err, sql.ErrNoRows) {
			return a, ErrAgentConflict
		}
		return a, err
	})
}

// DeleteAttachmentBound checks both the owner and active agent session atomically.
func (s *Store) DeleteAttachmentBound(ctx context.Context, ticketID, id int64, owner, project, name, session string) (retErr error) {
	ctx, span := tracing.Start(ctx, "attachment.delete", trace.WithAttributes(attribute.Int64("agency.attachment.id", id)))
	defer func() {
		tracing.End(span, retErr)
	}()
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

// AddAttachmentLead lets a project lead attach files to its own backlog tickets.
func (s *Store) AddAttachmentLead(ctx context.Context, a Attachment, data []byte, project string) (Attachment, error) {
	ctx, span := tracing.Start(ctx, "attachment.upload", trace.WithAttributes(attribute.String(tracing.KeyActor, actorSubject(ctx))))
	return withSpan(func(traceRes Attachment, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.Int64("agency.attachment.id", traceRes.ID), attribute.Int("agency.attachment.size", traceRes.Size), attribute.String("agency.attachment.mime", traceRes.MIME), attribute.String(tracing.KeyStage, traceRes.Stage))
		}
		tracing.End(span, retErr)
	}, func() (Attachment, error) {
		a.Size = len(data)
		a.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		err := s.db.QueryRowContext(ctx, `INSERT INTO ticket_attachments(ticket_id,filename,mime,size,created_at,stage,commit_hash,data,owner) SELECT t.id,?,?,?,?,COALESCE(t.stage,''),?,?,? FROM tickets t WHERE t.id=? AND t.project=? AND t.archived_at IS NULL AND t.stage='backlog' AND NOT EXISTS (SELECT 1 FROM ticket_agents a WHERE a.ticket_id=t.id AND a.released_at IS NULL) RETURNING id, stage`, a.Filename, a.MIME, a.Size, a.CreatedAt, a.Commit, data, a.Owner, a.TicketID, project).Scan(&a.ID, &a.Stage)
		if errors.Is(err, sql.ErrNoRows) {
			return a, ErrNotFound
		}
		return a, err
	})
}

// DeleteAttachmentLead deletes an attachment the lead itself uploaded to one of
// its own backlog tickets.
func (s *Store) DeleteAttachmentLead(ctx context.Context, ticketID, id int64, owner, project string) (retErr error) {
	ctx, span := tracing.Start(ctx, "attachment.delete", trace.WithAttributes(attribute.Int64("agency.attachment.id", id)))
	defer func() {
		tracing.End(span, retErr)
	}()
	res, err := s.db.ExecContext(ctx, `DELETE FROM ticket_attachments WHERE ticket_id=? AND id=? AND owner=? AND EXISTS (SELECT 1 FROM tickets t WHERE t.id=? AND t.project=? AND t.archived_at IS NULL AND t.stage='backlog')`, ticketID, id, owner, ticketID, project)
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

// AttachmentMeta returns an attachment's metadata without its bytes.
func (s *Store) AttachmentMeta(ctx context.Context, ticketID, id int64) (Attachment, error) {
	var a Attachment
	err := s.db.QueryRowContext(ctx, `SELECT id, ticket_id, filename, mime, size, created_at, stage, commit_hash FROM ticket_attachments WHERE ticket_id = ? AND id = ?`, ticketID, id).Scan(&a.ID, &a.TicketID, &a.Filename, &a.MIME, &a.Size, &a.CreatedAt, &a.Stage, &a.Commit)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return a, err
}

// AttachmentRange returns length bytes of an attachment from offset, fewer if
// the attachment ends first. Go allocates only the requested range.
func (s *Store) AttachmentRange(ctx context.Context, ticketID, id, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, ErrInvalid
	}
	var data []byte
	// substr on a blob is 1-based and counts bytes.
	err := s.db.QueryRowContext(ctx, `SELECT substr(data, ?, ?) FROM ticket_attachments WHERE ticket_id = ? AND id = ?`, offset+1, length, ticketID, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if data == nil {
		data = []byte{}
	}
	return data, err
}

// StageAttachments lists the metadata of the attachments uploaded while the
// ticket was in stage.
func (s *Store) StageAttachments(ctx context.Context, ticketID int64, stage string) ([]Attachment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, ticket_id, filename, mime, size, created_at, stage, commit_hash FROM ticket_attachments WHERE ticket_id = ? AND stage = ? ORDER BY id`, ticketID, stage)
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
