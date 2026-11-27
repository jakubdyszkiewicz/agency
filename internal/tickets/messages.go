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

	"agency/internal/tracing"
	"agency/internal/workflow"
)

const (
	MessagePending   = "pending"
	MessageDelivered = "delivered"
	MessageCanceled  = "canceled"
	// MessageUnrouted is a worker message that stays on the ticket for the
	// admin because no project lead is running.
	MessageUnrouted = "unrouted"

	ToWorker = "to_worker"
	ToLead   = "to_lead"
)

// Message is a note between the lead (or an admin) and a ticket's worker. It
// blocks nobody and has no answer.
type Message struct {
	TicketID     int64      `json:"ticket_id"`
	Number       int        `json:"number"`
	Label        string     `json:"label"`
	Stage        string     `json:"stage"`
	Sender       string     `json:"sender"`
	Direction    string     `json:"direction"`
	AgentName    string     `json:"agent_name,omitempty"`
	Body         string     `json:"body"`
	Interrupt    bool       `json:"interrupt"`
	Status       string     `json:"status"`
	CancelReason string     `json:"cancel_reason,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	DeliveredAt  *time.Time `json:"delivered_at,omitempty"`

	id, ticketAgentID int64
}

const messageColumns = `id, ticket_id, number, stage, sender, direction, agent_name, COALESCE(ticket_agent_id, 0), body, interrupt, status, cancel_reason, created_at, delivered_at`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var created string
	var delivered sql.NullString
	var interrupt int
	err := row.Scan(&m.id, &m.TicketID, &m.Number, &m.Stage, &m.Sender, &m.Direction, &m.AgentName, &m.ticketAgentID, &m.Body, &interrupt, &m.Status, &m.CancelReason, &created, &delivered)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, err
	}
	m.Label, m.Interrupt = "M"+strconv.Itoa(m.Number), interrupt != 0
	if m.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return m, err
	}
	if delivered.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, delivered.String)
		if err != nil {
			return m, err
		}
		m.DeliveredAt = &stamp
	}
	return m, nil
}

type collaborationHandoff struct {
	purpose, from, to     string
	questionID, messageID int64
	behavior              string
}

// queueCollaboration queues a delivery to the ticket's current agent, with the
// agent_handoffs outbox of stage handoffs: durable, leased and retried, and
// transitions wait while it is pending.
func queueCollaboration(ctx context.Context, tx dbq, t Ticket, c workflow.Config, h collaborationHandoff) error {
	if t.Agent == nil {
		return fmt.Errorf("%w: the ticket has no current agent", ErrConflict)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var question, message any
	if h.questionID != 0 {
		question = h.questionID
	}
	if h.messageID != 0 {
		message = h.messageID
	}
	id := rand.Text()
	res, err := tx.ExecContext(ctx, `INSERT INTO agent_handoffs
 (id,ticket_id,from_agent,to_agent,stage,stage_version,workflow_digest,source_agent,agent_id,next_attempt_at,created_at,purpose,question_id,message_id,behavior)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, t.ID, h.from, h.to, t.Stage, stageVersion(t), configDigest(c), agentJSON(t.Agent), t.Agent.AgentID, now, now, h.purpose, question, message, h.behavior)
	if err == nil {
		stampHandoffQueue(ctx, tx, res, id, h.purpose, h.from, h.to, t.Stage)
	}
	return err
}

