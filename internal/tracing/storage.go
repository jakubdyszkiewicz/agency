package tracing

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const schemaVersion = 2

func migrate(db *sql.DB) error {
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000; PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL;`); err != nil {
		return err
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("unsupported trace database version %d", version)
	}
	if version == 0 {
		_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS spans (
  trace_id TEXT NOT NULL,
  span_id TEXT NOT NULL,
  parent_span_id TEXT NOT NULL DEFAULT '',
  ticket_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  start_time INTEGER NOT NULL,
  end_time INTEGER,
  status TEXT NOT NULL DEFAULT 'unset',
  status_message TEXT NOT NULL DEFAULT '',
  attributes TEXT NOT NULL DEFAULT '[]',
  events TEXT NOT NULL DEFAULT '[]',
  links TEXT NOT NULL DEFAULT '[]',
  PRIMARY KEY (trace_id, span_id)
);
CREATE INDEX IF NOT EXISTS spans_ticket_start ON spans(ticket_id, start_time, trace_id, span_id);
CREATE INDEX IF NOT EXISTS spans_running ON spans(end_time) WHERE end_time IS NULL;
PRAGMA user_version = 1;`)
		if err != nil {
			return err
		}
		version = 1
	}
	if version == 1 {
		// Version 2 marks durable spans, which the startup sweep must not close.
		_, err := db.Exec(`ALTER TABLE spans ADD COLUMN durable INTEGER NOT NULL DEFAULT 0; PRAGMA user_version = 2;`)
		return err
	}
	return nil
}

func interruptRunning(db *sql.DB) error {
	_, err := db.Exec(`UPDATE spans SET end_time = ?, status = 'error', status_message = ?,
		attributes = json_insert(attributes, '$[#]', json('{"key":"agency.interrupted","type":"bool","value":true}'))
		WHERE end_time IS NULL AND durable = 0`, time.Now().UnixNano(), InterruptedMessage)
	return err
}

