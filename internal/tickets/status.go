package tickets

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"agency/internal/agentstate"
)

// Status is where a ticket is in its lifecycle, independent of its stage.
// It is derived on every read and never stored.
type Status string

const (
	StatusBacklog Status = "backlog"
	StatusWorking Status = "working"
	// StatusAwaitingLead is a worker waiting for the project lead to answer.
	StatusAwaitingLead  Status = "awaiting_lead"
	StatusAwaitingGate  Status = "awaiting_gate"
	StatusAwaitingInput Status = "awaiting_input"
	// StatusAwaitingExternal waits for something outside Agency that is not an admin
	// decision, such as CI or reviewers on GitHub.
	StatusAwaitingExternal Status = "awaiting_external"
	StatusFailed           Status = "failed"
	StatusDone             Status = "done"
	StatusArchived         Status = "archived"
)

// IdleGrace is the default time an agent stays idle before its ticket awaits
// input. Agents are briefly idle between turns and while Agency delivers a
// wake-up. AGENCY_SERVER_AGENT_IDLE_GRACE overrides it on the server.
const IdleGrace = 10 * time.Second

// AgentObserver returns the latest runtime observation of an agent.
type AgentObserver func(agentID string) (agentstate.Observation, bool)

// ApplyStatus sets the ticket's status, reason and current agent observation,
// with the default IdleGrace.
func (t *Ticket) ApplyStatus(observe AgentObserver, now time.Time) {
	t.ApplyStatusWithGrace(observe, now, IdleGrace)
}

// ApplyStatusWithGrace is ApplyStatus with a ticket awaiting input once its
// agent has been idle for grace.
func (t *Ticket) ApplyStatusWithGrace(observe AgentObserver, now time.Time, grace time.Duration) {
	t.AgentState = nil
	var observation *agentstate.Observation
	if t.Agent != nil && observe != nil && t.ArchivedAt == nil {
		if o, ok := observe(t.Agent.AgentID); ok {
			observation = &o
			t.AgentState = &o
		}
	}
	t.Status, t.StatusReason = deriveStatus(*t, observation, now, grace)
}

func deriveStatus(t Ticket, observation *agentstate.Observation, now time.Time, grace time.Duration) (Status, string) {
	status, reason := deriveBaseStatus(t, observation, now, grace)
	// The stage agent works on a round of the pull request.
	if p := t.PullRequest; p != nil && t.ArchivedAt == nil && p.active() && p.Stage == t.Stage && p.RoundOpen && status == StatusWorking && reason == "" {
		agent := p.StageAgent
		if agent == "" && t.Agent != nil {
			agent = t.Agent.Name
		}
		reason = p.roundReason(agent)
	}
	// While the agents iterate on a review, say whose turn it is.
	if r := t.Review; r != nil && status == StatusWorking && r.active() && r.Status != ReviewEscalated && t.ArchivedAt == nil {
		if reason == "" || strings.HasPrefix(reason, "Handing off to") {
			if reason != "" {
				reason = reviewReason(*r) + "; " + strings.ToLower(reason[:1]) + reason[1:]
			} else {
				reason = reviewReason(*r)
			}
		}
	}
	return status, reason
}

