package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/agentstate"
	"agency/internal/tracing"
	"agency/internal/workflow"

	"go.opentelemetry.io/otel/attribute"
)

type AgentHandoff struct {
	ID        string `json:"id"`
	FromAgent string `json:"from_agent"`
	ToAgent   string `json:"to_agent"`
	Stage     string `json:"stage"`
	Status    string `json:"status"`
	Attempts  int    `json:"attempts"`
	Error     string `json:"error,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	Purpose   string `json:"purpose,omitempty"`
	ReviewID  string `json:"review_id,omitempty"`

	PullRequestID string `json:"pull_request_id,omitempty"`
	// Behavior is how a question or message is delivered: steered into the
	// recipient's running turn, or queued until it is idle.
	Behavior string `json:"behavior,omitempty"`
	// Label says what a question or message delivery carries.
	Label string `json:"label,omitempty"`

	// QuestionID and MessageID link answers and messages to their records.
	QuestionID, MessageID int64 `json:"-"`
	ref                   string
}

const (
	purposeQuestion = "question"
	purposeMessage  = "message"
)

// collaboration reports whether the handoff carries an answer or a message to
// the ticket's current agent rather than a stage assignment.
func (h AgentHandoff) collaboration() bool {
	return h.Purpose == purposeQuestion || h.Purpose == purposeMessage
}

func (h *AgentHandoff) setLabel() {
	switch h.Purpose {
	case purposeQuestion:
		h.Label = "the answer to " + h.ref
	case purposeMessage:
		from := "an admin"
		if h.FromAgent == string(RoleLead) {
			from = "the lead"
		}
		h.Label = "message " + h.ref + " from " + from
	}
}

// HandoffJob is an immutable assignment snapshot for the runtime adapter.
type HandoffJob struct {
	AgentHandoff
	Ticket                           Ticket
	Definition                       workflow.AgentDefinition
	Source                           Agent
	ServerURL                        string
	authSessionID                    string
	launchAttempted                  bool
	traceParent                      string
	stageVersion, digest, sourceJSON string
}

type HandoffExecutor interface {
	Find(context.Context, HandoffJob) (string, error)
	Create(context.Context, HandoffJob) (string, error)
	Send(context.Context, HandoffJob, Agent, string) error
}

func assignedAgentName(t Ticket, c workflow.Config) string {
	w := c.Spec.Workflows[t.Workflow]
	stage := t.Stage
	if stage == "backlog" {
		stage = w.StartStage
	}
	return w.StageDefinition(stage).Agent
}

func backfillAgentNames(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT a.id,t.project,t.workflow,COALESCE(
 (SELECT to_stage FROM ticket_transitions WHERE ticket_id=t.id AND created_at<=a.claimed_at ORDER BY id DESC LIMIT 1),'backlog')
 FROM ticket_agents a JOIN tickets t ON t.id=a.ticket_id WHERE a.name=''`)
	if err != nil {
		return err
	}
	type record struct {
		id                       int64
		project, workflow, stage string
	}
	var records []record
	for rows.Next() {
		var r record
		if err := rows.Scan(&r.id, &r.project, &r.workflow, &r.stage); err != nil {
			rows.Close()
			return err
		}
		records = append(records, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.project == "" {
			continue
		}
		c, err := projectConfig(context.Background(), tx, r.project)
		if err != nil {
			return err
		}
		name := assignedAgentName(Ticket{Workflow: r.workflow, Stage: r.stage}, c)
		if _, err := tx.Exec(`UPDATE ticket_agents SET name=? WHERE id=?`, name, r.id); err != nil {
			return err
		}
	}
	return nil
}

