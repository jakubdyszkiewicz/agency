package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"agency/internal/tracing"
	"agency/internal/workflow"
)

// purposeRetro marks an agent_handoffs row that asks one stage agent session
// for a retro after its ticket reached done. It is not a stage handoff: it
// never moves the ticket and never changes its current agent.
const purposeRetro = "retro"

// stageHandoffPurposes is the SQL condition that selects stage handoffs and
// wake-ups, as opposed to answers, messages and retro requests.
const stageHandoffPurposes = `purpose NOT IN ('question','message','retro')`

// retroAttempts is how many sends a retro request gets before it is failed.
// Nothing waits on a retro, so a missing session is not retried forever; an
// admin asks again with RequestRetros.
const retroAttempts = 3

// RetroRequest is Agency's durable request to one stage agent session to write a
// retro.
type RetroRequest struct {
	ID        string    `json:"id"`
	AgentName string    `json:"agent_name"`
	AgentID   string    `json:"agent_id"`
	Status    string    `json:"status"`
	Attempts  int       `json:"attempts"`
	Error     string    `json:"error,omitempty"`
	Retros    []string  `json:"retros"`
	CreatedAt time.Time `json:"created_at"`
}

// retroState summarizes the outstanding retro requests of a done ticket for
// its status reason. It is derived on read.
type retroState struct {
	pending     int
	failed      int
	failedAgent string
	failedError string
}

func (r *retroState) reason() string {
	switch {
	case r == nil:
		return ""
	case r.failed > 0:
		msg := withDetail("Retro request to the "+r.failedAgent+" agent failed", r.failedError)
		if r.failed > 1 {
			msg += fmt.Sprintf(" … and %d more", r.failed-1)
		}
		return msg
	case r.pending == 1:
		return "Asking 1 agent for a retro"
	case r.pending > 1:
		return fmt.Sprintf("Asking %d agents for a retro", r.pending)
	}
	return ""
}