func (r *Recorder) store(batch []record) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var firstErr error
	for _, rec := range batch {
		var err error
		switch {
		case rec.delete != 0:
			_, err = tx.Exec(`DELETE FROM spans WHERE ticket_id = ?`, rec.delete)
		case rec.event != nil:
			e := rec.event
			_, err = tx.Exec(`UPDATE spans SET events = json_insert(events, '$[#]', json(?))
				WHERE trace_id = ? AND span_id = ? AND (end_time IS NULL OR end_time >= ?) AND json_array_length(events) < ?`,
				mustJSON(e.ev), e.traceID, e.spanID, e.ev.Time, maxEvents)
		case rec.interrupt != nil:
			_, err = tx.Exec(`UPDATE spans SET end_time = ?, status = 'error', status_message = ?,
				attributes = json_insert(attributes, '$[#]', json('{"key":"agency.interrupted","type":"bool","value":true}'))
				WHERE trace_id = ? AND span_id = ? AND end_time IS NULL`, time.Now().UnixNano(), InterruptedMessage, rec.interrupt.TraceID, rec.interrupt.SpanID)
		case rec.durable && rec.end:
			// The end of a durable span keeps the events written since it started.
			s := rec.span
			_, err = tx.Exec(`INSERT INTO spans (trace_id, span_id, parent_span_id, ticket_id, name, kind, start_time, end_time, status, status_message, attributes, events, links, durable)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,'[]',?,1)
				ON CONFLICT(trace_id, span_id) DO UPDATE SET end_time=excluded.end_time, status=excluded.status, status_message=excluded.status_message,
				attributes=excluded.attributes, links=excluded.links`,
				s.TraceID, s.SpanID, s.ParentSpanID, s.TicketID, s.Name, s.Kind, s.StartTime, s.EndTime, s.Status, s.StatusMessage, mustJSON(nonNil(s.Attributes)), mustJSON(nonNilL(s.Links)))
		case rec.durable:
			s := rec.span
			_, err = tx.Exec(`INSERT INTO spans (trace_id, span_id, parent_span_id, ticket_id, name, kind, start_time, end_time, status, status_message, attributes, events, links, durable)
				VALUES (?,?,?,?,?,?,?,NULL,'unset','',?,'[]',?,1) ON CONFLICT DO NOTHING`,
				s.TraceID, s.SpanID, s.ParentSpanID, s.TicketID, s.Name, s.Kind, s.StartTime, mustJSON(nonNil(s.Attributes)), mustJSON(nonNilL(s.Links)))
		case rec.end:
			s := rec.span
			_, err = tx.Exec(`INSERT INTO spans (trace_id, span_id, parent_span_id, ticket_id, name, kind, start_time, end_time, status, status_message, attributes, events, links)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(trace_id, span_id) DO UPDATE SET parent_span_id=excluded.parent_span_id, ticket_id=excluded.ticket_id, name=excluded.name, kind=excluded.kind,
				start_time=excluded.start_time, end_time=excluded.end_time, status=excluded.status, status_message=excluded.status_message,
				attributes=excluded.attributes, events=excluded.events, links=excluded.links`,
				s.TraceID, s.SpanID, s.ParentSpanID, s.TicketID, s.Name, s.Kind, s.StartTime, s.EndTime, s.Status, s.StatusMessage, mustJSON(nonNil(s.Attributes)), mustJSON(nonNilE(s.Events)), mustJSON(nonNilL(s.Links)))
		default:
			s := rec.span
			_, err = tx.Exec(`INSERT INTO spans (trace_id, span_id, parent_span_id, ticket_id, name, kind, start_time, end_time, status, status_message, attributes, events, links)
				VALUES (?,?,?,?,?,?,?,NULL,'unset','',?,?,?) ON CONFLICT DO NOTHING`,
				s.TraceID, s.SpanID, s.ParentSpanID, s.TicketID, s.Name, s.Kind, s.StartTime, mustJSON(nonNil(s.Attributes)), mustJSON(nonNilE(s.Events)), mustJSON(nonNilL(s.Links)))
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return firstErr
}

func nonNil(a []Attr) []Attr {
	if a == nil {
		return []Attr{}
	}
	return a
}
func nonNilE(a []Event) []Event {
	if a == nil {
		return []Event{}
	}
	return a
}
func nonNilL(a []Link) []Link {
	if a == nil {
		return []Link{}
	}
	return a
}

// Query selects spans of a ticket.
type Query struct {
	// Since keeps spans running at or after this time (Unix ns); zero keeps all.
	Since     int64
	TraceID   string
	Limit     int
	PageToken string
}

// Page is one page of spans in start order.
type Page struct {
	Spans         []Span
	NextPageToken string
}

// ErrBadPageToken is returned for an unreadable page token.
var ErrBadPageToken = errors.New("invalid page token")

type pageKey struct {
	Start int64  `json:"s"`
	Trace string `json:"t"`
	Span  string `json:"p"`
}

// Spans reads a ticket's spans in start order.
func (r *Recorder) Spans(ctx context.Context, ticketID int64, q Query) (Page, error) {
	if !r.Enabled() {
		reason := errors.New("not configured")
		if r != nil && r.disabled != nil {
			reason = r.disabled
		}
		return Page{}, fmt.Errorf("%w: %v", ErrUnavailable, reason)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 1000
	}
	where := []string{"ticket_id = ?"}
	args := []any{ticketID}
	if q.Since > 0 {
		where = append(where, "(end_time IS NULL OR end_time >= ?)")
		args = append(args, q.Since)
	}
	if q.TraceID != "" {
		where = append(where, "trace_id = ?")
		args = append(args, q.TraceID)
	}
	if q.PageToken != "" {
		raw, err := base64.RawURLEncoding.DecodeString(q.PageToken)
		var k pageKey
		if err != nil || json.Unmarshal(raw, &k) != nil {
			return Page{}, ErrBadPageToken
		}
		where = append(where, "(start_time > ? OR (start_time = ? AND (trace_id > ? OR (trace_id = ? AND span_id > ?))))")
		args = append(args, k.Start, k.Start, k.Trace, k.Trace, k.Span)
	}
	args = append(args, limit+1)
	//nolint:gosec // the query joins constant fragments; every value is a placeholder argument
	rows, err := r.db.QueryContext(ctx, `SELECT trace_id, span_id, parent_span_id, ticket_id, name, kind, start_time, end_time, status, status_message, attributes, events, links
		FROM spans WHERE `+strings.Join(where, " AND ")+` ORDER BY start_time, trace_id, span_id LIMIT ?`, args...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	var page Page
	for rows.Next() {
		var s Span
		var end sql.NullInt64
		var attrs, events, links string
		if err := rows.Scan(&s.TraceID, &s.SpanID, &s.ParentSpanID, &s.TicketID, &s.Name, &s.Kind, &s.StartTime, &end, &s.Status, &s.StatusMessage, &attrs, &events, &links); err != nil {
			return Page{}, err
		}
		if end.Valid {
			v := end.Int64
			s.EndTime = &v
		}
		_ = json.Unmarshal([]byte(attrs), &s.Attributes)
		_ = json.Unmarshal([]byte(events), &s.Events)
		_ = json.Unmarshal([]byte(links), &s.Links)
		normalizeAttrs(s.Attributes)
		page.Spans = append(page.Spans, s)
	}
	if err := rows.Err(); err != nil {
		return Page{}, err
	}
	if len(page.Spans) > limit {
		page.Spans = page.Spans[:limit]
		last := page.Spans[limit-1]
		raw, _ := json.Marshal(pageKey{Start: last.StartTime, Trace: last.TraceID, Span: last.SpanID})
		page.NextPageToken = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page, nil
}

// normalizeAttrs turns JSON numbers of int attributes back into int64.
func normalizeAttrs(attrs []Attr) {
	for i, a := range attrs {
		if a.Type == "int" {
			if f, ok := a.Value.(float64); ok {
				attrs[i].Value = int64(f)
			}
		}
	}
}

func (r *Recorder) ticketIDs(ctx context.Context) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT ticket_id FROM spans`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

var _ = strconv.Itoa

// RunningDurable lists the durable spans the trace file still shows as running.
func (r *Recorder) RunningDurable(ctx context.Context) ([]SpanRef, error) {
	if !r.Enabled() {
		return nil, nil
	}
	_ = r.Flush(ctx)
	rows, err := r.db.QueryContext(ctx, `SELECT ticket_id, trace_id, span_id FROM spans WHERE end_time IS NULL AND durable = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpanRef
	for rows.Next() {
		var ref SpanRef
		if err := rows.Scan(&ref.TicketID, &ref.TraceID, &ref.SpanID); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}