func pendingHandoff(ctx context.Context, db querier, id int64) error {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs WHERE ticket_id=? AND status IN ('pending','delivering','failed') AND `+stageHandoffPurposes+notReminder, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: agent handoff pending; end your turn and let Agency activate the assigned agent", ErrAgentConflict)
	}
	return nil
}

// retryHandoff requeues a failed stage handoff on an operator's request. It
// also clears the unconfirmed-launch mark: delivery still looks for a session
// labelled with the handoff first, so only a launch that left no session is
// repeated, instead of the retry failing again without trying.
func retryHandoff(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='pending',attempts=0,last_error='',launch_attempted=0,next_attempt_at=? WHERE ticket_id=? AND status='failed' AND `+stageHandoffPurposes+``, time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

// queueHandoff is part of the stage-change transaction. No runtime calls occur here.
func queueHandoff(ctx context.Context, tx dbq, t *Ticket, c workflow.Config) error {
	if t.Agent == nil {
		return nil
	}
	from, to, queued := stageHandoffRecipient(*t, c)
	if !queued {
		return nil
	}
	if t.Agent.Runtime != "paseo" || t.Agent.WorkspaceID == "" {
		return invalid("automatic agent handoff requires a registered Paseo workspace")
	}
	if c.Spec.AgentRuntime == nil || c.Spec.AgentRuntime.Paseo == nil {
		return invalid("automatic agent handoff requires spec.agentRuntime.paseo")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	id := rand.Text()
	res, err := tx.ExecContext(ctx, `INSERT INTO agent_handoffs
 (id,ticket_id,from_agent,to_agent,stage,stage_version,workflow_digest,source_agent,next_attempt_at,created_at)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, id, t.ID, from, to, t.Stage, stageVersion(*t), configDigest(c), agentJSON(t.Agent), now, now)
	if err == nil {
		stampHandoffQueue(ctx, tx, res, id, "stage", from, to, t.Stage)
		// The stage agent hands the ticket on: its turn ends.
		traceTurnEnd(ctx, tx, t.ID, turnEndHandedOn, time.Now())
	}
	return err
}

// stageHandoffRecipient is who a stage change hands the ticket to: from is the
// agent that holds it, to the stage's assigned agent, and queued tells whether
// a stage handoff is needed (the stage is not terminal and names another agent).
func stageHandoffRecipient(t Ticket, c workflow.Config) (string, string, bool) {
	var from string
	var to string
	if t.Agent == nil || c.Spec.Workflows[t.Workflow].StageDefinition(t.Stage).Terminal {
		return "", "", false
	}
	to = assignedAgentName(t, c)
	from = t.Agent.Name
	if from == "" {
		from = assignedAgentName(Ticket{Workflow: t.Workflow, Stage: t.PreviousStage}, c)
	}
	return from, to, to != "" && to != from
}

const handoffColumns = "id,from_agent,to_agent,stage,status,attempts,last_error,agent_id,purpose,review_id,pull_request_id,behavior,COALESCE(question_id,0),COALESCE(message_id,0)," +
	"COALESCE((SELECT 'Q'||number FROM ticket_questions WHERE id=question_id),(SELECT 'M'||number FROM ticket_messages WHERE id=message_id),'')"

func scanHandoff(row interface{ Scan(...any) error }) (AgentHandoff, error) {
	var h AgentHandoff
	err := row.Scan(&h.ID, &h.FromAgent, &h.ToAgent, &h.Stage, &h.Status, &h.Attempts, &h.Error, &h.AgentID, &h.Purpose, &h.ReviewID, &h.PullRequestID, &h.Behavior, &h.QuestionID, &h.MessageID, &h.ref)
	h.setLabel()
	return h, err
}

func loadExecution(ctx context.Context, tx *sql.Tx, t *Ticket) error {
	rows, err := tx.QueryContext(ctx, `SELECT a.name,a.runtime,a.host_id,a.workspace_id,a.agent_id,a.claimed_at FROM ticket_agents a
 WHERE a.ticket_id=? AND a.name<>'' AND NOT EXISTS(SELECT 1 FROM ticket_agents newer WHERE newer.ticket_id=a.ticket_id AND newer.name=a.name AND newer.id>a.id)
 ORDER BY a.id`, t.ID)
	if err != nil {
		return err
	}
	t.Agents = nil
	for rows.Next() {
		var a Agent
		var stamp string
		if err := rows.Scan(&a.Name, &a.Runtime, &a.HostID, &a.WorkspaceID, &a.AgentID, &stamp); err != nil {
			rows.Close()
			return err
		}
		a.ClaimedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			rows.Close()
			return err
		}
		t.Agents = append(t.Agents, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	t.Delivery = nil
	d, err := scanHandoff(tx.QueryRowContext(ctx, `SELECT `+handoffColumns+` FROM agent_handoffs WHERE ticket_id=? AND purpose IN ('question','message') AND status IN ('pending','delivering') ORDER BY created_at,rowid LIMIT 1`, t.ID))
	if err == nil {
		t.Delivery = &d
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	h, err := scanHandoff(tx.QueryRowContext(ctx, `SELECT `+handoffColumns+` FROM agent_handoffs WHERE ticket_id=? AND `+stageHandoffPurposes+` ORDER BY created_at DESC,rowid DESC LIMIT 1`, t.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	t.Handoff = &h
	if err := loadReminded(ctx, tx, t, h); err != nil {
		return err
	}
	if h.Stage == t.Stage && (h.Status == "pending" || h.Status == "delivering" || h.Status == "failed") &&
		(h.Status == "failed" || t.Agent == nil || t.Agent.AgentID != h.AgentID) {
		t.NextAction = "yield"
		t.Prompt = ""
		t.NextStages = nil
	}
	return nil
}

func handoffMessage(j HandoffJob, t Ticket) string {
	return fmt.Sprintf(`Agency handoff %s: you are the named agent %s for ticket %d, stage %s.
Agency has already assigned this ticket to your Paseo session. Do not replace or hand off its owner yourself.
Before doing any work, run:
agency ticket show %d
Confirm agent.agent_id is %s (your assigned session ID), stage is %s, and handoff.id is %s. If any differs, stop: this assignment is stale.
This exact handoff ID may be delivered more than once; do not repeat work already completed for this ID.
A different handoff ID is a new stage assignment: re-evaluate current changes and findings, and reuse earlier evidence only after confirming it still applies.
Read AGENTS.md, the existing design and implementation in this shared ticket worktree, and the ticket attachments.
The outgoing agent has been instructed to end its turn. Agency does not wait for its session to become idle.

Ticket: %s
%s

Stage instructions:
%s

When the stage work is complete, request an appropriate transition with agency ticket transition %d.
%s
Follow the transition response. If next_action is yield, end your turn; Agency will activate the next named agent.
If waiting_for_human, end your turn and wait for Agency's wake-up; never approve the human gate yourself.
No next transition is required from a terminal stage.
`, j.ID, j.ToAgent, t.ID, t.Stage, t.ID, j.AgentID, t.Stage, j.ID, t.Title, t.Description, t.Prompt, t.ID, TransitionGuidance(t.ID))
}

func jobCurrent(j HandoffJob, t Ticket, c workflow.Config) bool {
	// A pull request round outlives workflow changes: the PR still exists.
	pullRequest := strings.HasPrefix(j.Purpose, "pull_request")
	if t.ArchivedAt != nil || t.Stage != j.Stage || stageVersion(t) != j.stageVersion || (!pullRequest && configDigest(c) != j.digest) || t.Agent == nil {
		return false
	}
	return agentJSON(t.Agent) == j.sourceJSON || (j.AgentID != "" && t.Agent.AgentID == j.AgentID && t.Agent.WorkspaceID == j.Source.WorkspaceID && t.Agent.HostID == j.Source.HostID)
}

// DeliverHandoffs leases and delivers one durable handoff. There is
// deliberately no idle wait. Runtime side effects happen after commit. An
// uncertain create is reconciled by its handoff label, never retried as a
// second new session.
func (s *Store) DeliverHandoffs(ctx context.Context, serverURL string, executor HandoffExecutor) error {
	d, _, err := s.claimHandoff(ctx, serverURL)
	if err != nil || d == nil {
		return err
	}
	return d.deliver(ctx, executor)
}

// handoffDelivery is a leased handoff whose ticket stays marked as delivering
// until deliver returns.
type handoffDelivery struct {
	s            *Store
	j            HandoffJob
	lease        string
	preflightErr error
}

// claimHandoff leases the next due handoff of a ticket that has no delivery in
// progress. claimed reports that a handoff was processed: it returns a delivery
// to run, or nil when the handoff was stale and has been canceled.
func (s *Store) claimHandoff(ctx context.Context, serverURL string) (*handoffDelivery, bool, error) {
	var err error
	// Claims are serialized so that the ticket check and the lease are one step.
	s.handoffMu.Lock()
	defer s.handoffMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var j HandoffJob
	var source string
	now := time.Now().UTC()
	id, err := s.nextHandoff(ctx, tx, now)
	if err != nil || id == "" {
		return nil, false, err
	}
	err = tx.QueryRowContext(ctx, `SELECT `+handoffColumns+`,ticket_id,stage_version,workflow_digest,source_agent,launch_attempted,trace_parent FROM agent_handoffs WHERE id=?`, id).Scan(
		&j.ID, &j.FromAgent, &j.ToAgent, &j.Stage, &j.Status, &j.Attempts, &j.Error, &j.AgentID, &j.Purpose, &j.ReviewID, &j.PullRequestID, &j.Behavior, &j.QuestionID, &j.MessageID, &j.ref, &j.Ticket.ID, &j.stageVersion, &j.digest, &source, &j.launchAttempted, &j.traceParent)
	if err != nil {
		return nil, false, err
	}
	j.setLabel()
	j.sourceJSON = source
	j.ServerURL = serverURL
	if err := json.Unmarshal([]byte(source), &j.Source); err != nil {
		return nil, false, err
	}
	t, err := readTicket(ctx, tx, j.Ticket.ID)
	if err != nil {
		return nil, false, err
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return nil, false, err
	}
	switch {
	case j.Purpose == purposeRetro:
		if !retroRequestCurrent(t, c) {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='canceled',last_error='The ticket was archived or moved before the retro request was delivered' WHERE id=?`, j.ID); err != nil {
				return nil, false, err
			}
			return nil, true, tx.Commit()
		}
	case j.collaboration():
		current, err := collaborationCurrent(ctx, tx, j, t)
		if err != nil {
			return nil, false, err
		}
		if !current {
			reason := "The ticket or its agent changed before delivery"
			if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='canceled',last_error=? WHERE id=?`, reason, j.ID); err != nil {
				return nil, false, err
			}
			if j.MessageID != 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE ticket_messages SET status='canceled',cancel_reason=? WHERE id=? AND status='pending'`, strings.ToLower(reason[:1])+reason[1:], j.MessageID); err != nil {
					return nil, false, err
				}
			}
			return nil, true, tx.Commit()
		}
	case !jobCurrent(j, t, c):
		if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='canceled',last_error='Ticket, assignment, or workflow changed before delivery' WHERE id=?`, j.ID); err != nil {
			return nil, false, err
		}
		return nil, true, tx.Commit()
	}
	j.Ticket = t
	if strings.HasPrefix(j.Purpose, "pull_request") {
		var current bool
		var err error
		if j.Purpose == purposePullRequestOpen {
			current, err = pullRequestOpenCurrent(ctx, tx, j)
		} else {
			current, err = pullRequestHandoffCurrent(ctx, tx, j)
		}
		if err != nil {
			return nil, false, err
		}
		if !current {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='canceled',last_error='The pull request changed before delivery' WHERE id=?`, j.ID); err != nil {
				return nil, false, err
			}
			return nil, true, tx.Commit()
		}
	}
	j.Definition, _ = c.Agent(j.ToAgent)
	var preflightErr error
	if j.AgentID == "" {
		var host, sessionID string
		err := tx.QueryRowContext(ctx, `SELECT agent_id,host_id FROM ticket_agents WHERE ticket_id=? AND name=? ORDER BY id DESC LIMIT 1`, t.ID, j.ToAgent).Scan(&sessionID, &host)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
		if err == nil {
			if host != j.Source.HostID {
				preflightErr = fmt.Errorf("named agent %s belongs to a different Paseo host", j.ToAgent)
			} else {
				j.AgentID = sessionID
			}
		}
	}
	// A resumed named session retains its original environment token. Newly
	// launched sessions use the durable handoff ID, including after recovery.
	j.authSessionID = j.ID
	if j.AgentID != "" {
		var binding string
		err := tx.QueryRowContext(ctx, `SELECT auth_session_id FROM ticket_agents WHERE ticket_id=? AND name=? AND agent_id=? ORDER BY id DESC LIMIT 1`, t.ID, j.ToAgent, j.AgentID).Scan(&binding)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
		if err == nil {
			j.authSessionID = binding
		}
	}
	j.Attempts++
	lease := now.Add(2 * time.Minute).Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='delivering',attempts=?,agent_id=?,lease_until=? WHERE id=?`, j.Attempts, j.AgentID, lease, j.ID); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	s.markHandoffTicket(j.Ticket.ID, true)
	return &handoffDelivery{s: s, j: j, lease: lease, preflightErr: preflightErr}, true, nil
}

// deliver runs a claimed handoff against the runtime and records the outcome.
func (d *handoffDelivery) deliver(ctx context.Context, executor HandoffExecutor) error {
	s, j, lease, preflightErr := d.s, &d.j, d.lease, d.preflightErr
	defer s.markHandoffTicket(j.Ticket.ID, false)
	if executor == nil {
		executor = paseoHandoffExecutor{}
	}
	spanCtx, span := s.deliverySpan(ctx, j.Ticket.ID, j.traceParent, "handoff.deliver", j.Attempts, attribute.String(tracing.KeyHandoffID, j.ID),
		attribute.String(tracing.KeyHandoffPurpose, j.purposeName()), attribute.String(tracing.KeyAgentName, j.ToAgent))
	runCtx, cancel := context.WithTimeout(spanCtx, 90*time.Second)
	defer cancel()
	deliverErr := preflightErr
	if deliverErr == nil {
		deliverErr = s.executeHandoff(runCtx, j, executor)
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	status, detail := "sent", ""
	// A delivery cut short by the server stopping is not the recipient's
	// failure: it does not use up an attempt and is retried after a restart.
	stopped := 0
	if deliverErr != nil {
		status, detail = "pending", deliverErr.Error()
		// Answers and messages are retried until they arrive or go stale; the
		// ticket status reports the failure after enough attempts.
		if ctx.Err() != nil {
			stopped = 1
		} else if j.Attempts >= 3 && !j.collaboration() {
			status = "failed"
		}
		if len(detail) > 2000 {
			detail = detail[:2000]
		}
	}
	backoff := time.Duration(1<<min(j.Attempts, 6)) * time.Second
	res, err := s.db.ExecContext(finishCtx, `UPDATE agent_handoffs SET status=?,last_error=?,agent_id=?,next_attempt_at=?,lease_until='',attempts=max(attempts-?,0) WHERE id=? AND status='delivering' AND lease_until=?`,
		status, detail, j.AgentID, time.Now().UTC().Add(backoff).Format(time.RFC3339Nano), stopped, j.ID, lease)
	outcome := map[string]string{"sent": "sent", "pending": "retry", "failed": "failed"}[status]
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			outcome = "lease_lost"
		}
	}
	span.SetAttributes(tracing.PaseoAgent(j.Source.HostID, j.Source.WorkspaceID, j.AgentID)...)
	endDelivery(span, outcome, deliverErr, backoff, err)
	if err != nil {
		slog.Error("record handoff delivery outcome", "handoff", j.ID, "error", err)
	}
	if err == nil && status == "sent" && j.MessageID != 0 {
		_, err = s.db.ExecContext(finishCtx, `UPDATE ticket_messages SET status='delivered',delivered_at=? WHERE id=? AND status='pending'`, time.Now().UTC().Format(time.RFC3339Nano), j.MessageID)
	}
	return err
}

// purposeName is the handoff's purpose, "stage" for stage assignments.
func (j HandoffJob) purposeName() string {
	if j.Purpose == "" {
		return "stage"
	}
	return j.Purpose
}

// nextHandoff picks the next due delivery. An answer or message with queued
// behavior waits while its recipient is observed working, so it never cuts into
// a running turn; Paseo's send has no queued mode, so Agency queues it itself.
// A ticket with a delivery in progress waits for it to finish.
func (s *Store) nextHandoff(ctx context.Context, tx *sql.Tx, now time.Time) (string, error) {
	stamp := now.Format(time.RFC3339Nano)
	// The status term matches the agent_handoffs_due partial index. The scan
	// has no limit: rows are read only up to the first deliverable one, and a
	// limit would let queued deliveries to busy agents hide every later one.
	rows, err := tx.QueryContext(ctx, `SELECT id,behavior,agent_id,ticket_id FROM agent_handoffs
 WHERE status IN ('pending','delivering') AND ((status='pending' AND next_attempt_at<=?) OR (status='delivering' AND lease_until<=?))
 ORDER BY created_at,rowid`, stamp, stamp)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id, behavior, agentID string
		var ticketID int64
		if err := rows.Scan(&id, &behavior, &agentID, &ticketID); err != nil {
			return "", err
		}
		if _, busy := s.handoffTickets.Load(ticketID); busy {
			continue
		}
		if behavior == "queue" && s.recipientBusy(agentID) {
			continue
		}
		return id, nil
	}
	return "", rows.Err()
}

// markHandoffTicket records whether a delivery of the ticket is in progress.
func (s *Store) markHandoffTicket(id int64, delivering bool) {
	if delivering {
		s.handoffTickets.Store(id, struct{}{})
	} else {
		s.handoffTickets.Delete(id)
	}
}

// recipientBusy reports whether the agent is observed in a running turn.
func (s *Store) recipientBusy(agentID string) bool {
	if s.observe == nil || agentID == "" {
		return false
	}
	o, ok := s.observe(agentID)
	return ok && (o.State == agentstate.Running || o.State == agentstate.Initializing || len(o.PendingPermissions) > 0)
}

func (s *Store) executeHandoff(ctx context.Context, j *HandoffJob, executor HandoffExecutor) error {
	ctx = s.spanScope(ctx)
	if j.AgentID == "" {
		id, err := executor.Find(ctx, *j)
		if err != nil {
			return err
		}
		j.AgentID = id
		if id == "" {
			if j.launchAttempted {
				return errors.New("session launch outcome is unconfirmed; no second session will be created; inspect the Paseo handoff label before retrying")
			}
			// Persist intent before launch so crash recovery never duplicates a session.
			if _, err := s.db.ExecContext(ctx, `UPDATE agent_handoffs SET launch_attempted=1 WHERE id=? AND status='delivering'`, j.ID); err != nil {
				return err
			}
			j.launchAttempted = true
			id, err = executor.Create(ctx, *j)
			if err != nil {
				return err
			}
			if id == "" {
				return errors.New("runtime did not return a destination agent ID")
			}
			j.AgentID = id
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, j.Ticket.ID)
	if err != nil {
		return err
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return err
	}
	if j.Purpose == purposeRetro {
		if !retroRequestCurrent(t, c) {
			return errors.New("the ticket was archived or moved during delivery; the retro request will not be sent")
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		message, err := s.retroMessage(ctx, *j, t, c)
		if err != nil {
			return err
		}
		// The retro goes to the asked session itself; the ticket's current agent
		// and assignments stay as they are.
		recipient := j.Source
		recipient.AgentID = j.AgentID
		return executor.Send(ctx, *j, recipient, message)
	}
	if j.collaboration() {
		current, err := collaborationCurrent(ctx, tx, *j, t)
		if err != nil {
			return err
		}
		if !current {
			return errors.New("ticket or agent changed during delivery; the message will not be sent")
		}
	} else if !jobCurrent(*j, t, c) {
		return errors.New("ticket or assignment changed during handoff; destination will not be activated")
	}
	now := time.Now().UTC()
	sameAgent := t.Agent != nil && t.Agent.AgentID == j.AgentID
	if !j.collaboration() && t.Agent.AgentID != j.AgentID {
		if _, err := tx.ExecContext(ctx, `UPDATE ticket_agents SET released_at=? WHERE ticket_id=? AND released_at IS NULL`, now.Format(time.RFC3339Nano), t.ID); err != nil {
			return err
		}
		if err := cancelCollaboration(ctx, tx, t.ID, "ticket agent replaced"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_agents(ticket_id,name,runtime,host_id,workspace_id,agent_id,claimed_at,auth_session_id) VALUES(?,?,?,?,?,?,?,?)`,
			t.ID, j.ToAgent, j.Source.Runtime, j.Source.HostID, j.Source.WorkspaceID, j.AgentID, now.Format(time.RFC3339Nano), j.authSessionID); err != nil {
			return err
		}
		t.Agent = &Agent{Name: j.ToAgent, Runtime: j.Source.Runtime, HostID: j.Source.HostID, WorkspaceID: j.Source.WorkspaceID, AgentID: j.AgentID, ClaimedAt: now}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET agent_id=? WHERE id=?`, j.AgentID, j.ID); err != nil {
		return err
	}
	// The recipient now holds the ticket: its turn starts, unless it already has
	// the open turn of this stage visit (a wake-up of the same agent).
	startedTurn := false
	if t.Agent != nil {
		in := turnStart{Ticket: t.ID, Agent: *t.Agent, Session: j.authSessionID, Reason: turnStartHandoff,
			HandoffID: j.ID, Purpose: j.purposeName(), StartedBy: tracing.SpanContext(ctx)}
		start := !j.collaboration()
		if wake := wakeReason(ctx, tx, *j, sameAgent); wake != "" {
			// The agent is told to act again, perhaps after the ticket waited for a
			// human: a new turn, unless one is open or a handoff to another agent is
			// pending for the ticket.
			in.Reason, in.WakeReason = turnStartWakeup, wake
			in.Session = agentSessionOf(ctx, tx, t.ID, t.Agent.AgentID)
			if j.collaboration() {
				in.HandoffID, in.Purpose = "", ""
			}
			var others int
			_ = tx.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs WHERE ticket_id=? AND id<>? AND status IN ('pending','delivering','failed') AND `+stageHandoffPurposes+notReminder, t.ID, j.ID).Scan(&others)
			start = others == 0
		}
		if start {
			startedTurn = traceTurnStart(ctx, tx, in)
		}
	}
	if err := s.commit(ctx, tx); err != nil {
		return err
	}
	addGuidance(&t, c)
	message := handoffMessage(*j, t)
	switch {
	case j.collaboration():
		message, err = s.collaborationMessage(ctx, *j, t)
		if err != nil {
			return err
		}
	case j.Purpose == purposePullRequestOpen:
		if err := attachPullRequest(ctx, s.db, &t, c); err != nil {
			return err
		}
		message = pullRequestOpenMessage(*j, t)
	case strings.HasPrefix(j.Purpose, "pull_request"):
		w, err := loadPullRequest(ctx, s.db, `id = ?`, j.PullRequestID)
		if err != nil {
			return err
		}
		round, err := currentRound(ctx, s.db, w)
		if err != nil {
			return err
		}
		if w.Status == PRAbandoned {
			round = nil
		}
		items, err := loadItems(ctx, s.db, w.ID)
		if err != nil {
			return err
		}
		if err := attachPullRequest(ctx, s.db, &t, c); err != nil {
			return err
		}
		var spec workflow.Verification
		var previous string
		if round != nil {
			spec, previous = updateChecks(c, t, w, *round)
		}
		message = pullRequestHandoffMessage(*j, t, w, round, items, w.roundLimit(c, t), spec, previous)
	case j.Purpose != "" && j.Purpose != "stage":
		if err := attachReview(ctx, s.db, &t, c); err != nil {
			return err
		}
		r, err := loadReview(ctx, s.db, j.ReviewID)
		if err != nil {
			return err
		}
		message = reviewHandoffMessage(*j, t, r)
	}
	if err := executor.Send(ctx, *j, *t.Agent, message); err != nil {
		return err
	}
	// Answers, messages and pull request rounds wake the agent that already
	// holds the ticket: an event on its turn, not a new turn.
	if !startedTurn && (j.collaboration() || strings.HasPrefix(j.Purpose, "pull_request")) {
		s.traceWake(ctx, t.ID, t.Agent.AgentID, attribute.String(tracing.KeyHandoffPurpose, j.purposeName()), attribute.String(tracing.KeyHandoffID, j.ID))
	}
	return nil
}

