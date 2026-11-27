package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/tracing"
	"agency/internal/workflow"

	"go.opentelemetry.io/otel/attribute"
)

var ErrInvalid = errors.New("invalid input")
var ErrConflict = errors.New("workflow conflicts with existing tickets")
var ErrProjectNotFound = errors.New("project not found")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

type ApplyResult struct {
	Project string `json:"project"`
	Changed bool   `json:"changed"`
	// EndedLead is the lead session the apply ended because spec.lead was
	// removed or names another agent. The caller stops its runtime agent.
	EndedLead *LeadSession `json:"-"`
}

func (s *Store) Apply(ctx context.Context, config workflow.Config) (ApplyResult, error) {
	config = config.Normalized()
	if err := config.Validate(); err != nil {
		return ApplyResult{}, invalid("%s", err)
	}
	for name, w := range config.Spec.Workflows {
		for _, stage := range w.Stages {
			for _, check := range stage.Verification.Checks {
				if err := agentruntime.CheckFitsTerminal(check); err != nil {
					return ApplyResult{}, invalid("workflow %q, stage %s: check %q: %s; move the commands into a script in the repository", name, stage.Name, check.Name, err)
				}
			}
		}
	}
	data, err := json.Marshal(config)
	if err != nil {
		return ApplyResult{}, err
	}
	result := ApplyResult{Project: config.Metadata.Project}
	ctx = s.spanScope(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	var current string
	err = tx.QueryRowContext(ctx, `SELECT config FROM projects WHERE name = ?`, result.Project).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	if current == string(data) {
		return result, nil
	}
	var running int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM transition_attempts a JOIN tickets t ON t.id = a.ticket_id WHERE t.project = ? AND a.status = 'running'`, result.Project).Scan(&running); err != nil {
		return result, err
	}
	if running > 0 {
		return result, fmt.Errorf("%w: transition verification is running for this project", ErrConflict)
	}
	var delivering int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs h JOIN tickets t ON t.id=h.ticket_id WHERE t.project=? AND h.status='delivering'`, result.Project).Scan(&delivering); err != nil {
		return result, err
	}
	if delivering > 0 {
		return result, fmt.Errorf("%w: agent handoff is being delivered for this project", ErrConflict)
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT workflow, stage FROM tickets WHERE project = ?`, result.Project)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var name, stage string
		if err := rows.Scan(&name, &stage); err != nil {
			rows.Close()
			return result, err
		}
		w, exists := config.Spec.Workflows[name]
		_, stageExists := w.Stage(stage)
		if !exists || !stageExists {
			rows.Close()
			return result, fmt.Errorf("%w: cannot remove workflow %q or stage %q while tickets occupy it", ErrConflict, name, stage)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO projects (name, config) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET config = excluded.config`, result.Project, string(data))
	if err != nil {
		return result, err
	}
	// Removing the lead or naming another agent ends the running lead session.
	if lead, err := currentLead(ctx, tx, result.Project); err != nil {
		return result, err
	} else if lead != nil && (config.Spec.Lead == nil || config.Spec.Lead.Agent != lead.AgentName) {
		now := time.Now().UTC()
		by := actorSubject(ctx)
		if by == "" {
			by = "apply"
		}
		if err := endLead(ctx, tx, *lead, by, true, now); err != nil {
			return result, err
		}
		lead.Status, lead.EndedAt, lead.EndedBy = LeadEnded, &now, by
		result.EndedLead = lead
	}
	// A review belongs to one workflow digest, like a gate.
	canceled, err := cancelReviews(ctx, tx, "Workflow changed", true, `stage_version = (SELECT updated_at FROM tickets WHERE id = reviews.ticket_id) AND ticket_id IN (SELECT id FROM tickets WHERE project = ?)`, result.Project)
	if err != nil {
		return result, err
	}
	// A reviewer left holding the ticket hands it back to the stage's agent, which
	// starts a new review when it next requests the transition.
	seen := map[int64]bool{}
	for _, id := range canceled {
		if seen[id] {
			continue
		}
		seen[id] = true
		t, err := readTicket(ctx, tx, id)
		if err != nil {
			return result, err
		}
		if t.Agent != nil && t.Agent.Name != assignedAgentName(t, config) {
			if err := queueHandoff(ctx, tx, &t, config); err != nil {
				return result, err
			}
		}
	}
	result.Changed = true
	return result, s.commit(ctx, tx)
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func projectConfig(ctx context.Context, db querier, name string) (workflow.Config, error) {
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT config FROM projects WHERE name = ?`, name).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return workflow.Config{}, ErrProjectNotFound
	} else if err != nil {
		return workflow.Config{}, err
	}
	return decodeStoredProject(raw)
}

func (s *Store) Project(ctx context.Context, name string) (workflow.Config, error) {
	return projectConfig(ctx, s.db, name)
}

func readTicket(ctx context.Context, db querier, id int64) (Ticket, error) {
	return scanTicket(db.QueryRowContext(ctx, `SELECT `+ticketColumns+` FROM `+ticketTables+` WHERE t.id = ?`, id))
}

func scanTicket(row interface{ Scan(...any) error }) (Ticket, error) {
	var t Ticket
	var created, updated string
	var agentName, runtime, hostID, workspaceID, agentID, claimedAt sql.NullString
	var archived sql.NullString
	err := row.Scan(&t.ID, &t.Title, &t.Description, &t.Project, &t.Workflow, &t.Stage, &created, &updated, &archived, &agentName, &runtime, &hostID, &workspaceID, &agentID, &claimedAt, &t.CreatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return t, err
	}
	t.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return t, err
	}
	if archived.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, archived.String)
		if err != nil {
			return t, err
		}
		t.ArchivedAt = &stamp
	}
	if agentID.Valid {
		claimed, err := time.Parse(time.RFC3339Nano, claimedAt.String)
		if err != nil {
			return t, err
		}
		t.Agent = &Agent{Name: agentName.String, Runtime: runtime.String, HostID: hostID.String, WorkspaceID: workspaceID.String, AgentID: agentID.String, ClaimedAt: claimed}
	}
	return t, err
}

func (s *Store) Get(ctx context.Context, id int64) (Ticket, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return Ticket{}, err
	}
	if t.Project != "" {
		config, err := projectConfig(ctx, tx, t.Project)
		if err != nil {
			return Ticket{}, err
		}
		addGuidance(&t, config)
		t.HumanGates, err = currentGates(ctx, tx, t, config)
		if err != nil {
			return Ticket{}, err
		}
	}
	if err := loadExecution(ctx, tx, &t); err != nil {
		return Ticket{}, err
	}
	if err := s.attachDispatch(ctx, tx, &t); err != nil {
		return Ticket{}, err
	}
	if t.Project != "" {
		config, err := projectConfig(ctx, tx, t.Project)
		if err != nil {
			return Ticket{}, err
		}
		if err := attachReview(ctx, tx, &t, config); err != nil {
			return Ticket{}, err
		}
		if err := attachPullRequest(ctx, tx, &t, config); err != nil {
			return Ticket{}, err
		}
		if err := attachQuestion(ctx, tx, &t, config); err != nil {
			return Ticket{}, err
		}
	}
	t.Verification, err = latestVerification(ctx, tx, id)
	if err != nil {
		return Ticket{}, err
	}
	if !workerView(ctx) {
		if err := countRetros(ctx, tx, &t); err != nil {
			return Ticket{}, err
		}
	}
	if err := attachRetroRequests(ctx, tx, &t, !workerView(ctx), s.retroArchiveTimeout); err != nil {
		return Ticket{}, err
	}
	return t, nil
}

func (s *Store) Transition(ctx context.Context, id int64, target string) (Ticket, error) {
	return s.TransitionAs(ctx, id, target, "")
}
func (s *Store) TransitionAs(ctx context.Context, id int64, target, actor string) (Ticket, error) {
	return s.transitionAs(ctx, id, target, actor, "", "", "")
}

// TransitionAsBound checks session ownership in the transition transaction.
func (s *Store) TransitionAsBound(ctx context.Context, id int64, target, actor, project, name, session string) (Ticket, error) {
	if actor == "" || session == "" {
		return Ticket{}, ErrAgentConflict
	}
	return s.transitionAs(ctx, id, target, actor, project, name, session)
}

func (s *Store) transitionAs(ctx context.Context, id int64, target, actor, project, name, session string) (Ticket, error) {
	ctx, span := tracing.Start(ctx, "ticket.transition")
	if name != "" {
		span.SetAttributes(attribute.String(tracing.KeyAgentName, name))
	}
	t, err := s.transitionTicket(ctx, id, target, actor, project, name, session)
	var failure *VerificationFailure
	outcome := "passed"
	switch {
	case err == nil:
		span.SetAttributes(attribute.String(tracing.KeyTransitionFrom, t.PreviousStage), attribute.String(tracing.KeyTransitionTo, t.Stage))
	case errors.As(err, &failure):
		span.SetAttributes(attribute.String(tracing.KeyTransitionFrom, failure.Result.From), attribute.String(tracing.KeyTransitionTo, failure.Result.To), attribute.String("agency.attempt.status", failure.Result.Status))
		outcome = "failed"
		if strings.HasPrefix(failure.Result.Status, "waiting_for_") {
			outcome = failure.Result.Status
		}
	case isRefusal(err):
		outcome = "refused"
	default:
		outcome = "failed"
	}
	span.SetAttributes(attribute.String(tracing.KeyTransitionResult, outcome))
	switch {
	case failure != nil && outcome != "failed":
		tracing.End(span, nil)
		return t, &VerificationFailure{Result: failure.Result}
	case outcome == "refused":
		tracing.EndRefused(span, err.Error())
	default:
		tracing.End(span, err)
	}
	return t, err
}

// isRefusal reports whether err is a routine refusal that the API answers with
// a 4xx status: the caller must act on it, Agency did not fail.
func isRefusal(err error) bool {
	for _, target := range []error{ErrInvalid, ErrForbidden, ErrNotFound, ErrProjectNotFound, ErrNoLead, ErrConflict, ErrAgentConflict, ErrDispatchConflict, ErrVerificationBusy, ErrLeadConflict, ErrRetrosPending} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func (s *Store) transitionTicket(ctx context.Context, id int64, target, actor, project, name, session string) (Ticket, error) {
	if t, ok, err := s.attachAttempt(ctx, id, target, actor, session); ok {
		return t, err
	}
	ctx = s.spanScope(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	if err := checkTransitionIdle(ctx, tx, id); err != nil {
		return Ticket{}, err
	}
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return Ticket{}, err
	}
	if t.ArchivedAt != nil {
		return Ticket{}, fmt.Errorf("%w: archived tickets cannot transition", ErrConflict)
	}
	if t.Project == "" {
		return Ticket{}, invalid("ticket is not assigned to a project workflow")
	}
	config, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return Ticket{}, err
	}
	if err := cancelStaleReviews(ctx, tx, t, config); err != nil {
		return Ticket{}, err
	}
	if actor != "" {
		if err := checkCollaborationIdle(ctx, tx, t); err != nil {
			return Ticket{}, err
		}
	}
	if target == "" {
		if err := loadExecution(ctx, tx, &t); err != nil {
			return Ticket{}, err
		}
		// A round-0 reminder is not the stage's handoff: the request starts
		// the watch, or an admin moves on, instead of retrying the reminder.
		if t.Handoff != nil && t.Handoff.Stage == t.Stage && t.Handoff.Purpose != purposePullRequestOpen && (t.Handoff.Status == "failed" || t.Handoff.Status == "pending") {
			target = t.Stage
		} else {
			for _, edge := range config.Spec.Workflows[t.Workflow].Transitions {
				if edge.From == t.Stage {
					target = edge.To
					break
				}
			}
			if target == "" {
				return Ticket{}, invalid("ticket has no next stage")
			}
		}
	}
	_, ok := config.Spec.Workflows[t.Workflow].Stage(target)
	if !ok {
		return Ticket{}, invalid("stage %q does not exist in workflow %q", target, t.Workflow)
	}
	if session != "" {
		var active int
		err := tx.QueryRowContext(ctx, `SELECT count(*) FROM ticket_agents WHERE ticket_id=? AND agent_id=? AND name=? AND auth_session_id=? AND released_at IS NULL`, id, actor, name, session).Scan(&active)
		if err != nil {
			return Ticket{}, err
		}
		if active != 1 || t.Project != project {
			return Ticket{}, ErrAgentConflict
		}
	}
	if actor != "" && (t.Agent == nil || t.Agent.AgentID != actor) {
		return Ticket{}, fmt.Errorf("%w: this session no longer owns the ticket; end your turn", ErrAgentConflict)
	}
	if actor != "" && target != t.Stage && t.Agent.Name != "" && assignedAgentName(t, config) != "" && t.Agent.Name != assignedAgentName(t, config) {
		return Ticket{}, fmt.Errorf("%w: this stage is assigned to another named agent; end your turn", ErrAgentConflict)
	}
	t.PreviousStage = t.Stage
	// A no-op never reruns checks or writes transition history.
	if t.Stage == target {
		if err := retryHandoff(ctx, tx, id); err != nil {
			return Ticket{}, err
		}
		if err := pendingHandoff(ctx, tx, id); err == nil {
			if err := queueHandoff(ctx, tx, &t, config); err != nil {
				return Ticket{}, err
			}
		} else if !errors.Is(err, ErrAgentConflict) {
			return Ticket{}, err
		}
		addGuidance(&t, config)
		if err := loadExecution(ctx, tx, &t); err != nil {
			return Ticket{}, err
		}
		if err := s.commit(ctx, tx); err != nil {
			return Ticket{}, err
		}
		return t, nil
	}
	if err := pendingHandoff(ctx, tx, id); err != nil {
		return Ticket{}, err
	}
	if _, ok := pullRequestConfig(config, t, t.Stage); ok && t.Stage != "backlog" {
		// A pull request stage ends with the merge, not with the agent's request.
		return s.pullRequestTransition(ctx, tx, t, config, target, actor, session)
	}
	w := config.Spec.Workflows[t.Workflow]
	var selected *workflow.Verification
	declared := false
	for _, edge := range w.Transitions {
		if edge.From == t.Stage && edge.To == target {
			declared = true
			if edge.Required() {
				v := edge.Verification
				selected = &v
			}
		}
	}
	if !declared {
		return Ticket{}, invalid("transition from %s to %s is not the next stage", t.Stage, target)
	}
	if selected != nil {
		return s.verifiedTransition(ctx, tx, t, target, actor, session, config, *selected)
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `UPDATE tickets SET stage = ?, updated_at = ? WHERE id = ?`, target, now.Format(time.RFC3339Nano), id)
	if err != nil {
		return Ticket{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ticket_transitions (ticket_id, from_stage, to_stage, created_at) VALUES (?, ?, ?, ?)`, id, t.Stage, target, now.Format(time.RFC3339Nano))
	if err != nil {
		return Ticket{}, err
	}
	if err := cancelQuestions(ctx, tx, id, "ticket moved to "+target); err != nil {
		return Ticket{}, err
	}
	traceStageChange(ctx, tx, t, config, target, "transition", now)
	t.Stage, t.UpdatedAt = target, now
	if err := queueHandoff(ctx, tx, &t, config); err != nil {
		return Ticket{}, err
	}
	traceStageTurn(ctx, tx, t, config)
	if enteredDone(config, t, target) {
		if _, err := queueRetros(ctx, tx, t, config, nil); err != nil {
			return Ticket{}, err
		}
	}
	addGuidance(&t, config)
	if err := loadExecution(ctx, tx, &t); err != nil {
		return Ticket{}, err
	}
	return t, s.commit(ctx, tx)
}

