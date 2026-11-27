package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agency/internal/workflow"
)

var ErrForbidden = errors.New("not permitted")

// Review statuses. Reviewing, changes_requested and escalated are active.
const (
	ReviewReviewing        = "reviewing"
	ReviewChangesRequested = "changes_requested"
	ReviewApproved         = "approved"
	ReviewEscalated        = "escalated"
	ReviewCanceled         = "canceled"
)

// allFilesMarker ends a changed-files list that Agency could not record completely.
const allFilesMarker = "..."

// dbq is satisfied by both *sql.DB and *sql.Tx.
type dbq interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type ReviewSummary struct {
	ID                   string     `json:"id" yaml:"id"`
	TicketID             int64      `json:"ticket_id" yaml:"ticket_id"`
	Stage                string     `json:"stage" yaml:"stage"`
	Status               string     `json:"status" yaml:"status"`
	Round                int        `json:"round" yaml:"round"`
	MaxRounds            int        `json:"max_rounds" yaml:"max_rounds"`
	Turn                 string     `json:"turn,omitempty" yaml:"turn,omitempty"`
	StageAgent           string     `json:"stage_agent" yaml:"stage_agent"`
	Reviewer             string     `json:"reviewer" yaml:"reviewer"`
	ReviewerAgent        string     `json:"reviewer_agent" yaml:"reviewer_agent"`
	OpenBlockingFindings int        `json:"open_blocking_findings" yaml:"open_blocking_findings"`
	UndecidedSuggestions int        `json:"undecided_suggestions" yaml:"undecided_suggestions"`
	AppliedSuggestions   int        `json:"applied_suggestions" yaml:"applied_suggestions"`
	DeclinedSuggestions  int        `json:"declined_suggestions" yaml:"declined_suggestions"`
	BaseCommit           string     `json:"base_commit" yaml:"base_commit"`
	HeadCommit           string     `json:"head_commit" yaml:"head_commit"`
	ApprovedCommit       string     `json:"approved_commit,omitempty" yaml:"approved_commit,omitempty"`
	DiffRange            string     `json:"diff_range,omitempty" yaml:"diff_range,omitempty"`
	CreatedAt            time.Time  `json:"created_at" yaml:"created_at"`
	FinishedAt           *time.Time `json:"finished_at,omitempty" yaml:"finished_at,omitempty"`

	stageVersion, workflowDigest, checkedCommit, prevCommit string
}

type ReviewVerdict struct {
	Reviewer    string     `json:"reviewer" yaml:"reviewer"`
	Agent       string     `json:"agent" yaml:"agent"`
	Verdict     string     `json:"verdict,omitempty" yaml:"verdict,omitempty"`
	Summary     string     `json:"summary,omitempty" yaml:"summary,omitempty"`
	SubmittedAt *time.Time `json:"submitted_at,omitempty" yaml:"submitted_at,omitempty"`
}

type ReviewRound struct {
	Number       int             `json:"number" yaml:"number"`
	Scope        string          `json:"scope" yaml:"scope"`
	PrevCommit   string          `json:"prev_commit" yaml:"prev_commit"`
	HeadCommit   string          `json:"head_commit" yaml:"head_commit"`
	DiffRange    string          `json:"diff_range,omitempty" yaml:"diff_range,omitempty"`
	ChangedFiles []string        `json:"changed_files" yaml:"changed_files"`
	GrantedBy    string          `json:"granted_by,omitempty" yaml:"granted_by,omitempty"`
	SubmittedAt  time.Time       `json:"submitted_at" yaml:"submitted_at"`
	Verdicts     []ReviewVerdict `json:"verdicts" yaml:"verdicts"`
}

type FindingComment struct {
	ID        int64     `json:"id" yaml:"id"`
	Round     int       `json:"round" yaml:"round"`
	Actor     string    `json:"actor" yaml:"actor"`
	Role      string    `json:"role" yaml:"role"`
	Action    string    `json:"action" yaml:"action"`
	Commit    string    `json:"commit,omitempty" yaml:"commit,omitempty"`
	Message   string    `json:"message,omitempty" yaml:"message,omitempty"`
	CreatedAt time.Time `json:"created_at" yaml:"created_at"`
}