func deriveBaseStatus(t Ticket, observation *agentstate.Observation, now time.Time, grace time.Duration) (Status, string) {
	switch {
	case t.ArchivedAt != nil:
		return StatusArchived, ""
	case t.Terminal || t.Stage == "done":
		return StatusDone, t.retro.reason()
	case t.Project != "" && t.Stage == "backlog" && t.Agent == nil && t.dispatch != nil:
		if t.dispatch.InFlight {
			return StatusWorking, fmt.Sprintf("Launching the agent (dispatch %s)", t.dispatch.ID)
		}
		return StatusFailed, withDetail(fmt.Sprintf("Dispatch %s launch outcome is unconfirmed", t.dispatch.ID), t.dispatch.Error) +
			". Agency is reconciling it with Paseo; archive the ticket to abandon it."
	case t.Project == "" || (t.Stage == "backlog" && t.Agent == nil):
		return StatusBacklog, ""
	}
	for _, g := range t.HumanGates {
		if g.Status == "pending" {
			return StatusAwaitingGate, fmt.Sprintf("Waiting for acceptance of %s (%s → %s)", g.Name, g.Stage, g.To)
		}
	}
	if r := t.Review; r != nil && r.Status == ReviewEscalated {
		return StatusAwaitingGate, reviewReason(*r)
	}
	if p := t.PullRequest; p != nil && p.active() && p.Stage == t.Stage {
		switch {
		case p.Status == PRFailed:
			return StatusFailed, p.pollFailure()
		case p.stored == PREscalated:
			return StatusAwaitingGate, p.Escalation
		case p.stored == PRClosed:
			return StatusAwaitingInput, fmt.Sprintf("PR #%d was closed without merging", p.Number)
		}
	}
	if q := t.Question; q != nil && q.active() {
		if status, reason := questionStatus(*q); status != "" {
			return status, reason
		}
	}
	handoff := t.Handoff
	if handoff != nil && handoff.Stage != t.Stage {
		handoff = nil
	}
	if handoff != nil && handoff.Status == "failed" {
		return StatusFailed, withDetail(fmt.Sprintf("Handoff to the %s agent failed", handoff.ToAgent), handoff.Error)
	}
	for _, g := range t.HumanGates {
		if g.Status == "accepted" && g.Wakeup != nil && g.Wakeup.Status == "failed" {
			return StatusFailed, withDetail("Could not wake the agent after acceptance; Agency keeps retrying", g.Wakeup.Error)
		}
	}
	if handoff != nil && (handoff.Status == "pending" || handoff.Status == "delivering") {
		if p := t.PullRequest; p != nil && handoff.Purpose == "pull_request" {
			return StatusWorking, fmt.Sprintf("PR #%d round %d/%d: waking the %s agent", p.Number, p.Round, p.MaxRounds, handoff.ToAgent)
		}
		if handoff.Purpose == purposePullRequestOpen {
			return StatusWorking, fmt.Sprintf("Waking the %s agent to open the PR", handoff.ToAgent)
		}
		return StatusWorking, fmt.Sprintf("Handing off to the %s agent", handoff.ToAgent)
	}
	if d := t.Delivery; d != nil && t.Agent != nil {
		if d.Attempts >= deliveryFailureAttempts && d.Error != "" {
			return StatusFailed, withDetail("Could not deliver "+d.Label+" to the "+d.ToAgent+" agent; Agency keeps retrying", d.Error)
		}
		return StatusWorking, "Delivering " + d.Label
	}
	verifying := t.runningVerification()
	if t.Agent == nil {
		if verifying != "" {
			return StatusWorking, verifying
		}
		return StatusAwaitingInput, "No agent is assigned to this stage"
	}
	// An idle stage agent is expected while Agency waits on GitHub.
	if p := t.PullRequest; p != nil && p.active() && p.Stage == t.Stage && !p.RoundOpen {
		// A thread the reviewer has not answered yet is not ready to merge in
		// practice: say who Agency waits for.
		if p.Ready && !p.answeredThread {
			return StatusAwaitingGate, fmt.Sprintf("PR #%d is ready to merge", p.Number)
		}
		return StatusAwaitingExternal, p.waiting
	}
	// Agency verifies the transition after the agent's turn ended, so the agent
	// being idle or unloaded is expected. Only an agent that needs someone
	// (a permission request, an error, a lost session) takes precedence.
	if verifying != "" {
		if observation != nil {
			if status, reason := agentNeedsSomeone(t, *observation); status != "" {
				return status, reason
			}
		}
		return StatusWorking, verifying
	}
	for _, g := range t.HumanGates {
		if g.Status == "accepted" && g.Wakeup != nil && (g.Wakeup.Status == "pending" || g.Wakeup.Status == "sending") {
			return StatusWorking, "Waking the agent after acceptance"
		}
	}
	if observation == nil {
		return StatusWorking, ""
	}
	if status, reason := agentNeedsSomeone(t, *observation); status != "" {
		return status, reason
	}
	agent := agentLabel(t)
	stopped := agent + " stopped without moving the ticket and is waiting for input"
	if t.reminded {
		stopped = fmt.Sprintf("In %s stage, but no PR has been opened yet; the %s agent stopped after being reminded", t.Stage, t.Agent.Name)
	}
	switch observation.State {
	case agentstate.Idle:
		if now.Sub(observation.Since) < grace {
			return StatusWorking, ""
		}
		return StatusAwaitingInput, stopped
	case agentstate.Closed:
		// Paseo unloads idle sessions; a message resumes them, so this is still waiting.
		return StatusAwaitingInput, stopped
	case agentstate.Unknown:
		return StatusWorking, withDetail("Agent state is unknown", observation.Detail)
	}
	return StatusWorking, ""
}