// addGuidance sets the stage guidance of a ticket in a project: the stage and
// agent prompts, the next stage and how to ask questions and send messages.
func addGuidance(t *Ticket, c workflow.Config) {
	w := c.Spec.Workflows[t.Workflow]
	addStageGuidance(t, w, c.Spec.Agents...)
	t.StageVerification = nil
	if stage := w.StageDefinition(t.Stage); t.Project != "" && t.ArchivedAt == nil && t.Stage != "backlog" && !stage.Terminal && stage.PullRequest == nil && stage.Verification.Required() {
		v := stage.Verification
		t.StageVerification = &v
	}
	if t.Project == "" || t.ArchivedAt != nil || t.Terminal || t.NextAction == "yield" {
		return
	}
	if t.Prompt != "" {
		t.Prompt += "\n\n"
	}
	t.Prompt += collaborationGuidance(t.ID, leadConfigured(c))
}

// addStageGuidance offers the next stage in the workflow order.
func addStageGuidance(t *Ticket, w workflow.Workflow, agents ...workflow.AgentDefinition) {
	stage := w.StageDefinition(t.Stage)
	t.NextAction = ""
	t.Prompt, t.Terminal = stage.Prompt, stage.Terminal
	for _, a := range agents {
		if a.Name == stage.Agent && a.Prompt != "" {
			t.Prompt = strings.TrimSpace(a.Prompt)
			if stage.Prompt != "" {
				t.Prompt += "\n\n" + strings.TrimSpace(stage.Prompt)
			}
			break
		}
	}
	t.NextStages = nil
	if t.Agent != nil && t.Agent.Name != "" && stage.Agent != "" && t.Agent.Name != stage.Agent && !stage.Terminal {
		t.NextAction = "yield"
		t.Prompt = ""
		return
	}
	if t.ArchivedAt != nil {
		return
	}
	if t.Stage == "backlog" {
		instruction := fmt.Sprintf("This ticket is in backlog. Agency assigns the agent during dispatch; agents should not claim the ticket themselves. Once assigned, transition to %s and follow its instructions.", w.StartStage)
		if t.Prompt != "" {
			t.Prompt += "\n\n"
		}
		t.Prompt += instruction
		t.NextStages = []string{w.StartStage}
		return
	}
	if stage.Terminal {
		return
	}
	for _, edge := range w.Transitions {
		if edge.From == t.Stage {
			t.NextStages = []string{edge.To}
			break
		}
	}
}

// decodeStoredProject reads a stored project definition.
func decodeStoredProject(raw string) (workflow.Config, error) {
	return workflow.DecodeStored([]byte(raw))
}

// TicketProject resolves a ticket's project for authorization.
func (s *Store) TicketProject(ctx context.Context, id int64) (string, error) {
	var project string
	err := s.db.QueryRowContext(ctx, `SELECT project FROM tickets WHERE id = ?`, id).Scan(&project)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return project, err
}
