package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agency/internal/github"
	"agency/internal/workflow"
)

// Pull request watch statuses. Watching, escalated and closed are active.
const (
	PRWatching  = "watching"
	PREscalated = "escalated"
	PRClosed    = "closed"
	PRMerged    = "merged"
	PRAbandoned = "abandoned"
	// PRFailed is reported, never stored, while polling keeps failing.
	PRFailed = "failed"
)

// PullRequestPollFailureLimit is how many consecutive failed polls turn the
// watch, and so the ticket, to failed.
const PullRequestPollFailureLimit = 5

// MaxPollBackoff bounds the delay between polls of a failing watch.
const MaxPollBackoff = 15 * time.Minute

// PullRequestActor is the actor recorded when Agency moves a ticket on a merge.
const PullRequestActor = "agency/pull-request"

const activePRStatuses = `'watching', 'escalated', 'closed'`

type PullRequestChecks struct {
	Total   int `json:"total" yaml:"total"`
	Passed  int `json:"passed" yaml:"passed"`
	Failed  int `json:"failed" yaml:"failed"`
	Pending int `json:"pending" yaml:"pending"`
}

// PullRequestItem is something on the PR that the agent must answer or fix.
type PullRequestItem struct {
	Label   string `json:"label" yaml:"label"`
	Kind    string `json:"kind" yaml:"kind"`
	URL     string `json:"url" yaml:"url"`
	Author  string `json:"author,omitempty" yaml:"author,omitempty"`
	Path    string `json:"path,omitempty" yaml:"path,omitempty"`
	Line    int    `json:"line,omitempty" yaml:"line,omitempty"`
	Excerpt string `json:"excerpt,omitempty" yaml:"excerpt,omitempty"`
	RunID   string `json:"run_id,omitempty" yaml:"run_id,omitempty"`
	ReplyTo string `json:"reply_to,omitempty" yaml:"reply_to,omitempty"`
	Status  string `json:"status" yaml:"status"`

	id             int64
	externalID     string
	lastExternalAt time.Time
	lastAgentAt    *time.Time
}

type PullRequestRound struct {
	Number        int        `json:"number" yaml:"number"`
	StartHead     string     `json:"start_head" yaml:"start_head"`
	RemoteHead    string     `json:"remote_head,omitempty" yaml:"remote_head,omitempty"`
	Conditions    []string   `json:"conditions" yaml:"conditions"`
	Items         []string   `json:"items" yaml:"items"`
	GrantedBy     string     `json:"granted_by,omitempty" yaml:"granted_by,omitempty"`
	Message       string     `json:"message,omitempty" yaml:"message,omitempty"`
	OpenedAt      time.Time  `json:"opened_at" yaml:"opened_at"`
	SubmittedAt   *time.Time `json:"submitted_at,omitempty" yaml:"submitted_at,omitempty"`
	SubmittedHead string     `json:"submitted_head,omitempty" yaml:"submitted_head,omitempty"`
}