func agentLabel(t Ticket) string {
	if t.Agent != nil && t.Agent.Name != "" {
		return "The " + t.Agent.Name + " agent"
	}
	return "The agent"
}

// agentNeedsSomeone is the status of an agent that waits for a permission or
// is gone, whatever else Agency is doing.
func agentNeedsSomeone(t Ticket, o agentstate.Observation) (Status, string) {
	agent := agentLabel(t)
	switch {
	case len(o.PendingPermissions) > 0:
		return StatusAwaitingInput, fmt.Sprintf("%s is waiting for permission to use %s", agent, strings.Join(o.PendingPermissions, ", "))
	case o.State == agentstate.Error:
		return StatusFailed, agent + " stopped with an error"
	case o.State == agentstate.Missing:
		return StatusFailed, agent + " session no longer exists in Paseo"
	}
	return "", ""
}

// runningVerification is the reason while Agency verifies a transition out of the
// ticket's current stage, or empty.
func (t Ticket) runningVerification() string {
	if v := t.Verification; v != nil && v.Status == "running" && v.From == t.Stage {
		return fmt.Sprintf("Agency is verifying %s → %s", v.From, v.To)
	}
	return ""
}

func withDetail(message, detail string) string {
	if detail = strings.TrimSpace(detail); detail != "" {
		return message + ": " + detail
	}
	return message
}

// ObservedAgents lists the current agents of tickets that can still progress.
func (s *Store) ObservedAgents(ctx context.Context) ([]agentstate.Target, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT a.host_id, a.agent_id FROM tickets t JOIN ticket_agents a ON a.ticket_id = t.id AND a.released_at IS NULL
 WHERE t.archived_at IS NULL AND t.stage <> 'done' AND a.runtime = 'paseo' ORDER BY a.agent_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []agentstate.Target
	for rows.Next() {
		var target agentstate.Target
		if err := rows.Scan(&target.HostID, &target.AgentID); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A queued retro request waits while its recipient is working, so the
	// recipients of outstanding requests are observed too.
	retroRows, err := s.db.QueryContext(ctx, `SELECT DISTINCT a.host_id, a.agent_id FROM agent_handoffs h JOIN tickets t ON t.id = h.ticket_id
 JOIN ticket_agents a ON a.ticket_id = h.ticket_id AND a.agent_id = h.agent_id
 WHERE h.purpose = 'retro' AND h.status IN ('pending','delivering') AND t.archived_at IS NULL AND a.runtime = 'paseo' ORDER BY a.agent_id`)
	if err != nil {
		return nil, err
	}
	for retroRows.Next() {
		var target agentstate.Target
		if err := retroRows.Scan(&target.HostID, &target.AgentID); err != nil {
			retroRows.Close()
			return nil, err
		}
		if !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	err = retroRows.Err()
	retroRows.Close()
	if err != nil {
		return nil, err
	}
	leads, err := s.observedLeads(ctx)
	if err != nil {
		return nil, err
	}
	for _, lead := range leads {
		if !slices.Contains(targets, lead) {
			targets = append(targets, lead)
		}
	}
	return targets, nil
}

func (p PullRequestSummary) pollFailure() string {
	return withDetail(fmt.Sprintf("PR #%d", p.Number), p.PollError)
}

// questionStatus is the status of a ticket whose worker waits for an answer.
func questionStatus(q Question) (Status, string) {
	asks := fmt.Sprintf("%s: the %s agent asks", q.Label, q.AgentName)
	if q.AgentName == "" {
		asks = q.Label + ": the agent asks"
	}
	body := excerpt(q.Body)
	switch {
	case q.Status == QuestionOpen && q.LeadActive && q.DeliveryError != "":
		return StatusFailed, withDetail("Could not deliver "+q.Label+" to the project lead", q.DeliveryError)
	case q.Status == QuestionOpen && q.LeadActive:
		return StatusAwaitingLead, asks + " the lead: " + body
	case q.EscalatedBy != "":
		return StatusAwaitingInput, fmt.Sprintf("%s escalated by the lead: %s", q.Label, excerpt(q.Escalation))
	case !q.LeadConfigured:
		return StatusAwaitingInput, asks + ": " + body
	}
	return StatusAwaitingInput, asks + ": " + body + " (no project lead is running)"
}

// excerpt is the first line of text, shortened for a status reason.
func excerpt(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if r := []rune(line); len(r) > 120 {
		line = string(r[:119]) + "…"
	}
	return line
}