type Finding struct {
	Number      int64            `json:"number" yaml:"number"`
	Reviewer    string           `json:"reviewer" yaml:"reviewer"`
	RoundOpened int              `json:"round_opened" yaml:"round_opened"`
	Severity    string           `json:"severity" yaml:"severity"`
	Status      string           `json:"status" yaml:"status"`
	File        string           `json:"file,omitempty" yaml:"file,omitempty"`
	Line        int              `json:"line,omitempty" yaml:"line,omitempty"`
	Title       string           `json:"title" yaml:"title"`
	Body        string           `json:"body" yaml:"body"`
	ReopenCount int              `json:"reopen_count" yaml:"reopen_count"`
	Comments    []FindingComment `json:"comments" yaml:"comments"`
	id          int64
}

// Review is a full review, including rounds, findings and threads.
type Review struct {
	ReviewSummary `yaml:",inline"`
	Rounds        []ReviewRound `json:"rounds" yaml:"rounds"`
	Findings      []Finding     `json:"findings" yaml:"findings"`
}

// ReviewActor is the authenticated caller of a review operation. Agent is the
// named agent from the token; the role is derived from it on every request.
type ReviewActor struct {
	Subject, Agent string
	Admin          bool
}

func turnFor(status string) string {
	switch status {
	case ReviewReviewing:
		return "reviewer"
	case ReviewChangesRequested, ReviewApproved:
		return "stage_agent"
	case ReviewEscalated:
		return "admin"
	}
	return ""
}

func (r ReviewSummary) active() bool {
	return r.Status == ReviewReviewing || r.Status == ReviewChangesRequested || r.Status == ReviewEscalated
}

const reviewColumns = `r.id, r.ticket_id, r.stage, r.stage_version, r.workflow_digest, r.stage_agent, r.status, r.round, r.max_rounds,
r.base_commit, COALESCE(r.approved_commit, ''), r.checked_commit, r.created_at, r.finished_at,
COALESCE(rr.prev_commit, ''), COALESCE(rr.head_commit, ''), COALESCE(v.reviewer, ''), COALESCE(v.agent, ''),
(SELECT count(*) FROM review_findings f WHERE f.review_id = r.id AND f.severity = 'blocking' AND f.status IN ('open', 'reopened', 'fixed', 'disputed', 'escalated', 'upheld')),
(SELECT count(*) FROM review_findings f WHERE f.review_id = r.id AND f.severity = 'suggestion' AND f.status = 'open'),
(SELECT count(*) FROM review_findings f WHERE f.review_id = r.id AND f.severity = 'suggestion' AND f.status = 'applied'),
(SELECT count(*) FROM review_findings f WHERE f.review_id = r.id AND f.severity = 'suggestion' AND f.status = 'declined')`
const reviewTables = `reviews r LEFT JOIN review_rounds rr ON rr.review_id = r.id AND rr.number = r.round
LEFT JOIN review_verdicts v ON v.review_id = r.id AND v.round = r.round`

func scanReviewSummary(row interface{ Scan(...any) error }) (ReviewSummary, error) {
	var s ReviewSummary
	var created string
	var finished sql.NullString
	err := row.Scan(&s.ID, &s.TicketID, &s.Stage, &s.stageVersion, &s.workflowDigest, &s.StageAgent, &s.Status, &s.Round, &s.MaxRounds,
		&s.BaseCommit, &s.ApprovedCommit, &s.checkedCommit, &created, &finished, &s.prevCommit, &s.HeadCommit, &s.Reviewer, &s.ReviewerAgent, &s.OpenBlockingFindings, &s.UndecidedSuggestions, &s.AppliedSuggestions, &s.DeclinedSuggestions)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	if err != nil {
		return s, err
	}
	if s.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return s, err
	}
	if finished.Valid {
		stamp, err := time.Parse(time.RFC3339Nano, finished.String)
		if err != nil {
			return s, err
		}
		s.FinishedAt = &stamp
	}
	s.Turn = turnFor(s.Status)
	if s.HeadCommit != "" {
		s.DiffRange = s.prevCommit + ".." + s.HeadCommit
	}
	return s, nil
}