// PullRequestSummary is the ticket's view of a pull request watch.
type PullRequestSummary struct {
	ID             string            `json:"id" yaml:"id"`
	TicketID       int64             `json:"ticket_id" yaml:"ticket_id"`
	Stage          string            `json:"stage" yaml:"stage"`
	StageAgent     string            `json:"stage_agent,omitempty" yaml:"stage_agent,omitempty"`
	Repository     string            `json:"repository" yaml:"repository"`
	Number         int               `json:"number" yaml:"number"`
	URL            string            `json:"url" yaml:"url"`
	Status         string            `json:"status" yaml:"status"`
	AgentLogin     string            `json:"agent_login" yaml:"agent_login"`
	HeadBranch     string            `json:"head_branch" yaml:"head_branch"`
	BaseBranch     string            `json:"base_branch" yaml:"base_branch"`
	Draft          bool              `json:"draft,omitempty" yaml:"draft,omitempty"`
	Round          int               `json:"round" yaml:"round"`
	MaxRounds      int               `json:"max_rounds" yaml:"max_rounds"`
	RoundOpen      bool              `json:"round_open" yaml:"round_open"`
	Ready          bool              `json:"ready" yaml:"ready"`
	Checks         PullRequestChecks `json:"checks" yaml:"checks"`
	Conditions     []string          `json:"conditions" yaml:"conditions"`
	Items          []PullRequestItem `json:"items" yaml:"items"`
	OpenItems      int               `json:"open_items" yaml:"open_items"`
	ReviewDecision string            `json:"review_decision,omitempty" yaml:"review_decision,omitempty"`
	Escalation     string            `json:"escalation,omitempty" yaml:"escalation,omitempty"`
	PollError      string            `json:"poll_error,omitempty" yaml:"poll_error,omitempty"`
	ObservedAt     *time.Time        `json:"observed_at,omitempty" yaml:"observed_at,omitempty"`
	MergeCommit    string            `json:"merge_commit,omitempty" yaml:"merge_commit,omitempty"`
	MergedAt       *time.Time        `json:"merged_at,omitempty" yaml:"merged_at,omitempty"`
	MergedBy       string            `json:"merged_by,omitempty" yaml:"merged_by,omitempty"`
	Warning        string            `json:"warning,omitempty" yaml:"warning,omitempty"`
	// RequireUpToDate is the stage's setting. BaseHead and BehindBy come from
	// the latest comparison of the PR head with its base and are set only with it.
	RequireUpToDate bool       `json:"require_up_to_date,omitempty" yaml:"require_up_to_date,omitempty"`
	BaseHead        string     `json:"base_head,omitempty" yaml:"base_head,omitempty"`
	BehindBy        *int       `json:"behind_by,omitempty" yaml:"behind_by,omitempty"`
	CreatedAt       time.Time  `json:"created_at" yaml:"created_at"`
	FinishedAt      *time.Time `json:"finished_at,omitempty" yaml:"finished_at,omitempty"`

	// waiting explains why an idle watch waits; see deriveStatus.
	waiting        string
	stored         string
	answeredThread bool
}

// PullRequest is a watch with its observation, rounds and items.
type PullRequest struct {
	Summary   PullRequestSummary `json:"summary" yaml:"summary"`
	CheckRuns []github.Check     `json:"check_runs" yaml:"check_runs"`
	Rounds    []PullRequestRound `json:"rounds" yaml:"rounds"`
	Items     []PullRequestItem  `json:"items" yaml:"items"`
}

// active reports whether the watch still looks after its PR.
func (p PullRequestSummary) active() bool {
	return p.stored == PRWatching || p.stored == PREscalated || p.stored == PRClosed
}

// prRow is a stored watch.
type prRow struct {
	ID, Stage, StageVersion, StageAgent, Repository, URL, AgentLogin    string
	HeadBranch, BaseBranch, Status, SubmittedHead, PollError            string
	Escalation, MergeCommit, MergedBy, Warning, ResumeMessage, ResumeBy string
	TicketID                                                            int64
	Number, Round, ExtraRounds, PollFailures, NoCheckPolls              int
	RoundOpen                                                           bool
	Observation                                                         *github.Observation
	ObservedAt, MergedAt, FinishedAt, NextPollAt                        *time.Time
	CreatedAt                                                           time.Time
}

const prColumns = `id, ticket_id, stage, stage_version, stage_agent, repository, number, url, agent_login, head_branch, base_branch, status,
round, extra_rounds, round_open, submitted_head, observation, observed_at, poll_failures, poll_error, escalation, merge_commit, merged_at, merged_by,
created_at, finished_at, next_poll_at, no_check_polls, warning, resume_message, resume_by`

func parseTime(value string) (time.Time, error) { return time.Parse(time.RFC3339Nano, value) }