// retroRecipients lists the stage agent sessions of a ticket that a retro is
// requested from: every distinct (named agent, session) of a stage agent of
// the ticket's workflow. Reviewers are not stage agents. Released sessions
// count. The latest row of each session carries its host and workspace.
func retroRecipients(ctx context.Context, db dbq, t Ticket, c workflow.Config) ([]Agent, error) {
	stageAgents := map[string]bool{}
	for _, def := range c.Spec.Workflows[t.Workflow].Stages {
		if def.Agent != "" {
			stageAgents[def.Agent] = true
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT a.name, a.runtime, a.host_id, a.workspace_id, a.agent_id, a.claimed_at FROM ticket_agents a
 WHERE a.ticket_id = ? AND a.name <> '' AND a.runtime = 'paseo' AND a.workspace_id <> ''
 AND a.id = (SELECT MAX(n.id) FROM ticket_agents n WHERE n.ticket_id = a.ticket_id AND n.name = a.name AND n.agent_id = a.agent_id)
 ORDER BY a.id`, t.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		var a Agent
		var claimed string
		if err := rows.Scan(&a.Name, &a.Runtime, &a.HostID, &a.WorkspaceID, &a.AgentID, &claimed); err != nil {
			return nil, err
		}
		if !stageAgents[a.Name] {
			continue
		}
		if a.ClaimedAt, err = time.Parse(time.RFC3339Nano, claimed); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// enteredDone reports whether moving to target ends the ticket.
func enteredDone(c workflow.Config, t Ticket, target string) bool {
	return target == "done" || c.Spec.Workflows[t.Workflow].StageDefinition(target).Terminal
}

// queueRetros inserts one retro request per recipient that has none, in the
// transaction that moved the ticket into done. It does nothing when retro
// collection is not enabled. merged, when set, is the pull request whose merge
// moved the ticket: the request for the session that owns the ticket carries
// the merge notice and replaces the pull_request_merged wake-up. It returns
// whether such a combined request exists.
func queueRetros(ctx context.Context, tx dbq, t Ticket, c workflow.Config, merged *prRow) (combined bool, err error) {
	if !c.RetroEnabled() {
		return false, nil
	}
	recipients, err := retroRecipients(ctx, tx, t, c)
	if err != nil {
		return false, err
	}
	for _, a := range recipients {
		behavior, pullRequest := "queue", ""
		if merged != nil && t.Agent != nil && a.AgentID == t.Agent.AgentID && a.Name == merged.StageAgent {
			behavior, pullRequest = "steer", merged.ID
			combined = true
		}
		if err := insertRetroRequest(ctx, tx, t, c, a, behavior, pullRequest); err != nil {
			return false, err
		}
	}
	return combined, nil
}

// insertRetroRequest is idempotent: the unique index allows one request per
// session on a ticket, so asking again leaves the existing request alone.
func insertRetroRequest(ctx context.Context, tx dbq, t Ticket, c workflow.Config, a Agent, behavior, pullRequest string) error {
	now := timeText(time.Now().UTC())
	id := rand.Text()
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_handoffs
 (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, agent_id, purpose, behavior, pull_request_id, next_attempt_at, created_at)
 VALUES (?, ?, 'agency', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, t.ID, a.Name, t.Stage, stageVersion(t), configDigest(c), agentJSON(&a), a.AgentID, purposeRetro, behavior, pullRequest, now, now)
	if err == nil {
		stampHandoffQueue(ctx, tx, res, id, purposeRetro, "agency", a.Name, t.Stage)
	}
	return err
}

// RequestRetros asks the stage agents of a done ticket for a retro: it creates
// the requests that are missing and retries the failed ones. A session that
// was asked is never asked twice. It is an explicit admin action and does not
// need spec.retro to be enabled.
func (s *Store) RequestRetros(ctx context.Context, id int64) (traceRes []RetroRequest, retErr error) {
	ctx, span := tracing.Start(ctx, "retro.request")
	defer func() {
		tracing.End(span, retErr)
	}()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := readTicket(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if err := checkProjectScope(ctx, t); err != nil {
		return nil, err
	}
	if t.ArchivedAt != nil {
		return nil, fmt.Errorf("%w: archived tickets are not asked for retros", ErrConflict)
	}
	if t.Project == "" {
		return nil, fmt.Errorf("%w: the ticket has no project", ErrConflict)
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return nil, err
	}
	if !terminalStage(c, t) {
		return nil, fmt.Errorf("%w: retros are requested when the ticket is done", ErrConflict)
	}
	recipients, err := retroRecipients(ctx, tx, t, c)
	if err != nil {
		return nil, err
	}
	for _, a := range recipients {
		if err := insertRetroRequest(ctx, tx, t, c, a, "queue", ""); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'pending', attempts = 0, last_error = '', next_attempt_at = ? WHERE ticket_id = ? AND purpose = 'retro' AND status = 'failed'`, timeText(time.Now().UTC()), id); err != nil {
		return nil, err
	}
	requests, err := loadRetroRequests(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return requests, tx.Commit()
}

// loadRetroRequests lists a ticket's retro requests, oldest first, with the
// labels of the retros each asked session has submitted.
func loadRetroRequests(ctx context.Context, db dbq, ticketID int64) ([]RetroRequest, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, to_agent, agent_id, status, attempts, last_error, created_at FROM agent_handoffs WHERE ticket_id = ? AND purpose = 'retro' ORDER BY created_at, rowid`, ticketID)
	if err != nil {
		return nil, err
	}
	requests := []RetroRequest{}
	for rows.Next() {
		var r RetroRequest
		var created string
		if err := rows.Scan(&r.ID, &r.AgentName, &r.AgentID, &r.Status, &r.Attempts, &r.Error, &created); err != nil {
			rows.Close()
			return nil, err
		}
		if r.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			rows.Close()
			return nil, err
		}
		r.Retros = []string{}
		requests = append(requests, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range requests {
		labels, err := db.QueryContext(ctx, `SELECT number FROM ticket_retros WHERE ticket_id = ? AND agent_id = ? ORDER BY number`, ticketID, requests[i].AgentID)
		if err != nil {
			return nil, err
		}
		for labels.Next() {
			var n int
			if err := labels.Scan(&n); err != nil {
				labels.Close()
				return nil, err
			}
			requests[i].Retros = append(requests[i].Retros, fmt.Sprintf("R%d", n))
		}
		err = labels.Err()
		labels.Close()
		if err != nil {
			return nil, err
		}
	}
	return requests, nil
}

// attachRetroRequests sets the ticket's retro requests for readers that may
// see them, and the state its status reason is derived from for every reader.
func attachRetroRequests(ctx context.Context, db dbq, t *Ticket, list bool, timeout time.Duration) error {
	t.retro = nil
	if t.ArchivedAt != nil || t.Stage != "done" && !t.Terminal {
		return nil
	}
	requests, err := loadRetroRequests(ctx, db, t.ID)
	if err != nil {
		return err
	}
	if list && len(requests) > 0 {
		t.RetroRequests = requests
	}
	if n := len(outstandingRetroRequests(requests, time.Now(), timeout)); n > 0 {
		t.RetroPending = &n
	}
	state := &retroState{}
	rows, err := db.QueryContext(ctx, `SELECT status, to_agent, last_error FROM agent_handoffs WHERE ticket_id = ? AND purpose = 'retro' AND status IN ('pending','delivering','failed') ORDER BY created_at, rowid`, t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var status, agent, detail string
		if err := rows.Scan(&status, &agent, &detail); err != nil {
			return err
		}
		if status == "failed" {
			if state.failed == 0 {
				state.failedAgent, state.failedError = agent, detail
			}
			state.failed++
		} else {
			state.pending++
		}
	}
	if state.failed > 0 || state.pending > 0 {
		t.retro = state
	}
	return rows.Err()
}

// RetroArchiveTimeout is the default time after a retro request was created
// during which archiving its done ticket needs --force.
// AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT overrides it on the server.
const RetroArchiveTimeout = 15 * time.Minute

// SetRetroArchiveTimeout sets how long after its creation a retro request
// blocks archiving.
func (s *Store) SetRetroArchiveTimeout(d time.Duration) { s.retroArchiveTimeout = d }

// outstandingRetroRequests selects the requests that still block archiving: not
// failed or canceled, not answered by the asked session, and created less than
// timeout ago.
func outstandingRetroRequests(requests []RetroRequest, now time.Time, timeout time.Duration) []RetroRequest {
	var out []RetroRequest
	for _, r := range requests {
		if r.Status == "failed" || r.Status == "canceled" || len(r.Retros) > 0 || !r.CreatedAt.Add(timeout).After(now) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ErrRetrosPending is returned when archiving a ticket whose retros are still
// being collected.
var ErrRetrosPending = errors.New("retros are still being collected")

// retroArchiveConflict is the error that archiving a ticket returns while
// retro requests are outstanding.
func retroArchiveConflict(outstanding []RetroRequest, timeout time.Duration) error {
	var agents []string
	for _, r := range outstanding {
		if !slices.Contains(agents, r.AgentName) {
			agents = append(agents, r.AgentName)
		}
	}
	return fmt.Errorf("%w: %d outstanding retro %s (from %s); each stops blocking when answered, failed or %s after it was asked. Wait for the retros, or archive anyway with --force (API: force=true), which discards them",
		ErrRetrosPending, len(outstanding), pluralWord(len(outstanding), "request", "requests"), strings.Join(agents, ", "), timeout)
}

// retroRequestCurrent reports whether a retro request still makes sense: the
// ticket is not archived and is still done (or in its terminal stage).
// Configuration changes do not cancel it, and turning spec.retro off does not
// cancel queued requests.
func retroRequestCurrent(t Ticket, c workflow.Config) bool {
	return t.ArchivedAt == nil && terminalStage(c, t)
}

// AuthRetroAgent resolves a released stage agent session that Agency asked for a
// retro. It authorizes only the submitRetro operation, until the ticket is
// archived.
func (s *Store) AuthRetroAgent(ctx context.Context, ticketID int64, project, agentName, sessionID string) (string, error) {
	if sessionID == "" || project == "" || agentName == "" {
		return "", ErrAgentConflict
	}
	_, agentID, err := askedSession(ctx, s.db, ticketID, project, agentName, sessionID, "")
	return agentID, err
}

// askedSession finds the latest ticket_agents row of a session that has a
// retro request on the unarchived ticket. runtimeID, when set, must match.
func askedSession(ctx context.Context, db dbq, ticketID int64, project, agentName, sessionID, runtimeID string) (row int64, agentID string, err error) {
	err = db.QueryRowContext(ctx, `SELECT a.id, a.agent_id FROM ticket_agents a JOIN tickets t ON t.id = a.ticket_id
 WHERE t.id = ? AND t.project = ? AND t.archived_at IS NULL AND a.name = ? AND a.auth_session_id = ? AND (? = '' OR a.agent_id = ?)
 AND EXISTS (SELECT 1 FROM agent_handoffs h WHERE h.ticket_id = t.id AND h.purpose = 'retro' AND h.agent_id = a.agent_id AND h.status <> 'canceled')
 ORDER BY a.id DESC LIMIT 1`, ticketID, project, agentName, sessionID, runtimeID, runtimeID).Scan(&row, &agentID)
	if err != nil {
		return 0, "", ErrAgentConflict
	}
	return row, agentID, nil
}

// retroRecipientOf is workerOf for a released session that was asked for a
// retro.
func retroRecipientOf(ctx context.Context, db dbq, t Ticket, c Caller) (int64, error) {
	if c.AgentID == "" || t.Project != c.Project {
		return 0, ErrAgentConflict
	}
	row, _, err := askedSession(ctx, db, t.ID, c.Project, c.Agent, c.Session, c.AgentID)
	return row, err
}

// retroPrompt is Agency's built-in retro prompt. The documentation quotes it.
const retroPrompt = `Write an honest retrospective of your work on this ticket, for the people who
maintain this project and Agency. Its purpose is to make the next ticket go
better, not to grade you. Cover, briefly and concretely:
- where you were blocked, confused, or missing information, and what you
  needed;
- what wasted time or effort, including repeated attempts, dead ends and
  waiting;
- what would have helped: changes to the prompts and instructions, AGENTS.md,
  the repository and its documentation, tooling and environment, or Agency
  itself (its CLI, workflow, messages and guidance).
Name specific files, commands, messages or steps. Say so if something worked
well and should stay. Do not repeat the facts below; explain them.`

// retroMessage builds the message sent to the recipient of a retro request at
// delivery time.
func (s *Store) retroMessage(ctx context.Context, j HandoffJob, t Ticket, c workflow.Config) (string, error) {
	var b strings.Builder
	if j.PullRequestID != "" {
		w, err := loadPullRequest(ctx, s.db, `id = ?`, j.PullRequestID)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "PR #%d (%s) was MERGED. Stop working on it: do not push, comment or run gh on it any more.\n\n", w.Number, w.URL)
	}
	fmt.Fprintf(&b, "Agency retro request %s: ticket %d %q is done.\n", j.ID, t.ID, t.Title)
	w := c.Spec.Workflows[t.Workflow]
	var stages []string
	for _, def := range w.Stages {
		if def.Agent == j.ToAgent {
			stages = append(stages, def.Name)
		}
	}
	if len(stages) > 0 {
		fmt.Fprintf(&b, "You worked on it as the %s agent (%s %s).\n", j.ToAgent, pluralWord(len(stages), "stage", "stages"), joinAnd(stages))
	} else {
		fmt.Fprintf(&b, "You worked on it as the %s agent.\n", j.ToAgent)
	}
	b.WriteString("Agency asks every stage agent of a ticket once for a retro. This is not a new assignment: do not change files, branches, pull requests or the ticket.\n")
	b.WriteString("If you have already answered this request ID, end your turn now. If you submitted a retro earlier, add only what is new.\n\n")
	b.WriteString(retroPrompt)
	b.WriteString("\n")
	if c.Spec.Retro != nil {
		if p := strings.TrimSpace(c.Spec.Retro.Prompt); p != "" {
			b.WriteString("\nProject instructions for this retro:\n" + p + "\n")
		}
	}
	facts, err := retroFacts(ctx, s.db, t, c, j.ToAgent)
	if err != nil {
		return "", err
	}
	b.WriteString("\nFacts Agency recorded for this ticket:\n")
	for _, line := range facts {
		b.WriteString("- " + line + "\n")
	}
	fmt.Fprintf(&b, "\nSubmit the retro with:\nagency ticket retro submit %d --file - <<'EOF'\nYOUR RETRO\nEOF\n", t.ID)
	fmt.Fprintf(&b, "Submit once, at most %d bytes. Then end your turn without further work.\n", MaxRetroText)
	b.WriteString("Other agency ticket commands may be denied to you now; you do not need them.\n")
	return b.String(), nil
}

func pluralWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// maxFactEntries caps each list of the facts summary.
const maxFactEntries = 10

// capList joins at most maxFactEntries entries and counts the rest.
func capList(items []string, sep string) string {
	if len(items) > maxFactEntries {
		return strings.Join(items[:maxFactEntries], sep) + fmt.Sprintf("%s…and %d more", sep, len(items)-maxFactEntries)
	}
	return strings.Join(items, sep)
}

// retroDuration formats a span to the minute, or to the second when shorter.
func retroDuration(d time.Duration) string {
	d = max(d, 0)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	d = d.Round(time.Minute)
	if h := int(d.Hours()); h > 0 {
		if m := int(d.Minutes()) % 60; m > 0 {
			return fmt.Sprintf("%dh%dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

func parseStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// retroFacts summarizes what Agency already records about the ticket, one line per
// kind of fact. Kinds with nothing to report are left out. It reads only
// indexed per-ticket data.
func retroFacts(ctx context.Context, db dbq, t Ticket, c workflow.Config, recipient string) ([]string, error) {
	var facts []string
	w := c.Spec.Workflows[t.Workflow]

	// Stages and the time in each.
	rows, err := db.QueryContext(ctx, `SELECT to_stage, created_at FROM ticket_transitions WHERE ticket_id = ? ORDER BY id`, t.ID)
	if err != nil {
		return nil, err
	}
	type visit struct {
		stage string
		at    time.Time
	}
	visits := []visit{{"backlog", t.CreatedAt}}
	for rows.Next() {
		var stage, at string
		if err := rows.Scan(&stage, &at); err != nil {
			rows.Close()
			return nil, err
		}
		visits = append(visits, visit{stage, parseStamp(at)})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var stageParts []string
	for i, v := range visits {
		if i == len(visits)-1 || v.stage == "backlog" || enteredDone(c, t, v.stage) {
			continue
		}
		part := fmt.Sprintf("%s %s", v.stage, retroDuration(visits[i+1].at.Sub(v.at)))
		if agent := w.StageDefinition(v.stage).Agent; agent != "" {
			part += " (" + agent + ")"
		}
		stageParts = append(stageParts, part)
	}
	if len(stageParts) > 0 {
		total := visits[len(visits)-1].at.Sub(visits[min(1, len(visits)-1)].at)
		facts = append(facts, "Stages: "+capList(stageParts, ", ")+". Total "+retroDuration(total)+" from start to done.")
	}

	// Failed transition attempts.
	rows, err = db.QueryContext(ctx, `SELECT result FROM transition_attempts WHERE ticket_id = ? AND status = 'failed' ORDER BY created_at`, t.ID)
	if err != nil {
		return nil, err
	}
	type edge struct{ from, to string }
	var edges []edge
	attempts := map[edge]int{}
	checks := map[edge]map[string]int{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, err
		}
		var r VerificationResult
		if json.Unmarshal([]byte(raw), &r) != nil {
			continue
		}
		e := edge{r.From, r.To}
		if attempts[e] == 0 {
			edges = append(edges, e)
			checks[e] = map[string]int{}
		}
		attempts[e]++
		for _, ch := range r.Checks {
			if ch.Status != "passed" && ch.Status != "skipped" {
				checks[e][ch.Name]++
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var failed []string
	for _, e := range edges {
		part := fmt.Sprintf("%s → %s %d", e.from, e.to, attempts[e])
		var names []string
		for name, n := range checks[e] {
			names = append(names, fmt.Sprintf("check %s failed %s", name, timesWord(n)))
		}
		slices.Sort(names)
		if len(names) > 0 {
			part += " (" + strings.Join(names, "; ") + ")"
		}
		failed = append(failed, part)
	}
	if len(failed) > 0 {
		facts = append(facts, "Failed transition attempts: "+capList(failed, ", ")+".")
	}

	// Reviews and findings.
	rows, err = db.QueryContext(ctx, `SELECT id, stage, round, max_rounds FROM reviews WHERE ticket_id = ? ORDER BY created_at`, t.ID)
	if err != nil {
		return nil, err
	}
	type reviewRow struct {
		id, stage        string
		round, maxRounds int
	}
	var reviews []reviewRow
	for rows.Next() {
		var r reviewRow
		if err := rows.Scan(&r.id, &r.stage, &r.round, &r.maxRounds); err != nil {
			rows.Close()
			return nil, err
		}
		reviews = append(reviews, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, r := range reviews {
		counts := map[string]int{}
		total := 0
		frows, err := db.QueryContext(ctx, `SELECT status, count(*) FROM review_findings WHERE review_id = ? GROUP BY status`, r.id)
		if err != nil {
			return nil, err
		}
		for frows.Next() {
			var status string
			var n int
			if err := frows.Scan(&status, &n); err != nil {
				frows.Close()
				return nil, err
			}
			counts[status] = n
			total += n
		}
		err = frows.Err()
		frows.Close()
		if err != nil {
			return nil, err
		}
		line := fmt.Sprintf("Review of %s: %s of %d", r.stage, pluralNum(r.round, "round", "rounds"), r.maxRounds)
		if total == 0 {
			line += "; no findings."
		} else {
			var parts []string
			for _, status := range slices.Sorted(mapsKeys(counts)) {
				parts = append(parts, fmt.Sprintf("%d %s", counts[status], status))
			}
			line += fmt.Sprintf("; %s: %s.", pluralNum(total, "finding", "findings"), strings.Join(parts, ", "))
		}
		facts = append(facts, line)
	}

	// Human gates.
	rows, err = db.QueryContext(ctx, `SELECT check_name, created_at, accepted_at FROM human_approvals WHERE ticket_id = ? ORDER BY created_at`, t.ID)
	if err != nil {
		return nil, err
	}
	var gates []string
	for rows.Next() {
		var name, created string
		var accepted sql.NullString
		if err := rows.Scan(&name, &created, &accepted); err != nil {
			rows.Close()
			return nil, err
		}
		if accepted.Valid {
			gates = append(gates, fmt.Sprintf("%s waited %s", name, retroDuration(parseStamp(accepted.String).Sub(parseStamp(created)))))
		} else {
			gates = append(gates, name+" was never accepted")
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(gates) > 0 {
		facts = append(facts, "Human gates: "+capList(gates, ", ")+".")
	}

	// Questions.
	rows, err = db.QueryContext(ctx, `SELECT number, stage, status, escalated_by, answered_by, created_at, finished_at FROM ticket_questions WHERE ticket_id = ? ORDER BY number`, t.ID)
	if err != nil {
		return nil, err
	}
	var questions []string
	for rows.Next() {
		var number int
		var stage, status, escalatedBy, answeredBy, created string
		var finished sql.NullString
		if err := rows.Scan(&number, &stage, &status, &escalatedBy, &answeredBy, &created, &finished); err != nil {
			rows.Close()
			return nil, err
		}
		part := fmt.Sprintf("Q%d in %s", number, stage)
		if escalatedBy != "" {
			part += ", escalated to an admin"
		}
		switch {
		case status == QuestionAnswered && finished.Valid:
			part += ", answered after " + retroDuration(parseStamp(finished.String).Sub(parseStamp(created)))
		case status == QuestionCanceled:
			part += ", canceled"
		default:
			part += ", unanswered"
		}
		questions = append(questions, part)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(questions) > 0 {
		facts = append(facts, "Questions: "+capList(questions, "; ")+".")
	}

	// Messages.
	var fromPeople, fromWorkers int
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(SUM(direction = 'to_worker'), 0), COALESCE(SUM(direction <> 'to_worker'), 0) FROM ticket_messages WHERE ticket_id = ?`, t.ID).Scan(&fromPeople, &fromWorkers); err != nil {
		return nil, err
	}
	if fromPeople+fromWorkers > 0 {
		facts = append(facts, fmt.Sprintf("Messages: %d to the agent from the lead or an admin, %d from agents.", fromPeople, fromWorkers))
	}

	// Pull requests.
	rows, err = db.QueryContext(ctx, `SELECT id, number, round, status, merged_by, merged_at, created_at FROM pull_requests WHERE ticket_id = ? ORDER BY created_at`, t.ID)
	if err != nil {
		return nil, err
	}
	type prFact struct {
		id, status, mergedBy string
		number, round        int
		mergedAt             sql.NullString
		created              string
	}
	var prs []prFact
	for rows.Next() {
		var p prFact
		var by sql.NullString
		if err := rows.Scan(&p.id, &p.number, &p.round, &p.status, &by, &p.mergedAt, &p.created); err != nil {
			rows.Close()
			return nil, err
		}
		p.mergedBy = by.String
		prs = append(prs, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, p := range prs {
		line := fmt.Sprintf("Pull request #%d: %s", p.number, pluralNum(p.round, "round", "rounds"))
		irows, err := db.QueryContext(ctx, `SELECT kind, count(*) FROM pull_request_items WHERE pull_request_id = ? GROUP BY kind`, p.id)
		if err != nil {
			return nil, err
		}
		var items []string
		for irows.Next() {
			var kind string
			var n int
			if err := irows.Scan(&kind, &n); err != nil {
				irows.Close()
				return nil, err
			}
			items = append(items, fmt.Sprintf("%d %s", n, kind))
		}
		err = irows.Err()
		irows.Close()
		if err != nil {
			return nil, err
		}
		slices.Sort(items)
		if len(items) > 0 {
			line += "; items: " + strings.Join(items, ", ")
		}
		if p.status == PRMerged && p.mergedAt.Valid {
			line += "; merged"
			if p.mergedBy != "" {
				line += " by " + p.mergedBy
			}
			line += " " + retroDuration(parseStamp(p.mergedAt.String).Sub(parseStamp(p.created))) + " after it was opened"
		} else {
			line += "; " + p.status
		}
		facts = append(facts, line+".")
	}

	facts = append(facts, "Not recorded by Agency: tool permission prompts and idle time.")
	return facts, nil
}

func timesWord(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

func pluralNum(n int, one, many string) string {
	return fmt.Sprintf("%d %s", n, pluralWord(n, one, many))
}

func mapsKeys[M ~map[K]V, K comparable, V any](m M) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