// reviewSummary reads one review by ID.
func reviewSummary(ctx context.Context, db dbq, id string) (ReviewSummary, error) {
	return scanReviewSummary(db.QueryRowContext(ctx, `SELECT `+reviewColumns+` FROM `+reviewTables+` WHERE r.id = ?`, id))
}

// currentReview is the newest review of the ticket for its current stage
// version and workflow, whatever its status except canceled.
func currentReview(ctx context.Context, db dbq, t Ticket, c workflow.Config) (*ReviewSummary, error) {
	s, err := scanReviewSummary(db.QueryRowContext(ctx, `SELECT `+reviewColumns+` FROM `+reviewTables+`
 WHERE r.ticket_id = ? AND r.stage = ? AND r.stage_version = ? AND r.workflow_digest = ? AND r.status <> 'canceled'
 ORDER BY r.created_at DESC, r.rowid DESC LIMIT 1`, t.ID, t.Stage, stageVersion(t), configDigest(c)))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return &s, err
}

func reviewCurrent(r ReviewSummary, t Ticket, c workflow.Config) bool {
	return r.Status != ReviewCanceled && t.ArchivedAt == nil && r.Stage == t.Stage && r.stageVersion == stageVersion(t) && r.workflowDigest == configDigest(c)
}

// attachReview loads the ticket's review for its current stage and gives the
// reviewer, whose turn it is, review guidance in place of stage guidance.
func attachReview(ctx context.Context, db dbq, t *Ticket, c workflow.Config) error {
	t.Review = nil
	if t.Project == "" || t.Stage == "backlog" {
		return nil
	}
	var s ReviewSummary
	s, err := scanReviewSummary(db.QueryRowContext(ctx, `SELECT `+reviewColumns+` FROM `+reviewTables+`
 WHERE r.ticket_id = ? AND r.stage = ? AND r.status <> 'canceled' ORDER BY r.created_at DESC, r.rowid DESC LIMIT 1`, t.ID, t.Stage))
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	t.Review = &s
	if t.ArchivedAt != nil || !s.active() || s.Status != ReviewReviewing || t.Agent == nil || t.Agent.Name != s.ReviewerAgent {
		return nil
	}
	if h := t.Handoff; h != nil && (h.Status == "pending" || h.Status == "delivering" || h.Status == "failed") {
		return nil
	}
	t.NextAction, t.NextStages, t.Terminal = "", nil, false
	t.Prompt = ""
	if a, ok := c.Agent(s.ReviewerAgent); ok {
		t.Prompt = strings.TrimSpace(a.Prompt)
	}
	if stage := c.Spec.Workflows[t.Workflow].StageDefinition(t.Stage); stage.Verification.Review != nil {
		for _, rv := range stage.Verification.Review.Reviewers {
			if rv.Name == s.Reviewer && strings.TrimSpace(rv.Prompt) != "" {
				if t.Prompt != "" {
					t.Prompt += "\n\n"
				}
				t.Prompt += strings.TrimSpace(rv.Prompt)
			}
		}
	}
	return nil
}

