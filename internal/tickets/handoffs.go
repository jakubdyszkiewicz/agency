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
	"time"

	"awf/internal/agentruntime"
	"awf/internal/workflow"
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
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs WHERE ticket_id=? AND status IN ('pending','delivering','failed')`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: agent handoff pending; end your turn and let AWF activate the assigned agent", ErrAgentConflict)
	}
	return nil
}

func retryHandoff(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='pending',attempts=0,last_error='',next_attempt_at=? WHERE ticket_id=? AND status='failed'`, time.Now().UTC().Format(time.RFC3339Nano), id)
	return err
}

// queueHandoff is part of the stage-change transaction. No runtime calls occur here.
func queueHandoff(ctx context.Context, tx dbq, t *Ticket, c workflow.Config) error {
	if t.Agent == nil || c.Spec.Workflows[t.Workflow].StageDefinition(t.Stage).Terminal {
		return nil
	}
	to := assignedAgentName(*t, c)
	from := t.Agent.Name
	if from == "" {
		from = assignedAgentName(Ticket{Workflow: t.Workflow, Stage: t.PreviousStage}, c)
	}
	if to == "" || to == from {
		return nil
	}
	if t.Agent.Runtime != "paseo" || t.Agent.WorkspaceID == "" {
		return invalid("automatic agent handoff requires a registered Paseo workspace")
	}
	if c.Spec.AgentRuntime == nil || c.Spec.AgentRuntime.Paseo == nil {
		return invalid("automatic agent handoff requires spec.agentRuntime.paseo")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := tx.ExecContext(ctx, `INSERT INTO agent_handoffs
 (id,ticket_id,from_agent,to_agent,stage,stage_version,workflow_digest,source_agent,next_attempt_at,created_at)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, rand.Text(), t.ID, from, to, t.Stage, stageVersion(*t), configDigest(c), agentJSON(t.Agent), now, now)
	return err
}

const handoffColumns = "id,from_agent,to_agent,stage,status,attempts,last_error,agent_id,purpose,review_id,pull_request_id"

func scanHandoff(row interface{ Scan(...any) error }) (AgentHandoff, error) {
	var h AgentHandoff
	err := row.Scan(&h.ID, &h.FromAgent, &h.ToAgent, &h.Stage, &h.Status, &h.Attempts, &h.Error, &h.AgentID, &h.Purpose, &h.ReviewID, &h.PullRequestID)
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
	h, err := scanHandoff(tx.QueryRowContext(ctx, `SELECT `+handoffColumns+` FROM agent_handoffs WHERE ticket_id=? ORDER BY created_at DESC,rowid DESC LIMIT 1`, t.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	t.Handoff = &h
	if h.Stage == t.Stage && (h.Status == "pending" || h.Status == "delivering" || h.Status == "failed") &&
		(h.Status == "failed" || t.Agent == nil || t.Agent.AgentID != h.AgentID) {
		t.NextAction = "yield"
		t.Prompt = ""
		t.NextStages = nil
	}
	return nil
}

func handoffMessage(j HandoffJob, t Ticket) string {
	return fmt.Sprintf(`AWF handoff %s: you are the named agent %s for ticket %d, stage %s.
AWF has already assigned this ticket to your Paseo session. Do not replace or hand off its owner yourself.
Use AWF_SERVER=%s. Before doing any work, run:
awf ticket show --server '%s' %d
Confirm agent.agent_id is %s (your assigned session ID), stage is %s, and handoff.id is %s. If any differs, stop: this assignment is stale.
This exact handoff ID may be delivered more than once; do not repeat work already completed for this ID.
A different handoff ID is a new stage assignment: re-evaluate current changes and findings, and reuse earlier evidence only after confirming it still applies.
Read AGENTS.md, the existing design and implementation in this shared ticket worktree, and the ticket attachments.
The outgoing agent has been instructed to end its turn. AWF does not wait for its session to become idle.

Ticket: %s
%s

Stage instructions:
%s

When the stage work is complete, request an appropriate transition with awf ticket transition %d.
Follow the transition response. If next_action is yield, end your turn; AWF will activate the next named agent.
If waiting_for_human, end your turn and wait for AWF's wake-up; never approve the human gate yourself.
No next transition is required from a terminal stage.
`, j.ID, j.ToAgent, t.ID, t.Stage, j.ServerURL, j.ServerURL, t.ID, j.AgentID, t.Stage, j.ID, t.Title, t.Description, t.Prompt, t.ID)
}

func jobCurrent(j HandoffJob, t Ticket, c workflow.Config) bool {
	// A pull request round outlives workflow changes: the PR still exists.
	pullRequest := strings.HasPrefix(j.Purpose, "pull_request")
	if t.ArchivedAt != nil || t.Stage != j.Stage || stageVersion(t) != j.stageVersion || (!pullRequest && configDigest(c) != j.digest) || t.Agent == nil {
		return false
	}
	return agentJSON(t.Agent) == j.sourceJSON || (j.AgentID != "" && t.Agent.AgentID == j.AgentID && t.Agent.WorkspaceID == j.Source.WorkspaceID && t.Agent.HostID == j.Source.HostID)
}

// DeliverHandoffs leases one durable handoff. There is deliberately no idle wait.
// Runtime side effects happen after commit. An uncertain create is reconciled by
// its handoff label, never retried as a second new session.
func (s *Store) DeliverHandoffs(ctx context.Context, serverURL string, executor HandoffExecutor) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var j HandoffJob
	var source string
	now := time.Now().UTC()
	err = tx.QueryRowContext(ctx, `SELECT `+handoffColumns+`,ticket_id,stage_version,workflow_digest,source_agent,launch_attempted FROM agent_handoffs
 WHERE (status='pending' AND next_attempt_at<=?) OR (status='delivering' AND lease_until<=?)
 ORDER BY created_at,rowid LIMIT 1`, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano)).Scan(
		&j.ID, &j.FromAgent, &j.ToAgent, &j.Stage, &j.Status, &j.Attempts, &j.Error, &j.AgentID, &j.Purpose, &j.ReviewID, &j.PullRequestID, &j.Ticket.ID, &j.stageVersion, &j.digest, &source, &j.launchAttempted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	j.sourceJSON = source
	j.ServerURL = serverURL
	if err := json.Unmarshal([]byte(source), &j.Source); err != nil {
		return err
	}
	t, err := readTicket(ctx, tx, j.Ticket.ID)
	if err != nil {
		return err
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return err
	}
	if !jobCurrent(j, t, c) {
		if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='canceled',last_error='Ticket, assignment, or workflow changed before delivery' WHERE id=?`, j.ID); err != nil {
			return err
		}
		return tx.Commit()
	}
	j.Ticket = t
	if strings.HasPrefix(j.Purpose, "pull_request") {
		current, err := pullRequestHandoffCurrent(ctx, tx, j)
		if err != nil {
			return err
		}
		if !current {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='canceled',last_error='The pull request changed before delivery' WHERE id=?`, j.ID); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	j.Definition, _ = c.Agent(j.ToAgent)
	var preflightErr error
	if j.AgentID == "" {
		var host, sessionID string
		err := tx.QueryRowContext(ctx, `SELECT agent_id,host_id FROM ticket_agents WHERE ticket_id=? AND name=? ORDER BY id DESC LIMIT 1`, t.ID, j.ToAgent).Scan(&sessionID, &host)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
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
			return err
		}
		if err == nil {
			j.authSessionID = binding
		}
	}
	j.Attempts++
	lease := now.Add(2 * time.Minute).Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status='delivering',attempts=?,agent_id=?,lease_until=? WHERE id=?`, j.Attempts, j.AgentID, lease, j.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if executor == nil {
		executor = paseoHandoffExecutor{}
	}
	runCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	deliverErr := preflightErr
	if deliverErr == nil {
		deliverErr = s.executeHandoff(runCtx, &j, executor)
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	status, detail := "sent", ""
	if deliverErr != nil {
		status, detail = "pending", deliverErr.Error()
		if j.Attempts >= 3 {
			status = "failed"
		}
		if len(detail) > 2000 {
			detail = detail[:2000]
		}
	}
	_, err = s.db.ExecContext(finishCtx, `UPDATE agent_handoffs SET status=?,last_error=?,agent_id=?,next_attempt_at=?,lease_until='' WHERE id=? AND status='delivering' AND lease_until=?`,
		status, detail, j.AgentID, time.Now().UTC().Add(time.Duration(1<<min(j.Attempts, 6))*time.Second).Format(time.RFC3339Nano), j.ID, lease)
	return err
}

func (s *Store) executeHandoff(ctx context.Context, j *HandoffJob, executor HandoffExecutor) error {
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
	if !jobCurrent(*j, t, c) {
		return errors.New("ticket or assignment changed during handoff; destination will not be activated")
	}
	now := time.Now().UTC()
	if t.Agent.AgentID != j.AgentID {
		if _, err := tx.ExecContext(ctx, `UPDATE ticket_agents SET released_at=? WHERE ticket_id=? AND released_at IS NULL`, now.Format(time.RFC3339Nano), t.ID); err != nil {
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
	if err := tx.Commit(); err != nil {
		return err
	}
	addGuidance(&t, c.Spec.Workflows[t.Workflow], c.Spec.Agents...)
	message := handoffMessage(*j, t)
	switch {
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
		message = pullRequestHandoffMessage(*j, t, w, round, items, w.roundLimit(c, t))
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
	return executor.Send(ctx, *j, *t.Agent, message)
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
	return (agentruntime.Paseo{}).NotifyWithCLI(ctx, a.HostID, a.AgentID, j.ID, j.ServerURL, message)
}
func (s *Store) RunHandoffs(ctx context.Context, serverURL string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.DeliverHandoffs(ctx, serverURL, nil); err != nil && ctx.Err() == nil {
			slog.Error("agent handoff delivery", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