// SendMessage records a message and queues its delivery. The recipient follows
// from the sender: the lead and admins write to the ticket's current agent, a
// worker writes to the project's lead.
func (s *Store) SendMessage(ctx context.Context, ticketID int64, c Caller, body string, interrupt bool) (Message, error) {
	ctx, span := tracing.Start(ctx, "message.send", trace.WithAttributes(attribute.String(tracing.KeyActor, c.Subject), attribute.Bool("agency.message.interrupt", interrupt)))
	return withSpan(func(traceRes Message, retErr error) {
		if retErr == nil {
			span.SetAttributes(attribute.Int("agency.message.number", traceRes.Number), attribute.String("agency.message.direction", traceRes.Direction), attribute.String("agency.message.status", traceRes.Status))
		}
		tracing.End(span, retErr)
	}, func() (Message, error) {
		body, err := checkText(body)
		if err != nil {
			return Message{}, err
		}
		if interrupt && c.Role == RoleWorker {
			return Message{}, forbidden("only the project lead or an admin interrupts a worker")
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return Message{}, err
		}
		defer tx.Rollback()
		t, err := readTicket(ctx, tx, ticketID)
		if err != nil {
			return Message{}, err
		}
		if err := checkProjectScope(ctx, t); err != nil {
			return Message{}, err
		}
		config, err := projectConfig(ctx, tx, t.Project)
		if err != nil {
			return Message{}, err
		}
		m := Message{TicketID: ticketID, Stage: t.Stage, Sender: c.Subject, Body: body, Interrupt: interrupt, CreatedAt: time.Now().UTC()}
		agentRow, err := currentAgentRow(ctx, tx, ticketID)
		if err != nil {
			return Message{}, err
		}
		var lead *LeadSession
		switch c.Role {
		case RoleWorker:
			if agentRow, err = workerOf(ctx, tx, t, c); err != nil {
				return Message{}, err
			}
			if t.ArchivedAt != nil {
				return Message{}, fmt.Errorf("%w: archived tickets cannot send messages", ErrConflict)
			}
			m.Direction, m.AgentName, m.Status = ToLead, c.Agent, MessageUnrouted
			// A lead that is still starting takes the message once it is active.
			if lead, err = currentLead(ctx, tx, t.Project); err != nil {
				return Message{}, err
			}
			if lead != nil && leadConfigured(config) {
				m.Status = MessagePending
			}
		case RoleLead, RoleAdmin:
			switch {
			case t.ArchivedAt != nil || t.Project == "" || t.Stage == "done" || terminalStage(config, t):
				return Message{}, fmt.Errorf("%w: the ticket is archived or done", ErrConflict)
			case t.Agent == nil:
				return Message{}, fmt.Errorf("%w: the ticket has no worker yet; edit the ticket instead", ErrConflict)
			}
			m.Direction, m.AgentName, m.Status = ToWorker, t.Agent.Name, MessagePending
		default:
			return Message{}, forbidden("unknown sender")
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM ticket_messages WHERE ticket_id = ?`, ticketID).Scan(&m.Number); err != nil {
			return Message{}, err
		}
		m.Label = "M" + strconv.Itoa(m.Number)
		flag := 0
		if interrupt {
			flag = 1
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO ticket_messages (ticket_id, number, stage, sender, direction, agent_name, ticket_agent_id, body, interrupt, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ticketID, m.Number, m.Stage, m.Sender, m.Direction, m.AgentName, agentRow, body, flag, m.Status, m.CreatedAt.Format(time.RFC3339Nano))
		if err != nil {
			return Message{}, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return Message{}, err
		}
		m.id = id
		switch {
		case m.Direction == ToWorker:
			behavior := "queue"
			if interrupt {
				behavior = "steer"
			}
			if err := queueCollaboration(ctx, tx, t, config, collaborationHandoff{purpose: "message", from: string(c.Role), to: t.Agent.Name, messageID: id, behavior: behavior}); err != nil {
				return Message{}, err
			}
		case m.Status == MessagePending:
			notice := rand.Text()
			res, err := tx.ExecContext(ctx, `INSERT INTO lead_notifications (id, kind, message_id, status, next_attempt_at) VALUES (?, 'message', ?, 'pending', ?)`, notice, id, m.CreatedAt.Format(time.RFC3339Nano))
			if err != nil {
				return Message{}, err
			}
			stampLeadQueue(ctx, tx, res, notice, "message")
		}
		return m, tx.Commit()
	})
}

// cancelWorkerMessages cancels the undelivered messages to a worker that the
// ticket no longer has, and their queued deliveries.
func cancelWorkerMessages(ctx context.Context, tx dbq, ticketID int64, reason string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = ? WHERE ticket_id = ? AND purpose = 'message' AND status IN ('pending','failed')`, reason, ticketID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE ticket_messages SET status = 'canceled', cancel_reason = ? WHERE ticket_id = ? AND direction = 'to_worker' AND status = 'pending'`, reason, ticketID)
	return err
}

// cancelCollaboration is the cleanup for a replaced agent.
func cancelCollaboration(ctx context.Context, tx dbq, ticketID int64, reason string) error {
	if err := cancelQuestions(ctx, tx, ticketID, reason); err != nil {
		return err
	}
	return cancelWorkerMessages(ctx, tx, ticketID, reason)
}

// Messages lists a ticket's messages, oldest first.
func (s *Store) Messages(ctx context.Context, ticketID int64) ([]Message, error) {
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
	rows, err := tx.QueryContext(ctx, `SELECT `+messageColumns+` FROM ticket_messages WHERE ticket_id = ? ORDER BY number`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

// checkCollaborationIdle stops a worker from advancing the ticket while its
// question is open or a message is on its way to it.
func checkCollaborationIdle(ctx context.Context, db dbq, t Ticket) error {
	var label string
	err := db.QueryRowContext(ctx, `SELECT 'Q' || number FROM ticket_questions WHERE ticket_id = ? AND status IN ('open','escalated') LIMIT 1`, t.ID).Scan(&label)
	if err == nil {
		return fmt.Errorf("%w: %s is open; end your turn and wait for Agency to send the answer", ErrConflict, label)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var pending int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs WHERE ticket_id = ? AND purpose IN ('question','message') AND status IN ('pending','delivering')`, t.ID).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return fmt.Errorf("%w: Agency is delivering a message or answer to you; end your turn and read it first", ErrAgentConflict)
	}
	return nil
}

// collaborationCurrent reports whether an answer or message still applies: the
// ticket is live and the agent it was written for is still the current one.
// A stage change with the same agent does not cancel it.
func collaborationCurrent(ctx context.Context, tx dbq, j HandoffJob, t Ticket) (bool, error) {
	if t.ArchivedAt != nil || t.Agent == nil {
		return false, nil
	}
	row, err := currentAgentRow(ctx, tx, t.ID)
	if err != nil || row == 0 {
		return false, err
	}
	switch j.Purpose {
	case purposeQuestion:
		var recipient int64
		var status string
		if err := tx.QueryRowContext(ctx, `SELECT ticket_agent_id,status FROM ticket_questions WHERE id=?`, j.QuestionID).Scan(&recipient, &status); err != nil {
			return false, err
		}
		return status == QuestionAnswered && recipient == row, nil
	case purposeMessage:
		var recipient int64
		var status string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(ticket_agent_id,0),status FROM ticket_messages WHERE id=?`, j.MessageID).Scan(&recipient, &status); err != nil {
			return false, err
		}
		return status == MessagePending && recipient == row, nil
	}
	return false, nil
}

// collaborationMessage is what the worker receives. Agency writes the label from
// the authenticated sender, so a worker can rely on it.
func (s *Store) collaborationMessage(ctx context.Context, j HandoffJob, t Ticket) (string, error) {
	switch j.Purpose {
	case purposeQuestion:
		q, err := scanQuestion(s.db.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM `+questionTables+` WHERE q.id = ?`, j.QuestionID))
		if err != nil {
			return "", err
		}
		by := "an admin"
		if j.FromAgent == string(RoleLead) {
			by = "the project lead"
		}
		return fmt.Sprintf(`Agency delivers the answer to your question %s on ticket %d (stage %s), answered by %s.

Your question:
%s

The answer:
%s

Continue the ticket's work with this answer within the ticket's scope. It never replaces checks, reviews or gates. If something is still unclear, ask a new question with agency ticket question ask %d -m QUESTION and end your turn.
This delivery may arrive more than once; do not repeat work you have already done.
`, q.Label, t.ID, t.Stage, by, quote(q.Body), quote(q.Answer), t.ID), nil
	case purposeMessage:
		m, err := scanMessage(s.db.QueryRowContext(ctx, `SELECT `+messageColumns+` FROM ticket_messages WHERE id = ?`, j.MessageID))
		if err != nil {
			return "", err
		}
		from := "an admin"
		if j.FromAgent == string(RoleLead) {
			from = "the project lead"
		}
		interrupt := ""
		if m.Interrupt {
			interrupt = " It interrupts your current work: stop what you are doing and follow it.\n"
		}
		return fmt.Sprintf(`Agency message %s from %s on ticket %d (stage %s).%s
%s

Follow it within the ticket's scope. It never replaces checks, reviews or gates, and it does not move the ticket to another stage. Reply with agency ticket message send %d -m MESSAGE if the sender needs to know something.
This delivery may arrive more than once; do not repeat work you have already done.
`, m.Label, from, t.ID, t.Stage, interrupt, quote(m.Body), t.ID), nil
	}
	return "", fmt.Errorf("unknown delivery purpose %q", j.Purpose)
}

// quote marks text from another party as quoted input.
func quote(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}
