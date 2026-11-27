package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agency/internal/tracing"
	"agency/internal/workflow"
)

// MaxCollaborationText bounds a question, answer or message.
const MaxCollaborationText = 8 << 10

const (
	QuestionOpen      = "open"
	QuestionEscalated = "escalated"
	QuestionAnswered  = "answered"
	QuestionCanceled  = "canceled"
)

// Question is a worker's request for a decision. It blocks the worker until it
// has one answer.
type Question struct {
	TicketID     int64      `json:"ticket_id"`
	Project      string     `json:"project,omitempty"`
	TicketTitle  string     `json:"ticket_title,omitempty"`
	Number       int        `json:"number"`
	Label        string     `json:"label"`
	Stage        string     `json:"stage"`
	AgentName    string     `json:"agent_name"`
	Body         string     `json:"body"`
	Status       string     `json:"status"`
	Escalation   string     `json:"escalation,omitempty"`
	EscalatedBy  string     `json:"escalated_by,omitempty"`
	Answer       string     `json:"answer,omitempty"`
	AnsweredBy   string     `json:"answered_by,omitempty"`
	CancelReason string     `json:"cancel_reason,omitempty"`
	NeedsAdmin   bool       `json:"needs_admin,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	// DeliveryError says why delivery to the project lead keeps failing.
	DeliveryError string `json:"delivery_error,omitempty"`

	// LeadConfigured and LeadActive describe the project when the question was
	// read; they choose the status reason and are not part of the API.
	LeadConfigured bool `json:"-"`
	LeadActive     bool `json:"-"`

	id, ticketAgentID int64
	stageVersion      string
}

func (q Question) active() bool { return q.Status == QuestionOpen || q.Status == QuestionEscalated }

func questionLabel(n int) string { return "Q" + strconv.Itoa(n) }

// ParseQuestionNumber accepts Q3 or 3.
func ParseQuestionNumber(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(s), "Q"))
	if err != nil || n <= 0 {
		return 0, invalid("question must look like Q1")
	}
	return n, nil
}

const questionColumns = `q.id, q.ticket_id, t.project, t.title, q.number, q.stage, q.stage_version, q.agent_name, q.ticket_agent_id, q.body, q.status,
 q.escalation, q.escalated_by, q.answer, q.answered_by, q.cancel_reason, q.created_at, q.finished_at`
const questionTables = `ticket_questions q JOIN tickets t ON t.id = q.ticket_id`

func scanQuestion(row interface{ Scan(...any) error }) (Question, error) {
	var q Question
	var created string
	var finished sql.NullString
	err := row.Scan(&q.id, &q.TicketID, &q.Project, &q.TicketTitle, &q.Number, &q.Stage, &q.stageVersion, &q.AgentName, &q.ticketAgentID, &q.Body, &q.Status,
		&q.Escalation, &q.EscalatedBy, &q.Answer, &q.AnsweredBy, &q.CancelReason, &created, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return q, ErrNotFound
	}
	if err != nil {
		return q, err
	}
	q.Label = questionLabel(q.Number)
	if q.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return q, err
	}
	if finished.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, finished.String)
		if err != nil {
			return q, err
		}
		q.FinishedAt = &stamp
	}
	return q, nil
}

// decorateQuestion adds what depends on the project's lead.
func decorateQuestion(ctx context.Context, db dbq, q *Question, c workflow.Config) error {
	q.LeadConfigured = leadConfigured(c)
	lead, err := activeLead(ctx, db, q.Project)
	if err != nil {
		return err
	}
	q.LeadActive = lead != nil
	q.NeedsAdmin = q.Status == QuestionEscalated || (q.Status == QuestionOpen && !q.LeadActive)
	if q.Status == QuestionOpen {
		var attempts int
		var failure string
		err := db.QueryRowContext(ctx, `SELECT attempts, last_error FROM lead_notifications WHERE question_id = ? AND kind = 'question' AND status IN ('pending','sending','failed') ORDER BY rowid DESC LIMIT 1`, q.id).Scan(&attempts, &failure)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && attempts >= deliveryFailureAttempts && failure != "" {
			q.DeliveryError = failure
			if workerView(ctx) {
				q.DeliveryError = workerDeliveryFailure
			}
		}
	}
	return nil
}

// workerDeliveryFailure is what a worker sees instead of the raw error.
const workerDeliveryFailure = "Agency cannot reach the project lead and keeps retrying"

// deliveryFailureAttempts is how many failed attempts make a delivery a failure
// that the ticket status reports. Agency keeps retrying.
const deliveryFailureAttempts = 5

// attachQuestion adds the open or most recent question of the stage visit.
func attachQuestion(ctx context.Context, db dbq, t *Ticket, c workflow.Config) error {
	t.Question = nil
	// A dispatched worker is claimed before its first transition, so a claimed
	// backlog ticket is live; an unclaimed one has no questions.
	if t.Project == "" || (t.Stage == "backlog" && t.Agent == nil) {
		return nil
	}
	q, err := scanQuestion(db.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM `+questionTables+` WHERE q.ticket_id = ? AND q.stage_version = ? AND q.status <> 'canceled' ORDER BY q.number DESC LIMIT 1`, t.ID, stageVersion(*t)))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := decorateQuestion(ctx, db, &q, c); err != nil {
		return err
	}
	t.Question = &q
	if q.active() && t.ArchivedAt == nil {
		// The worker has asked and waits; Agency wakes it with the answer.
		t.NextAction, t.NextStages = "yield", nil
	}
	return nil
}