// loadReview reads a review with its rounds, findings and threads.
func loadReview(ctx context.Context, db dbq, id string) (Review, error) {
	s, err := reviewSummary(ctx, db, id)
	if err != nil {
		return Review{}, err
	}
	r := Review{ReviewSummary: s, Rounds: []ReviewRound{}, Findings: []Finding{}}
	rows, err := db.QueryContext(ctx, `SELECT number, scope, prev_commit, head_commit, changed_files, granted_by, submitted_at FROM review_rounds WHERE review_id = ? ORDER BY number`, id)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		var round ReviewRound
		var files, submitted string
		if err := rows.Scan(&round.Number, &round.Scope, &round.PrevCommit, &round.HeadCommit, &files, &round.GrantedBy, &submitted); err != nil {
			rows.Close()
			return r, err
		}
		if err := json.Unmarshal([]byte(files), &round.ChangedFiles); err != nil || round.ChangedFiles == nil {
			round.ChangedFiles = []string{}
		}
		round.DiffRange = round.PrevCommit + ".." + round.HeadCommit
		if round.SubmittedAt, err = time.Parse(time.RFC3339Nano, submitted); err != nil {
			rows.Close()
			return r, err
		}
		round.Verdicts = []ReviewVerdict{}
		r.Rounds = append(r.Rounds, round)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return r, err
	}
	rows, err = db.QueryContext(ctx, `SELECT round, reviewer, agent, COALESCE(verdict, ''), summary, submitted_at FROM review_verdicts WHERE review_id = ? ORDER BY round, reviewer`, id)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		var number int
		var v ReviewVerdict
		var submitted sql.NullString
		if err := rows.Scan(&number, &v.Reviewer, &v.Agent, &v.Verdict, &v.Summary, &submitted); err != nil {
			rows.Close()
			return r, err
		}
		if submitted.Valid {
			stamp, err := time.Parse(time.RFC3339Nano, submitted.String)
			if err != nil {
				rows.Close()
				return r, err
			}
			v.SubmittedAt = &stamp
		}
		for i := range r.Rounds {
			if r.Rounds[i].Number == number {
				r.Rounds[i].Verdicts = append(r.Rounds[i].Verdicts, v)
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return r, err
	}
	rows, err = db.QueryContext(ctx, `SELECT id, number, reviewer, round_opened, severity, status, file, COALESCE(line, 0), title, body, reopen_count FROM review_findings WHERE review_id = ? ORDER BY number`, id)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		f := Finding{Comments: []FindingComment{}}
		if err := rows.Scan(&f.id, &f.Number, &f.Reviewer, &f.RoundOpened, &f.Severity, &f.Status, &f.File, &f.Line, &f.Title, &f.Body, &f.ReopenCount); err != nil {
			rows.Close()
			return r, err
		}
		r.Findings = append(r.Findings, f)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return r, err
	}
	rows, err = db.QueryContext(ctx, `SELECT c.id, c.finding_id, c.round, c.actor, c.role, c.action, c.commit_hash, c.message, c.created_at
 FROM review_comments c JOIN review_findings f ON f.id = c.finding_id WHERE f.review_id = ? ORDER BY c.id`, id)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var c FindingComment
		var findingID int64
		var created string
		if err := rows.Scan(&c.ID, &findingID, &c.Round, &c.Actor, &c.Role, &c.Action, &c.Commit, &c.Message, &created); err != nil {
			return r, err
		}
		if c.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return r, err
		}
		for i := range r.Findings {
			if r.Findings[i].id == findingID {
				r.Findings[i].Comments = append(r.Findings[i].Comments, c)
			}
		}
	}
	return r, rows.Err()
}

func (r Review) finding(number int64) (*Finding, bool) {
	for i := range r.Findings {
		if r.Findings[i].Number == number {
			return &r.Findings[i], true
		}
	}
	return nil, false
}

func findingLabels(findings []Finding, statuses ...string) string {
	var labels []string
	for _, f := range findings {
		for _, s := range statuses {
			if f.Status == s {
				labels = append(labels, fmt.Sprintf("F%d", f.Number))
			}
		}
	}
	return strings.Join(labels, ", ")
}

func (r Review) count(severity string, statuses ...string) int {
	n := 0
	for _, f := range r.Findings {
		if severity != "" && f.Severity != severity {
			continue
		}
		for _, s := range statuses {
			if f.Status == s {
				n++
			}
		}
	}
	return n
}