type paseoHandoffExecutor struct{}

func (paseoHandoffExecutor) Find(ctx context.Context, j HandoffJob) (string, error) {
	return (agentruntime.Paseo{}).FindHandoffAgent(ctx, j.Source.HostID, j.ID)
}
func (paseoHandoffExecutor) Create(ctx context.Context, j HandoffJob) (string, error) {
	p := j.Definition.Provider.Settings()
	if p.Mode == "" && j.Definition.Provider.Kind == "codex" {
		p.Mode = "auto-review"
	}
	token, err := AgentToken(j.Ticket.Project, j.Ticket.ID, j.ToAgent, j.authSessionID)
	if err != nil {
		return "", err
	}
	return (agentruntime.Paseo{}).CreateHandoffAgent(ctx, agentruntime.Request{
		Token:      token,
		DispatchID: j.ID, AgentName: j.ToAgent, HandoffID: j.ID, TicketID: j.Ticket.ID, Project: j.Ticket.Project,
		Title: j.Ticket.Title, ServerURL: j.ServerURL, Provider: j.Definition.Provider.PaseoName(), Model: p.Model, Thinking: p.Thinking, Mode: p.Mode,
	}, j.Source.HostID, j.Source.WorkspaceID)
}
func (paseoHandoffExecutor) Send(ctx context.Context, j HandoffJob, a Agent, message string) error {
	return (agentruntime.Paseo{}).Notify(ctx, a.HostID, a.AgentID, message)
}