// workerOf verifies a worker's credential in the caller's transaction and
// returns the ticket_agents row of its current session.
func workerOf(ctx context.Context, db dbq, t Ticket, c Caller) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT id FROM ticket_agents WHERE ticket_id = ? AND agent_id = ? AND name = ? AND auth_session_id = ? AND released_at IS NULL`, t.ID, c.AgentID, c.Agent, c.Session).Scan(&id)
	if err != nil || t.Project != c.Project {
		return 0, ErrAgentConflict
	}
	return id, nil
}

func currentAgentRow(ctx context.Context, db dbq, ticketID int64) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `SELECT id FROM ticket_agents WHERE ticket_id = ? AND released_at IS NULL`, ticketID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

func checkText(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", invalid("message is required")
	}
	if len(body) > MaxCollaborationText || !utf8.ValidString(body) {
		return "", invalid("message must be valid UTF-8 of at most %d bytes", MaxCollaborationText)
	}
	return body, nil
}

func terminalStage(c workflow.Config, t Ticket) bool {
	return t.Stage == "done" || c.Spec.Workflows[t.Workflow].StageDefinition(t.Stage).Terminal
}

// AskQuestion records a worker's question. With an active lead it is delivered
// to the lead; otherwise it is escalated to the admin.
func (s *Store) AskQuestion(ctx context.Context, ticketID int64, c Caller, body string) (Question, error) {
	ctx, span := tracing.Start(ctx, "question.ask", trace.WithAttributes(attribute.String(tracing.KeyActor, c.Subject)))
	return withSpan(func(traceRes Question, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.Int("agency.question.number", traceRes.Number), attribute.String("agency.question.routed", traceRes.Status))
		}
		tracing.End(span, retErr)
	}, func() (Question, error) {
		body, err := checkText(body)
		if err != nil {
			return Question{}, err
		}
		if c.Role != RoleWorker {
			return Question{}, forbidden("only a ticket's agent asks questions")
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return Question{}, err
		}
		defer tx.Rollback()
		t, err := readTicket(ctx, tx, ticketID)
		if err != nil {
			return Question{}, err
		}
		agentRow, err := workerOf(ctx, tx, t, c)
		if err != nil {
			return Question{}, err
		}
		config, err := projectConfig(ctx, tx, t.Project)
		if err != nil {
			return Question{}, err
		}
		switch {
		case t.ArchivedAt != nil:
			return Question{}, fmt.Errorf("%w: archived tickets cannot ask questions", ErrConflict)
		case terminalStage(config, t):
			return Question{}, fmt.Errorf("%w: the ticket is done", ErrConflict)
		}
		var open int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ticket_questions WHERE ticket_id = ? AND status IN ('open','escalated')`, ticketID).Scan(&open); err != nil {
			return Question{}, err
		}
		if open > 0 {
			return Question{}, fmt.Errorf("%w: the ticket already has an open question; wait for its answer", ErrConflict)
		}
		lead, err := activeLead(ctx, tx, t.Project)
		if err != nil {
			return Question{}, err
		}
		status, escalation := QuestionOpen, ""
		if lead == nil || !leadConfigured(config) {
			status, escalation = QuestionEscalated, "No project lead is running"
		}
		var number int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM ticket_questions WHERE ticket_id = ?`, ticketID).Scan(&number); err != nil {
			return Question{}, err
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		res, err := tx.ExecContext(ctx, `INSERT INTO ticket_questions (ticket_id, number, stage, stage_version, agent_name, ticket_agent_id, body, status, escalation, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ticketID, number, t.Stage, stageVersion(t), c.Agent, agentRow, body, status, escalation, now)
		if err != nil {
			return Question{}, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return Question{}, err
		}
		if status == QuestionOpen {
			notice := rand.Text()
			res, err := tx.ExecContext(ctx, `INSERT INTO lead_notifications (id, kind, question_id, status, next_attempt_at) VALUES (?, 'question', ?, 'pending', ?)`, notice, id, now)
			if err != nil {
				return Question{}, err
			}
			stampLeadQueue(ctx, tx, res, notice, "question")
		}
		q, err := scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM `+questionTables+` WHERE q.id = ?`, id))
		if err != nil {
			return Question{}, err
		}
		if err := decorateQuestion(ctx, tx, &q, config); err != nil {
			return Question{}, err
		}
		return q, tx.Commit()
	})
}

// cancelQuestions ends the open question of a ticket whose stage visit or agent
// session it belonged to, and drops its pending deliveries to the lead.
func cancelQuestions(ctx context.Context, tx dbq, ticketID int64, reason string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE lead_notifications SET status = 'canceled', last_error = ? WHERE status IN ('pending','sending','failed') AND question_id IN (SELECT id FROM ticket_questions WHERE ticket_id = ? AND status IN ('open','escalated'))`, reason, ticketID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE ticket_questions SET status = 'canceled', cancel_reason = ?, finished_at = ? WHERE ticket_id = ? AND status IN ('open','escalated')`, reason, now, ticketID)
	return err
}

// staleReason says why an open question no longer applies, or is empty.
func staleReason(ctx context.Context, tx dbq, t Ticket, q Question) (string, error) {
	if t.ArchivedAt != nil {
		return "ticket archived", nil
	}
	row, err := currentAgentRow(ctx, tx, t.ID)
	if err != nil {
		return "", err
	}
	if q.stageVersion != stageVersion(t) {
		return "ticket moved to " + t.Stage, nil
	}
	if row != q.ticketAgentID {
		return "the asking agent was replaced", nil
	}
	return "", nil
}

type questionTx struct {
	tx     *sql.Tx
	ticket Ticket
	config workflow.Config
	q      Question
}

// beginQuestionOp loads a question for a lead or admin to settle. It cancels a
// stale question in its own transaction so that the refusal is durable.
func (s *Store) beginQuestionOp(ctx context.Context, ticketID int64, number int) (*questionTx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	t, err := readTicket(ctx, tx, ticketID)
	if err == nil {
		err = checkProjectScope(ctx, t)
	}
	var q Question
	if err == nil {
		q, err = scanQuestion(tx.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM `+questionTables+` WHERE q.ticket_id = ? AND q.number = ?`, ticketID, number))
	}
	var config workflow.Config
	if err == nil {
		config, err = projectConfig(ctx, tx, t.Project)
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	switch q.Status {
	case QuestionCanceled:
		tx.Rollback()
		return nil, fmt.Errorf("%w: question was canceled: %s", ErrConflict, q.CancelReason)
	case QuestionAnswered:
		tx.Rollback()
		return nil, fmt.Errorf("%w: %s was already answered; ask a new question for a follow-up", ErrConflict, q.Label)
	}
	reason, err := staleReason(ctx, tx, t, q)
	if err == nil && reason != "" {
		if err = cancelQuestions(ctx, tx, ticketID, reason); err == nil {
			err = tx.Commit()
		}
		if err != nil {
			tx.Rollback()
			return nil, err
		}
		return nil, fmt.Errorf("%w: question was canceled: %s", ErrConflict, reason)
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return &questionTx{tx: tx, ticket: t, config: config, q: q}, nil
}

func (o *questionTx) finish(ctx context.Context) (Question, error) {
	q, err := scanQuestion(o.tx.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM `+questionTables+` WHERE q.id = ?`, o.q.id))
	if err != nil {
		return Question{}, err
	}
	if err := decorateQuestion(ctx, o.tx, &q, o.config); err != nil {
		return Question{}, err
	}
	return q, o.tx.Commit()
}

// AnswerQuestion records the answer and queues its delivery to the worker. The
// project lead answers open questions; an admin answers open and escalated ones.
func (s *Store) AnswerQuestion(ctx context.Context, ticketID int64, number int, c Caller, body string) (Question, error) {
	ctx, span := tracing.Start(ctx, "question.answer", trace.WithAttributes(attribute.Int("agency.question.number", number), attribute.String(tracing.KeyActor, c.Subject)))
	return withSpan(func(traceRes Question, retErr error) {
		tracing.End(span, retErr)
	}, func() (Question, error) {
		body, err := checkText(body)
		if err != nil {
			return Question{}, err
		}
		if c.Role != RoleLead && c.Role != RoleAdmin {
			return Question{}, forbidden("only the project lead or an admin answers questions")
		}
		o, err := s.beginQuestionOp(ctx, ticketID, number)
		if err != nil {
			return Question{}, err
		}
		defer o.tx.Rollback()
		if c.Role == RoleLead && o.q.Status != QuestionOpen {
			return Question{}, fmt.Errorf("%w: %s is escalated; an admin answers it", ErrConflict, o.q.Label)
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := o.tx.ExecContext(ctx, `UPDATE ticket_questions SET status = 'answered', answer = ?, answered_by = ?, finished_at = ? WHERE id = ?`, body, c.Subject, now, o.q.id); err != nil {
			return Question{}, err
		}
		if _, err := o.tx.ExecContext(ctx, `UPDATE lead_notifications SET status = 'canceled', last_error = 'Question was answered' WHERE question_id = ? AND kind = 'question' AND status IN ('pending','sending','failed')`, o.q.id); err != nil {
			return Question{}, err
		}
		t := o.ticket
		if err := queueCollaboration(ctx, o.tx, t, o.config, collaborationHandoff{purpose: "question", from: string(c.Role), to: o.q.AgentName, questionID: o.q.id, behavior: "queue"}); err != nil {
			return Question{}, err
		}
		// The decision of an admin on an escalated question teaches the lead.
		if c.Role == RoleAdmin && o.q.Status == QuestionEscalated && o.q.EscalatedBy != "" {
			lead, err := activeLead(ctx, o.tx, t.Project)
			if err != nil {
				return Question{}, err
			}
			if lead != nil {
				notice := rand.Text()
				res, err := o.tx.ExecContext(ctx, `INSERT INTO lead_notifications (id, kind, question_id, status, next_attempt_at) VALUES (?, 'admin_answer', ?, 'pending', ?)`, notice, o.q.id, now)
				if err != nil {
					return Question{}, err
				}
				stampLeadQueue(ctx, o.tx, res, notice, "admin_answer")
			}
		}
		return o.finish(ctx)
	})
}

// EscalateQuestion hands an open question to the admin with the lead's note.
func (s *Store) EscalateQuestion(ctx context.Context, ticketID int64, number int, c Caller, body string) (Question, error) {
	ctx, span := tracing.Start(ctx, "question.escalate", trace.WithAttributes(attribute.Int("agency.question.number", number), attribute.String(tracing.KeyActor, c.Subject)))
	return withSpan(func(traceRes Question, retErr error) {
		tracing.End(span, retErr)
	}, func() (Question, error) {
		body, err := checkText(body)
		if err != nil {
			return Question{}, err
		}
		if c.Role != RoleLead {
			return Question{}, forbidden("only the project lead escalates questions")
		}
		o, err := s.beginQuestionOp(ctx, ticketID, number)
		if err != nil {
			return Question{}, err
		}
		defer o.tx.Rollback()
		if o.q.Status != QuestionOpen {
			return Question{}, fmt.Errorf("%w: %s is already escalated", ErrConflict, o.q.Label)
		}
		if _, err := o.tx.ExecContext(ctx, `UPDATE ticket_questions SET status = 'escalated', escalation = ?, escalated_by = ? WHERE id = ?`, body, c.Subject, o.q.id); err != nil {
			return Question{}, err
		}
		if _, err := o.tx.ExecContext(ctx, `UPDATE lead_notifications SET status = 'canceled', last_error = 'Question was escalated' WHERE question_id = ? AND kind = 'question' AND status IN ('pending','sending','failed')`, o.q.id); err != nil {
			return Question{}, err
		}
		return o.finish(ctx)
	})
}

// TicketQuestions lists a ticket's questions, oldest first.
func (s *Store) TicketQuestions(ctx context.Context, ticketID int64) ([]Question, error) {
	return s.questions(ctx, ticketID, "", "")
}

// Questions lists questions across tickets. An empty project means all of them.
func (s *Store) Questions(ctx context.Context, project, status string) ([]Question, error) {
	switch status {
	case "", QuestionOpen, QuestionEscalated, QuestionAnswered, QuestionCanceled:
	default:
		return nil, invalid("status must be open, escalated, answered or canceled")
	}
	return s.questions(ctx, 0, project, status)
}

func (s *Store) questions(ctx context.Context, ticketID int64, project, status string) ([]Question, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	where, args := []string{"1 = 1"}, []any{}
	if ticketID != 0 {
		t, err := readTicket(ctx, tx, ticketID)
		if err != nil {
			return nil, err
		}
		if err := checkProjectScope(ctx, t); err != nil {
			return nil, err
		}
		where, args = append(where, "q.ticket_id = ?"), append(args, ticketID)
	}
	if scope, ok := ProjectScope(ctx); ok {
		project = scope
	}
	if project != "" {
		where, args = append(where, "t.project = ?"), append(args, project)
	}
	if status != "" {
		where, args = append(where, "q.status = ?"), append(args, status)
	}
	//nolint:gosec // the query joins constant fragments; every value is a placeholder argument
	rows, err := tx.QueryContext(ctx, `SELECT `+questionColumns+` FROM `+questionTables+` WHERE `+strings.Join(where, " AND ")+` ORDER BY q.created_at, q.id`, args...)
	if err != nil {
		return nil, err
	}
	result := []Question{}
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		result = append(result, q)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	configs := map[string]workflow.Config{}
	for i := range result {
		q := &result[i]
		c, ok := configs[q.Project]
		if !ok {
			if c, err = projectConfig(ctx, tx, q.Project); err != nil {
				return nil, err
			}
			configs[q.Project] = c
		}
		if err := decorateQuestion(ctx, tx, q, c); err != nil {
			return nil, err
		}
	}
	return result, nil
}