// Reviews lists every review of a ticket, oldest first.
func (s *Store) Reviews(ctx context.Context, ticketID int64) ([]Review, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := readTicket(ctx, tx, ticketID); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM reviews WHERE ticket_id = ? ORDER BY created_at, rowid`, ticketID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	reviews := []Review{}
	for _, id := range ids {
		r, err := loadReview(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		reviews = append(reviews, r)
	}
	return reviews, nil
}

// Review reads one review of a ticket.
func (s *Store) Review(ctx context.Context, ticketID int64, reviewID string) (Review, error) {
	r, err := loadReview(ctx, s.db, reviewID)
	if err != nil {
		return Review{}, err
	}
	if r.TicketID != ticketID {
		return Review{}, ErrNotFound
	}
	return r, nil
}

// cancelReviews cancels matching reviews that are not final, and the handoffs
// they queued. With approved set, approved reviews are canceled too. It returns
// the tickets whose reviews were canceled.
func cancelReviews(ctx context.Context, db dbq, reason string, approved bool, where string, args ...any) ([]int64, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	statuses := `'reviewing', 'changes_requested', 'escalated'`
	if approved {
		statuses += `, 'approved'`
	}
	rows, err := db.QueryContext(ctx, `SELECT id, ticket_id FROM reviews WHERE status IN (`+statuses+`) AND `+where, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	var tickets []int64
	for rows.Next() {
		var id string
		var ticket int64
		if err := rows.Scan(&id, &ticket); err != nil {
			rows.Close()
			return nil, err
		}
		ids, tickets = append(ids, id), append(tickets, ticket)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, err := db.ExecContext(ctx, `UPDATE reviews SET status = 'canceled', finished_at = ? WHERE id = ?`, now, id); err != nil {
			return nil, err
		}
		if _, err := db.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = ? WHERE review_id = ? AND status IN ('pending', 'failed')`, reason, id); err != nil {
			return nil, err
		}
	}
	return tickets, nil
}

// cancelStaleReviews cancels reviews of another stage version or workflow.
// Approved reviews of earlier stages stay as history.
func cancelStaleReviews(ctx context.Context, db dbq, t Ticket, c workflow.Config) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = 'Review no longer matches the ticket or workflow' WHERE status IN ('pending', 'failed') AND review_id IN
 (SELECT id FROM reviews WHERE ticket_id = ? AND status IN ('reviewing', 'changes_requested', 'escalated') AND (stage <> ? OR stage_version <> ? OR workflow_digest <> ?))`, t.ID, t.Stage, stageVersion(t), configDigest(c)); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `UPDATE reviews SET status = 'canceled', finished_at = ? WHERE ticket_id = ? AND status IN ('reviewing', 'changes_requested', 'escalated') AND (stage <> ? OR stage_version <> ? OR workflow_digest <> ?)`,
		now, t.ID, t.Stage, stageVersion(t), configDigest(c))
	return err
}

// reviewReason explains a review in progress for ticket status.
func reviewReason(s ReviewSummary) string {
	switch s.Status {
	case ReviewReviewing:
		return fmt.Sprintf("Review %s round %d/%d: the %s agent is reviewing", s.Reviewer, s.Round, s.MaxRounds, s.ReviewerAgent)
	case ReviewChangesRequested:
		if s.UndecidedSuggestions > 0 {
			return fmt.Sprintf("Review %s round %d/%d: the %s agent is addressing %d findings and %d suggestions", s.Reviewer, s.Round, s.MaxRounds, s.StageAgent, s.OpenBlockingFindings, s.UndecidedSuggestions)
		}
		return fmt.Sprintf("Review %s round %d/%d: the %s agent is addressing %d findings", s.Reviewer, s.Round, s.MaxRounds, s.StageAgent, s.OpenBlockingFindings)
	case ReviewApproved:
		if s.UndecidedSuggestions > 0 {
			return fmt.Sprintf("Review %s approved: waiting for the %s agent to decide %d suggestions and request the transition", s.Reviewer, s.StageAgent, s.UndecidedSuggestions)
		}
		return fmt.Sprintf("Review %s approved: waiting for the %s agent to request the transition", s.Reviewer, s.StageAgent)
	case ReviewEscalated:
		return fmt.Sprintf("Review %s escalated: %d findings need a decision", s.Reviewer, s.OpenBlockingFindings)
	}
	return ""
}