// HandoffWorkers bounds how many handoffs RunHandoffs delivers at once. A
// delivery waits seconds on Paseo, so delivering one at a time would queue
// every ticket behind the others.
const HandoffWorkers = 8

// handoffIdlePoll is how often an idle RunHandoffs looks for due handoffs. The
// lookup reads a small index, so a short interval only costs a query.
const handoffIdlePoll = 200 * time.Millisecond

// RunHandoffs delivers due handoffs until ctx ends, up to HandoffWorkers at a
// time and never two of one ticket at once. It returns after the deliveries it
// started have finished. A nil executor uses Paseo.
func (s *Store) RunHandoffs(ctx context.Context, serverURL string, executor HandoffExecutor) {
	var running sync.WaitGroup
	defer running.Wait()
	slots := make(chan struct{}, HandoffWorkers)
	finished := make(chan struct{}, 1)
	ticker := time.NewTicker(handoffIdlePoll)
	defer ticker.Stop()
	for {
		// Claim until the workers are busy or nothing more is due.
	claiming:
		for ctx.Err() == nil {
			select {
			case slots <- struct{}{}:
			default:
				break claiming
			}
			d, claimed, err := s.claimHandoff(ctx, serverURL)
			if d == nil {
				<-slots
			}
			if err != nil && ctx.Err() == nil {
				slog.Error("agent handoff delivery", "error", err)
			}
			if err != nil || !claimed {
				break
			}
			if d == nil {
				continue // canceled as stale; look for the next one
			}
			running.Add(1)
			go func() {
				defer running.Done()
				if err := d.deliver(ctx, executor); err != nil && ctx.Err() == nil {
					slog.Error("agent handoff delivery", "error", err)
				}
				<-slots
				select {
				case finished <- struct{}{}:
				default:
				}
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-finished:
		}
	}
}

// wakeReason says why a delivery to the ticket's current agent is a wake-up
// that starts a turn when none is open: an answer, a message, a reminder or a
// pull request event. It is empty for stage and review handoffs, the merge
// notice and deliveries to another session.
func wakeReason(ctx context.Context, db dbq, j HandoffJob, sameAgent bool) string {
	switch {
	case j.Purpose == purposeQuestion:
		return "answer"
	case j.Purpose == purposeMessage:
		return "message"
	case !sameAgent:
		return ""
	case j.Purpose == purposePullRequestOpen:
		return "pull_request_open"
	case j.Purpose == "pull_request":
		return pullRequestWakeReason(ctx, db, j)
	}
	return ""
}

// pullRequestWakeReason names what a pull request wake-up is about, from the
// round it opened.
func pullRequestWakeReason(ctx context.Context, db dbq, j HandoffJob) string {
	w, err := loadPullRequest(ctx, db, `id = ?`, j.PullRequestID)
	if err != nil {
		return "pull_request"
	}
	round, err := currentRound(ctx, db, w)
	if err != nil || round == nil || w.Status == PRAbandoned {
		return "pull_request_resumed"
	}
	if round.GrantedBy != "" {
		return "pull_request_resumed"
	}
	for _, label := range round.Items {
		if strings.HasPrefix(label, "K") {
			return "pull_request_check_failed"
		}
	}
	if len(round.Items) > 0 {
		return "pull_request_comment"
	}
	for _, cond := range []struct{ name, reason string }{{ConditionConflict, "pull_request_conflict"}, {ConditionBehind, "pull_request_behind"}, {ConditionHeadMoved, "pull_request_head_moved"}} {
		if hasCondition(round.Conditions, cond.name) {
			return cond.reason
		}
	}
	return "pull_request"
}

// agentSessionOf returns the auth session of an agent's current association.
func agentSessionOf(ctx context.Context, db dbq, ticketID int64, agentID string) string {
	var session string
	_ = db.QueryRowContext(ctx, `SELECT auth_session_id FROM ticket_agents WHERE ticket_id = ? AND agent_id = ? AND released_at IS NULL ORDER BY id DESC LIMIT 1`, ticketID, agentID).Scan(&session)
	return session
}