func timeText(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func optionalTime(n sql.NullString) (*time.Time, error) {
	if !n.Valid || n.String == "" {
		return nil, nil
	}
	t, err := parseTime(n.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func scanPullRequest(row interface{ Scan(...any) error }) (*prRow, error) {
	var w prRow
	var open int
	var observation string
	var observed, mergedAt, finished, next sql.NullString
	var mergeCommit, mergedBy sql.NullString
	var created string
	err := row.Scan(&w.ID, &w.TicketID, &w.Stage, &w.StageVersion, &w.StageAgent, &w.Repository, &w.Number, &w.URL, &w.AgentLogin, &w.HeadBranch, &w.BaseBranch, &w.Status,
		&w.Round, &w.ExtraRounds, &open, &w.SubmittedHead, &observation, &observed, &w.PollFailures, &w.PollError, &w.Escalation, &mergeCommit, &mergedAt, &mergedBy,
		&created, &finished, &next, &w.NoCheckPolls, &w.Warning, &w.ResumeMessage, &w.ResumeBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	w.RoundOpen = open != 0
	w.MergeCommit, w.MergedBy = mergeCommit.String, mergedBy.String
	if observation != "" && observation != "{}" {
		var o github.Observation
		if err := json.Unmarshal([]byte(observation), &o); err != nil {
			return nil, err
		}
		w.Observation = &o
	}
	if w.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	for target, source := range map[**time.Time]sql.NullString{&w.ObservedAt: observed, &w.MergedAt: mergedAt, &w.FinishedAt: finished, &w.NextPollAt: next} {
		if *target, err = optionalTime(source); err != nil {
			return nil, err
		}
	}
	return &w, nil
}

func loadPullRequest(ctx context.Context, db dbq, where string, args ...any) (*prRow, error) {
	return scanPullRequest(db.QueryRowContext(ctx, `SELECT `+prColumns+` FROM pull_requests WHERE `+where, args...))
}

// activeWatch is the ticket's watch while it still looks after its PR.
func activeWatch(ctx context.Context, db dbq, ticketID int64) (*prRow, error) {
	w, err := loadPullRequest(ctx, db, `ticket_id = ? AND status IN (`+activePRStatuses+`)`, ticketID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return w, err
}

// latestWatch is the newest watch of the ticket, whatever its status.
func latestWatch(ctx context.Context, db dbq, ticketID int64) (*prRow, error) {
	w, err := loadPullRequest(ctx, db, `ticket_id = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`, ticketID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return w, err
}

func loadItems(ctx context.Context, db dbq, watchID string) ([]PullRequestItem, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, kind, label, external_id, reply_to, url, author, path, COALESCE(line, 0), excerpt, run_id, status, last_external_at, last_agent_at
 FROM pull_request_items WHERE pull_request_id = ? ORDER BY id`, watchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []PullRequestItem{}
	for rows.Next() {
		var it PullRequestItem
		var external string
		var agent sql.NullString
		if err := rows.Scan(&it.id, &it.Kind, &it.Label, &it.externalID, &it.ReplyTo, &it.URL, &it.Author, &it.Path, &it.Line, &it.Excerpt, &it.RunID, &it.Status, &external, &agent); err != nil {
			return nil, err
		}
		if it.lastExternalAt, err = parseTime(external); err != nil {
			return nil, err
		}
		if it.lastAgentAt, err = optionalTime(agent); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func loadRounds(ctx context.Context, db dbq, watchID string) ([]PullRequestRound, error) {
	rows, err := db.QueryContext(ctx, `SELECT number, start_head, remote_head, conditions, items, granted_by, message, opened_at, submitted_at, COALESCE(submitted_head, '')
 FROM pull_request_rounds WHERE pull_request_id = ? ORDER BY number`, watchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rounds := []PullRequestRound{}
	for rows.Next() {
		var r PullRequestRound
		var conditions, items, opened string
		var submitted sql.NullString
		if err := rows.Scan(&r.Number, &r.StartHead, &r.RemoteHead, &conditions, &items, &r.GrantedBy, &r.Message, &opened, &submitted, &r.SubmittedHead); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(conditions), &r.Conditions); err != nil || r.Conditions == nil {
			r.Conditions = []string{}
		}
		if err := json.Unmarshal([]byte(items), &r.Items); err != nil || r.Items == nil {
			r.Items = []string{}
		}
		if r.OpenedAt, err = parseTime(opened); err != nil {
			return nil, err
		}
		if r.SubmittedAt, err = optionalTime(submitted); err != nil {
			return nil, err
		}
		rounds = append(rounds, r)
	}
	return rounds, rows.Err()
}

// pullRequestConfig is the stage's pullRequest block of the applied project.
func pullRequestConfig(c workflow.Config, ticket Ticket, stage string) (workflow.PullRequest, bool) {
	s := c.Spec.Workflows[ticket.Workflow].StageDefinition(stage)
	if s.PullRequest == nil {
		return workflow.PullRequest{}, false
	}
	return *s.PullRequest, true
}

func (w *prRow) roundLimit(c workflow.Config, t Ticket) int {
	cfg, _ := pullRequestConfig(c, t, w.Stage)
	return cfg.Rounds() + w.ExtraRounds
}

// Conditions a PR can be in that the agent must fix but does not reply to.
const (
	ConditionConflict  = "conflict"
	ConditionBehind    = "behind"
	ConditionHeadMoved = "head_moved"
)

// requireUpToDate reports whether the watch's stage asks Agency to require the
// branch to contain the base.
func (w *prRow) requireUpToDate(c workflow.Config, t Ticket) bool {
	cfg, _ := pullRequestConfig(c, t, w.Stage)
	return cfg.RequireUpToDate
}

// comparison is the latest comparison of the PR head with its base, only when
// it belongs to the PR's current head.
func (w *prRow) comparison() *github.Comparison { return observedComparison(w.Observation) }

func observedComparison(o *github.Observation) *github.Comparison {
	if o == nil || o.Comparison == nil || o.Comparison.HeadOID == "" || o.Comparison.HeadOID != o.HeadOID || o.Comparison.BaseOID == "" {
		return nil
	}
	return o.Comparison
}

// comparedBehind reports whether the comparison shows the head lacks commits
// of the base.
func (w *prRow) comparedBehind() bool {
	cmp := w.comparison()
	return cmp != nil && cmp.BehindBy > 0
}

// baseConditions are the conditions GitHub reports, whatever the setting.
func (w *prRow) baseConditions() []string {
	conditions := []string{}
	o := w.Observation
	if o == nil || o.State != "OPEN" {
		return conditions
	}
	if o.Mergeable == "CONFLICTING" {
		conditions = append(conditions, ConditionConflict)
	}
	if o.MergeStateStatus == "BEHIND" {
		conditions = append(conditions, ConditionBehind)
	}
	// While a round is open the agent pushes on purpose.
	if !w.RoundOpen && o.HeadOID != "" && w.SubmittedHead != "" && o.HeadOID != w.SubmittedHead {
		conditions = append(conditions, ConditionHeadMoved)
	}
	return conditions
}

func hasCondition(conditions []string, c string) bool {
	for _, x := range conditions {
		if x == c {
			return true
		}
	}
	return false
}

// liveConditions derives the conditions from the latest observation. With
// requireUpToDate a branch compared behind its base is also behind, but only
// when the PR is otherwise ready or a round opens anyway, so that a base that
// moves does not wake every agent.
func (w *prRow) liveConditions(requireUpToDate bool, items []PullRequestItem) []string {
	conditions := w.baseConditions()
	if !requireUpToDate || w.Status != PRWatching || w.RoundOpen || !w.comparedBehind() || hasCondition(conditions, ConditionBehind) || hasCondition(conditions, ConditionConflict) {
		return conditions
	}
	if len(conditions) > 0 || countStatus(items, "open") > 0 || w.readyExceptBase(items) {
		conditions = append(conditions, ConditionBehind)
	}
	return conditions
}

func checkSummary(o *github.Observation) PullRequestChecks {
	var c PullRequestChecks
	if o == nil {
		return c
	}
	for _, check := range o.Checks {
		c.Total++
		switch {
		case check.Failed():
			c.Failed++
		case check.Passed():
			c.Passed++
		default:
			if check.Pending() {
				c.Pending++
			} else {
				c.Failed++
			}
		}
	}
	return c
}

func countStatus(items []PullRequestItem, status string) int {
	n := 0
	for _, it := range items {
		if it.Status == status {
			n++
		}
	}
	return n
}

// readyExceptBase reports whether the PR can be merged, in the latest
// observation, leaving out whether the comparison shows it up to date.
func (w *prRow) readyExceptBase(items []PullRequestItem) bool {
	o := w.Observation
	if w.Status != PRWatching || o == nil || o.State != "OPEN" || o.IsDraft || w.RoundOpen || o.HeadOID != w.SubmittedHead {
		return false
	}
	if len(w.baseConditions()) > 0 || countStatus(items, "open") > 0 || countStatus(items, "rerun") > 0 {
		return false
	}
	c := checkSummary(o)
	if c.Failed > 0 || c.Pending > 0 {
		return false
	}
	// Checks register with a delay: wait one more poll before trusting none.
	if c.Total == 0 && w.NoCheckPolls < 2 {
		return false
	}
	if o.ReviewDecision == "REVIEW_REQUIRED" || o.ReviewDecision == "CHANGES_REQUESTED" {
		return false
	}
	switch o.MergeStateStatus {
	case "BLOCKED", "DIRTY", "UNKNOWN", "":
		return false
	}
	return true
}

// ready reports whether the PR can be merged. With requireUpToDate the latest
// comparison must also show the branch contains the base.
func (w *prRow) ready(requireUpToDate bool, items []PullRequestItem) bool {
	if !w.readyExceptBase(items) {
		return false
	}
	if !requireUpToDate {
		return true
	}
	cmp := w.comparison()
	return cmp != nil && cmp.BehindBy == 0
}

func commentAuthors(items []PullRequestItem, status string) string {
	var names []string
	seen := map[string]bool{}
	for _, it := range items {
		if it.Status == status && it.Author != "" && !seen[it.Author] {
			seen[it.Author] = true
			names = append(names, it.Author)
		}
	}
	return strings.Join(names, ", ")
}

// waitingReason says what an idle watch waits for.
func (w *prRow) waitingReason(requireUpToDate bool, items []PullRequestItem) string {
	prefix := fmt.Sprintf("PR #%d", w.Number)
	o := w.Observation
	if o == nil {
		return prefix + ": waiting for the first observation from GitHub"
	}
	c := checkSummary(o)
	switch {
	case c.Pending > 0 || countStatus(items, "rerun") > 0:
		return fmt.Sprintf("%s: waiting for CI (%d of %d checks finished)", prefix, c.Total-c.Pending, c.Total)
	case o.IsDraft:
		return prefix + " is a draft: waiting for it to be marked ready for review"
	}
	for _, it := range items {
		if it.Kind == "thread" && it.Status == "answered" {
			return fmt.Sprintf("%s: waiting for %s to answer %s", prefix, it.Author, it.Label)
		}
	}
	switch {
	case o.ReviewDecision == "REVIEW_REQUIRED" || o.ReviewDecision == "CHANGES_REQUESTED" || len(o.ReviewRequests) > 0:
		if len(o.ReviewRequests) > 0 {
			return fmt.Sprintf("%s: waiting for review from %s", prefix, strings.Join(o.ReviewRequests, ", "))
		}
		return prefix + ": waiting for review"
	case c.Total == 0 && w.NoCheckPolls < 2:
		return prefix + ": waiting for checks to be registered"
	}
	if requireUpToDate {
		switch {
		case hasCondition(w.liveConditions(true, items), ConditionBehind):
			return fmt.Sprintf("%s: waiting for the %s agent to update the branch with %s", prefix, w.StageAgent, w.BaseBranch)
		case w.readyExceptBase(items) && w.comparison() == nil:
			return fmt.Sprintf("%s: waiting for GitHub to compare the branch with %s", prefix, w.BaseBranch)
		}
	}
	return prefix + ": waiting for GitHub"
}

// summary builds the ticket-facing view of a watch.
func (w *prRow) summary(c workflow.Config, t Ticket, items []PullRequestItem, rounds []PullRequestRound) PullRequestSummary {
	requireUTD := w.requireUpToDate(c, t)
	s := PullRequestSummary{ID: w.ID, TicketID: w.TicketID, Stage: w.Stage, StageAgent: w.StageAgent, Repository: w.Repository, Number: w.Number, URL: w.URL,
		Status: w.Status, stored: w.Status, AgentLogin: w.AgentLogin, HeadBranch: w.HeadBranch, BaseBranch: w.BaseBranch, Round: w.Round, MaxRounds: w.roundLimit(c, t),
		RoundOpen: w.RoundOpen, Checks: checkSummary(w.Observation), Conditions: w.liveConditions(requireUTD, items), Items: []PullRequestItem{}, Escalation: w.Escalation,
		PollError: w.PollError, ObservedAt: w.ObservedAt, MergeCommit: w.MergeCommit, MergedAt: w.MergedAt, MergedBy: w.MergedBy, Warning: w.Warning,
		CreatedAt: w.CreatedAt, FinishedAt: w.FinishedAt, RequireUpToDate: requireUTD}
	if cmp := w.comparison(); requireUTD && cmp != nil {
		behind := cmp.BehindBy
		s.BaseHead, s.BehindBy = cmp.BaseOID, &behind
	}
	if o := w.Observation; o != nil {
		s.Draft, s.ReviewDecision = o.IsDraft, o.ReviewDecision
	}
	s.OpenItems = countStatus(items, "open")
	var latest *PullRequestRound
	if len(rounds) > 0 {
		latest = &rounds[len(rounds)-1]
	}
	if latest != nil {
		if w.RoundOpen {
			s.Conditions = append([]string{}, latest.Conditions...)
		}
		wanted := map[string]bool{}
		for _, label := range latest.Items {
			wanted[label] = true
		}
		for _, it := range items {
			if wanted[it.Label] {
				s.Items = append(s.Items, it)
			}
		}
	}
	if w.PollFailures >= PullRequestPollFailureLimit && s.active() {
		s.Status = PRFailed
	}
	s.Ready = w.ready(requireUTD, items)
	s.waiting = w.waitingReason(requireUTD, items)
	for _, it := range items {
		if it.Kind == "thread" && it.Status == "answered" {
			s.answeredThread = true
		}
	}
	return s
}

// roundReason describes a round in progress for ticket status.
func (p PullRequestSummary) roundReason(agent string) string {
	var parts []string
	threads, comments, checks := 0, 0, 0
	for _, it := range p.Items {
		if it.Status != "open" && it.Status != "answered" && it.Status != "rerun" {
			continue
		}
		switch it.Kind {
		case "thread":
			threads++
		case "comment":
			comments++
		case "check":
			checks++
		}
	}
	plural := func(n int, one, many string) string {
		if n == 1 {
			return fmt.Sprintf("%d %s", n, one)
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	if threads > 0 {
		parts = append(parts, plural(threads, "thread", "threads"))
	}
	if comments > 0 {
		parts = append(parts, plural(comments, "comment", "comments"))
	}
	if checks > 0 {
		parts = append(parts, plural(checks, "failed check", "failed checks"))
	}
	conditions := append([]string{}, p.Conditions...)
	if p.RequireUpToDate {
		// The branch may be behind without GitHub saying so: name what the agent does.
		for i, c := range conditions {
			if c == ConditionBehind {
				conditions[i] = "updating the branch with " + p.BaseBranch
			}
		}
	}
	if len(conditions) > 0 {
		parts = append(parts, strings.Join(conditions, ", "))
	}
	work := "the pull request"
	if len(parts) > 0 {
		work = strings.Join(parts, " and ")
	}
	if len(parts) == 1 && p.RequireUpToDate && len(conditions) == 1 && strings.HasPrefix(conditions[0], "updating") {
		return fmt.Sprintf("PR #%d round %d/%d: the %s agent is %s", p.Number, p.Round, p.MaxRounds, agent, work)
	}
	return fmt.Sprintf("PR #%d round %d/%d: the %s agent is handling %s", p.Number, p.Round, p.MaxRounds, agent, work)
}

func pullRequestPlural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// pullRequestSummary loads the summary of the ticket's newest watch.
func pullRequestSummaryOf(ctx context.Context, db dbq, t Ticket, c workflow.Config) (*PullRequestSummary, error) {
	w, err := latestWatch(ctx, db, t.ID)
	if err != nil || w == nil {
		return nil, err
	}
	items, err := loadItems(ctx, db, w.ID)
	if err != nil {
		return nil, err
	}
	rounds, err := loadRounds(ctx, db, w.ID)
	if err != nil {
		return nil, err
	}
	s := w.summary(c, t, items, rounds)
	return &s, nil
}

// attachPullRequest loads the ticket's pull request, adds the pull request
// guidance to the prompt of its stage and makes the agent yield while Agency
// waits on GitHub.
func attachPullRequest(ctx context.Context, db dbq, t *Ticket, c workflow.Config) error {
	t.PullRequest = nil
	if t.Project == "" || t.Stage == "backlog" {
		return nil
	}
	s, err := pullRequestSummaryOf(ctx, db, *t, c)
	if err != nil {
		return err
	}
	t.PullRequest = s
	cfg, isStage := pullRequestConfig(c, *t, t.Stage)
	if !isStage || t.ArchivedAt != nil {
		return nil
	}
	if s != nil && s.Stage == t.Stage && s.active() && !s.RoundOpen && t.NextAction != "yield" {
		t.NextAction, t.Prompt, t.NextStages = "yield", "", nil
		return nil
	}
	if t.Prompt != "" && t.NextAction != "yield" {
		t.Prompt = strings.TrimSpace(t.Prompt) + "\n\n" + pullRequestGuidance(baseBranchOf(dispatchBase(ctx, db, t.ID)), upToDateGuidance(c, *t, cfg))
	}
	return nil
}

// baseBranchOf is the branch a dispatch base names, or "" for a tag, a commit
// or anything else that does not name a branch.
func baseBranchOf(ref string) string {
	ref = strings.TrimSpace(ref)
	for _, prefix := range []string{"refs/remotes/origin/", "refs/heads/", "origin/"} {
		if strings.HasPrefix(ref, prefix) {
			ref = strings.TrimPrefix(ref, prefix)
			break
		}
	}
	switch {
	case ref == "" || strings.HasPrefix(ref, "refs/") || ref == "HEAD" || strings.HasPrefix(ref, "-"):
		return ""
	case strings.ContainsAny(ref, "~^:?*[\\ ") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".lock"):
		return ""
	}
	if len(ref) >= 7 && len(ref) <= 64 && isHex(ref) {
		return ""
	}
	return ref
}

func isHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// upToDateGuidance is the paragraph of the prompt about requireUpToDate, or "".
func upToDateGuidance(c workflow.Config, t Ticket, cfg workflow.PullRequest) string {
	if !cfg.RequireUpToDate {
		return ""
	}
	text := "This project requires the branch to contain the current base branch before the PR is ready: when the base moves, Agency wakes you to merge it"
	if previous, ok := c.Spec.Workflows[t.Workflow].PreviousStage(t.Stage); ok {
		for _, check := range previous.Verification.Checks {
			if check.Command != nil {
				return text + fmt.Sprintf(", and runs the %s stage's checks on the result.", previous.Name)
			}
		}
	}
	return text + "."
}

func pullRequestGuidance(base, upToDate string) string {
	create := "gh pr create"
	target := "Target the repository's default branch."
	if base != "" {
		create = "gh pr create --base " + base
		target = fmt.Sprintf("The PR must target %s, where this ticket started.", base)
	}
	text := fmt.Sprintf(`## Pull request

This stage ends when a human merges the pull request. You do all the work on GitHub with gh and git, with the GitHub account configured in your environment; never log in to gh with another account. Agency watches the PR, wakes you when something needs you, and moves the ticket when the PR is merged.

Entering the stage: push the branch and open the PR yourself with %s, following the stage instructions for the title, body, reviewers and labels. %s Then run agency ticket transition and end your turn.

On every wake-up: run agency ticket show to see the round, then read the threads and comments in full with gh. Handle conditions first: pull if someone else pushed; otherwise merge the base branch into yours (never rebase, never force-push). Then fix failed checks, using gh run view RUN --log-failed. Re-run a check only if its failure is unrelated to the change, and say why in a PR comment. Then answer every item in its thread: either fix it and reply "Fixed in COMMIT" and what changed, or explain why no change is made. Disagree when a suggestion is wrong, out of scope or conflicts with the design, and say what would change your mind; never answer only to please the reviewer. Commit and push, then run agency ticket transition and end your turn.

Never merge, close or re-target the PR, never resolve other people's threads, never change the PR's reviewers after opening it, and never rebase or force-push. Use agency ticket pr escalate -m MESSAGE when you cannot make progress: a failure not caused by this change, a request that contradicts the ticket, or a decision only a human can make. Never poll GitHub while waiting; Agency wakes you. After a "PR merged" notification, stop.`, create, target)
	if upToDate != "" {
		text += "\n\n" + upToDate
	}
	return text
}

func shortText(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > n {
		return string(runes[:n]) + "…"
	}
	return text
}

func marshalList(values []string) string {
	if values == nil {
		values = []string{}
	}
	data, _ := json.Marshal(values)
	return string(data)
}
