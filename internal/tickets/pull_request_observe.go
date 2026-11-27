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

	"agency/internal/github"
	"agency/internal/tracing"
	"agency/internal/verification"
	"agency/internal/workflow"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// stageEnteredBefore reports whether the ticket's current visit to its stage
// began before the watch did, so the watch still belongs to this visit.
func stageEnteredBefore(ctx context.Context, db dbq, t Ticket, w *prRow) (bool, error) {
	var entered sql.NullString
	err := db.QueryRowContext(ctx, `SELECT created_at FROM ticket_transitions WHERE ticket_id = ? AND to_stage = ? ORDER BY id DESC LIMIT 1`, t.ID, t.Stage).Scan(&entered)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	at, err := parseTime(entered.String)
	if err != nil {
		return false, err
	}
	return !at.After(w.CreatedAt), nil
}

// watchCurrent reports whether the watch still belongs to the ticket's stage.
func watchCurrent(ctx context.Context, db dbq, t Ticket, c workflow.Config, w *prRow) (bool, error) {
	if t.ArchivedAt != nil || t.Project == "" || t.Stage != w.Stage {
		return false, nil
	}
	if _, ok := pullRequestConfig(c, t, t.Stage); !ok {
		return false, nil
	}
	return stageEnteredBefore(ctx, db, t, w)
}

func abandonWatch(ctx context.Context, db dbq, w *prRow, reason string) error {
	now := timeText(time.Now().UTC())
	if _, err := db.ExecContext(ctx, `UPDATE pull_requests SET status = 'abandoned', round_open = 0, finished_at = ?, escalation = CASE WHEN escalation = '' THEN ? ELSE escalation END WHERE id = ?`, now, reason, w.ID); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = ? WHERE pull_request_id = ? AND status IN ('pending', 'failed')`, reason, w.ID)
	return err
}

func (s *Store) nextLabel(items []PullRequestItem, kind string) string {
	prefix := map[string]string{"thread": "T", "comment": "C", "check": "K"}[kind]
	n := 0
	for _, it := range items {
		if it.Kind == kind {
			n++
		}
	}
	return fmt.Sprintf("%s%d", prefix, n+1)
}

func findItem(items []PullRequestItem, kind, external string) *PullRequestItem {
	for i := range items {
		if items[i].Kind == kind && items[i].externalID == external {
			return &items[i]
		}
	}
	return nil
}

func isAgent(login, agent string) bool { return strings.EqualFold(login, agent) }

// threadState finds the last external and agent comments of a thread, by
// position: GitHub lists the comments of a thread in order.
func threadState(th github.Thread, agent string) (int, int) {
	var lastExternal int
	var lastAgent int
	lastExternal, lastAgent = -1, -1
	for i, c := range th.Comments {
		if isAgent(c.Author, agent) {
			lastAgent = i
		} else {
			lastExternal = i
		}
	}
	return lastExternal, lastAgent
}

func inRound(round *PullRequestRound, label string) bool {
	if round == nil {
		return false
	}
	for _, l := range round.Items {
		if l == label {
			return true
		}
	}
	return false
}

// syncItems brings the items of a watch in line with an observation. Items
// are only created for work that needs doing; an item then moves between open,
// answered, rerun and resolved as GitHub changes.
func (s *Store) syncItems(ctx context.Context, tx dbq, w *prRow, o *github.Observation, round *PullRequestRound) error {
	items, err := loadItems(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	set := func(it *PullRequestItem, status string) error {
		if it.Status == status {
			return nil
		}
		notePollEvent(ctx, "pull_request.item", attribute.String("agency.pull_request.item.kind", it.Kind), attribute.String("agency.pull_request.item.label", it.Label), attribute.String("agency.pull_request.item.status", status))
		it.Status = status
		_, err := tx.ExecContext(ctx, `UPDATE pull_request_items SET status = ? WHERE id = ?`, status, it.id)
		return err
	}
	insert := func(kind, external, replyTo, url, author, path string, line int, excerpt, runID, status string, lastExternal time.Time, lastAgent *time.Time) error {
		label := s.nextLabel(items, kind)
		var lineValue, agentValue any
		if line > 0 {
			lineValue = line
		}
		if lastAgent != nil {
			agentValue = timeText(*lastAgent)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO pull_request_items (pull_request_id, kind, label, external_id, reply_to, url, author, path, line, excerpt, run_id, status, last_external_at, last_agent_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, w.ID, kind, label, external, replyTo, url, author, path, lineValue, excerpt, runID, status, timeText(lastExternal), agentValue)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		notePollEvent(ctx, "pull_request.item", attribute.String("agency.pull_request.item.kind", kind), attribute.String("agency.pull_request.item.label", label), attribute.String("agency.pull_request.item.status", status))
		items = append(items, PullRequestItem{Label: label, Kind: kind, URL: url, Author: author, Path: path, Line: line, Excerpt: excerpt, RunID: runID, ReplyTo: replyTo, Status: status, id: id, externalID: external, lastExternalAt: lastExternal, lastAgentAt: lastAgent})
		return nil
	}

	// Review threads count whoever the author.
	seenThreads := map[string]bool{}
	for _, th := range o.Threads {
		seenThreads[th.ID] = true
		it := findItem(items, "thread", th.ID)
		if th.IsResolved {
			if it != nil {
				if err := set(it, "resolved"); err != nil {
					return err
				}
			}
			continue
		}
		ext, ag := threadState(th, w.AgentLogin)
		if ext < 0 {
			continue
		}
		last := th.Comments[ext]
		answered := ag > ext
		var lastAgent *time.Time
		if ag >= 0 {
			at := th.Comments[ag].CreatedAt
			lastAgent = &at
		}
		replyTo := ""
		if first := th.Comments[0]; first.DatabaseID != 0 {
			replyTo = fmt.Sprint(first.DatabaseID)
		}
		status := "open"
		if answered {
			status = "answered"
		}
		if it == nil {
			if answered {
				continue
			}
			if err := insert("thread", th.ID, replyTo, last.URL, last.Author, th.Path, th.Line, shortText(last.Body, 200), "", status, last.CreatedAt, lastAgent); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE pull_request_items SET url = ?, author = ?, path = ?, line = ?, excerpt = ?, reply_to = ?, last_external_at = ?, last_agent_at = ? WHERE id = ?`,
			last.URL, last.Author, th.Path, nullLine(th.Line), shortText(last.Body, 200), replyTo, timeText(last.CreatedAt), nullTime(lastAgent), it.id); err != nil {
			return err
		}
		it.lastExternalAt, it.lastAgentAt = last.CreatedAt, lastAgent
		if err := set(it, status); err != nil {
			return err
		}
	}
	for i := range items {
		if items[i].Kind == "thread" && !seenThreads[items[i].externalID] && items[i].Status != "resolved" {
			if err := set(&items[i], "resolved"); err != nil {
				return err
			}
		}
	}

	// Conversation comments and review bodies, except those of apps.
	seenComments := map[string]bool{}
	for _, c := range o.Comments {
		seenComments[c.ID] = true
		if isAgent(c.Author, w.AgentLogin) || c.AuthorType == "Bot" {
			continue
		}
		answered := false
		for _, other := range o.Comments {
			if isAgent(other.Author, w.AgentLogin) && other.ID != c.ID && !other.CreatedAt.Before(c.CreatedAt) {
				answered = true
			}
		}
		status := "open"
		if answered {
			status = "answered"
		}
		it := findItem(items, "comment", c.ID)
		if it == nil {
			if answered {
				continue
			}
			if err := insert("comment", c.ID, "", c.URL, c.Author, "", 0, shortText(c.Body, 200), "", status, c.CreatedAt, nil); err != nil {
				return err
			}
			continue
		}
		if err := set(it, status); err != nil {
			return err
		}
	}
	for i := range items {
		if items[i].Kind == "comment" && !seenComments[items[i].externalID] && items[i].Status != "resolved" {
			if err := set(&items[i], "resolved"); err != nil {
				return err
			}
		}
	}

	// Checks belong to one head commit; a new commit supersedes the old ones.
	head := o.HeadOID
	checksKnown := o.ChecksHead == head
	byName := map[string]github.Check{}
	for _, check := range o.Checks {
		byName[check.Name] = check
	}
	for i := range items {
		it := &items[i]
		if it.Kind != "check" || it.Status == "resolved" {
			continue
		}
		if !strings.HasSuffix(it.externalID, "@"+head) {
			if err := set(it, "resolved"); err != nil {
				return err
			}
			continue
		}
		if _, found := byName[strings.TrimSuffix(it.externalID, "@"+head)]; !found && checksKnown && len(o.Checks) > 0 {
			if err := set(it, "resolved"); err != nil {
				return err
			}
		}
	}
	if checksKnown {
		for _, check := range o.Checks {
			external := check.Name + "@" + head
			it := findItem(items, "check", external)
			switch {
			case check.Failed():
				if it == nil {
					if err := insert("check", external, "", check.URL, "", "", 0, check.Name+" "+check.Conclusion, check.RunID, "open", o.ObservedAt, nil); err != nil {
						return err
					}
					continue
				}
				// The run that failed is frozen while a round handles it, so that
				// submission can tell that the agent re-ran the check.
				if !w.RoundOpen || !inRound(round, it.Label) {
					if _, err := tx.ExecContext(ctx, `UPDATE pull_request_items SET run_id = ?, url = ? WHERE id = ?`, check.RunID, check.URL, it.id); err != nil {
						return err
					}
					it.RunID = check.RunID
				}
				if it.Status != "open" && (!w.RoundOpen || !inRound(round, it.Label) || it.Status == "rerun") {
					if err := set(it, "open"); err != nil {
						return err
					}
				}
			case check.Pending():
				if it != nil && it.Status != "resolved" {
					if err := set(it, "rerun"); err != nil {
						return err
					}
				}
			case check.Passed():
				if it != nil {
					if err := set(it, "resolved"); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func nullLine(line int) any {
	if line > 0 {
		return line
	}
	return nil
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return timeText(*t)
}

func currentRound(ctx context.Context, db dbq, w *prRow) (*PullRequestRound, error) {
	if w.Round == 0 {
		return nil, nil
	}
	rounds, err := loadRounds(ctx, db, w.ID)
	if err != nil || len(rounds) == 0 {
		return nil, err
	}
	r := rounds[len(rounds)-1]
	return &r, nil
}

// applyObservation stores what a poll found and updates the watch's items and
// status. It never opens a round or moves the ticket.
func (s *Store) applyObservation(ctx context.Context, tx dbq, w *prRow, o *github.Observation, now time.Time) error {
	round, err := currentRound(ctx, tx, w)
	if err != nil {
		return err
	}
	noChecks := w.NoCheckPolls
	switch {
	case w.Observation == nil || w.Observation.HeadOID != o.HeadOID:
		noChecks = 0
		if len(o.Checks) == 0 {
			noChecks = 1
		}
	case len(o.Checks) == 0:
		noChecks++
	default:
		noChecks = 0
	}
	if err := s.syncItems(ctx, tx, w, o, round); err != nil {
		return err
	}
	status, open := w.Status, w.RoundOpen
	switch {
	case o.Merged:
	case o.State == "CLOSED" && (status == PRWatching || status == PREscalated):
		status, open = PRClosed, false
	case o.State == "OPEN" && status == PRClosed:
		status = PRWatching
	}
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	openValue := 0
	if open {
		openValue = 1
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET observation = ?, observed_at = ?, poll_failures = 0, poll_error = '', next_poll_at = NULL, no_check_polls = ?, status = ?, round_open = ? WHERE id = ?`,
		string(data), timeText(now), noChecks, status, openValue, w.ID); err != nil {
		return err
	}
	w.Observation, w.NoCheckPolls, w.Status, w.RoundOpen = o, noChecks, status, open
	t := now
	w.ObservedAt, w.PollFailures, w.PollError = &t, 0, ""
	return nil
}

// pullRequestBusy reports whether the ticket is in the middle of something
// that must not be interleaved with a round or a merge.
func pullRequestBusy(ctx context.Context, db dbq, ticketID int64) (bool, error) {
	if err := checkTransitionIdle(ctx, db, ticketID); err != nil {
		if errors.Is(err, ErrVerificationBusy) || errors.Is(err, ErrAgentConflict) {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

// pendingHandoffCount counts stage handoffs and wake-ups still on their way.
// Answers and messages to the worker are delivered alongside them and do not
// hold back a round or the merge notice.
func pendingHandoffCount(ctx context.Context, db dbq, ticketID int64) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_handoffs WHERE ticket_id = ? AND status IN ('pending', 'delivering', 'failed') AND `+stageHandoffPurposes+notReminder, ticketID).Scan(&n)
	return n, err
}

func wake(ctx context.Context, db dbq, t Ticket, c workflow.Config, w *prRow, purpose string) error {
	if t.Agent == nil || t.Agent.Runtime != "paseo" || t.Agent.WorkspaceID == "" {
		return invalid("waking the agent requires a registered Paseo workspace")
	}
	now := timeText(time.Now().UTC())
	id := rand.Text()
	res, err := db.ExecContext(ctx, `INSERT INTO agent_handoffs
 (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, purpose, pull_request_id, next_attempt_at, created_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, t.ID, w.StageAgent, w.StageAgent, t.Stage, stageVersion(t), configDigest(c), agentJSON(t.Agent), purpose, w.ID, now, now)
	if err == nil {
		stampHandoffQueue(ctx, db, res, id, purpose, w.StageAgent, w.StageAgent, t.Stage)
	}
	return err
}

// maybeOpenRound wakes the stage agent when the PR needs it.
func (s *Store) maybeOpenRound(ctx context.Context, tx dbq, w *prRow, t Ticket, c workflow.Config, now time.Time) error {
	o := w.Observation
	if w.Status != PRWatching || w.RoundOpen || o == nil || o.State != "OPEN" {
		return nil
	}
	items, err := loadItems(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	var labels []string
	for _, it := range items {
		if it.Status == "open" {
			labels = append(labels, it.Label)
		}
	}
	conditions := w.liveConditions(w.requireUpToDate(c, t), items)
	if len(labels) == 0 && len(conditions) == 0 {
		return nil
	}
	busy, err := pullRequestBusy(ctx, tx, t.ID)
	if err != nil || busy {
		return err
	}
	pending, err := pendingHandoffCount(ctx, tx, t.ID)
	if err != nil || pending > 0 {
		return err
	}
	if t.Agent == nil || t.Agent.Name != w.StageAgent {
		return nil
	}
	limit := w.roundLimit(c, t)
	if w.Round >= limit {
		reason := fmt.Sprintf("PR #%d: all %d rounds used; %s still need work", w.Number, limit, pullRequestPlural(len(labels)+len(conditions), "item", "items"))
		if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET status = 'escalated', escalation = ? WHERE id = ?`, reason, w.ID); err != nil {
			return err
		}
		w.Status, w.Escalation = PREscalated, reason
		return nil
	}
	number := w.Round + 1
	if _, err := tx.ExecContext(ctx, `INSERT INTO pull_request_rounds (pull_request_id, number, start_head, remote_head, conditions, items, granted_by, message, opened_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		w.ID, number, w.SubmittedHead, o.HeadOID, marshalList(conditions), marshalList(labels), w.ResumeBy, w.ResumeMessage, timeText(now)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET round = ?, round_open = 1, resume_message = '', resume_by = '' WHERE id = ?`, number, w.ID); err != nil {
		return err
	}
	w.Round, w.RoundOpen = number, true
	w.ResumeMessage, w.ResumeBy = "", ""
	return wake(ctx, tx, t, c, w, "pull_request")
}

// moveOnMerged ends the watch and moves the ticket to the next stage. It does
// nothing, to be retried at the next poll, while a transition runs.
func (s *Store) moveOnMerged(ctx context.Context, tx dbq, w *prRow, t Ticket, c workflow.Config, now time.Time) error {
	o := w.Observation
	if o == nil || !o.Merged || (w.Status != PRWatching && w.Status != PREscalated && w.Status != PRClosed) {
		return nil
	}
	busy, err := pullRequestBusy(ctx, tx, t.ID)
	if err != nil || busy {
		return err
	}
	target := ""
	for _, edge := range c.Spec.Workflows[t.Workflow].Transitions {
		if edge.From == t.Stage {
			target = edge.To
			break
		}
	}
	if target == "" {
		return nil
	}
	mergedAt := now
	if o.MergedAt != nil {
		mergedAt = *o.MergedAt
	}
	warning := ""
	if o.MergedBy != "" && isAgent(o.MergedBy, w.AgentLogin) {
		warning = fmt.Sprintf("PR #%d was merged by the agent's bot account %s", w.Number, w.AgentLogin)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pull_requests SET status = 'merged', round_open = 0, merge_commit = ?, merged_at = ?, merged_by = ?, warning = ?, finished_at = ? WHERE id = ?`,
		o.MergeCommit, timeText(mergedAt), o.MergedBy, warning, timeText(now), w.ID); err != nil {
		return err
	}
	w.Status, w.RoundOpen, w.MergeCommit, w.MergedBy, w.Warning, w.MergedAt, w.FinishedAt = PRMerged, false, o.MergeCommit, o.MergedBy, warning, &mergedAt, &now
	if _, err := tx.ExecContext(ctx, `UPDATE agent_handoffs SET status = 'canceled', last_error = 'Pull request merged' WHERE ticket_id = ? AND status IN ('pending', 'failed') AND purpose LIKE 'pull_request%'`, t.ID); err != nil {
		return err
	}
	items, err := loadItems(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	rounds, err := loadRounds(ctx, tx, w.ID)
	if err != nil {
		return err
	}
	summary := w.summary(c, t, items, rounds)
	return s.moveTicket(ctx, tx, t, c, target, PullRequestActor, &summary, w)
}

// moveTicket moves a ticket out of a pull request stage, recording the
// transition and the attempt, and queues the next stage's handoff or tells
// the stage agent that the PR was merged.
func (s *Store) moveTicket(ctx context.Context, tx dbq, t Ticket, c workflow.Config, target, actor string, summary *PullRequestSummary, w *prRow) error {
	now := time.Now().UTC()
	stamp := timeText(now)
	if _, err := tx.ExecContext(ctx, `UPDATE tickets SET stage = ?, updated_at = ? WHERE id = ?`, target, stamp, t.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_transitions (ticket_id, from_stage, to_stage, created_at) VALUES (?, ?, ?, ?)`, t.ID, t.Stage, target, stamp); err != nil {
		return err
	}
	if err := cancelQuestions(ctx, tx, t.ID, "ticket moved to "+target); err != nil {
		return err
	}
	moveReason := "transition"
	if w != nil && w.Status == PRMerged {
		moveReason = "merged"
	}
	traceStageChange(ctx, tx, t, c, target, moveReason, now)
	result := VerificationResult{ID: rand.Text(), TicketID: t.ID, From: t.Stage, To: target, Status: "passed", WorkflowDigest: configDigest(c), Agent: t.Agent, Actor: actor, PullRequest: summary,
		Checks: []verification.CheckResult{}, StartedAt: now, FinishedAt: &now}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES (?, ?, 'passed', ?, ?)`, result.ID, t.ID, string(data), stamp); err != nil {
		return err
	}
	previous := t.Stage
	t.PreviousStage, t.Stage, t.UpdatedAt = previous, target, now
	if err := queueHandoff(ctx, tx, &t, c); err != nil {
		return err
	}
	traceStageTurn(ctx, tx, t, c)
	merged := w != nil && w.Status == PRMerged
	pending := 0
	if merged {
		var err error
		if pending, err = pendingHandoffCount(ctx, tx, t.ID); err != nil {
			return err
		}
	}
	// With retros enabled, the stage agent gets one message: the merge notice
	// and the retro request, instead of "stop working" followed by "write a retro".
	var combine *prRow
	if merged && pending == 0 {
		combine = w
	}
	combined := false
	if enteredDone(c, t, target) {
		var err error
		if combined, err = queueRetros(ctx, tx, t, c, combine); err != nil {
			return err
		}
	}
	if !merged || pending > 0 || combined {
		return nil
	}
	return wake(ctx, tx, t, c, w, "pull_request_merged")
}

func (s *Store) recordPollFailure(ctx context.Context, id string, failure error, interval time.Duration) error {
	now := time.Now().UTC()
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT poll_failures FROM pull_requests WHERE id = ?`, id).Scan(&current); err != nil {
		return err
	}
	failures := current + 1
	next := now.Add(pollBackoff(interval, failures))
	var limit *github.RateLimitError
	if errors.As(failure, &limit) && limit.Reset.After(now) {
		next = limit.Reset.Add(time.Second)
	}
	message := failure.Error()
	if len(message) > 2000 {
		message = message[:2000]
	}
	_, err := s.db.ExecContext(ctx, `UPDATE pull_requests SET poll_failures = ?, poll_error = ?, next_poll_at = ? WHERE id = ? AND status IN (`+activePRStatuses+`)`, failures, message, timeText(next), id)
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("agency.pull_request.poll_failures", failures), attribute.String("agency.pull_request.next_poll_at", timeText(next)),
		attribute.Int64("agency.pull_request.backoff_ms", next.Sub(now).Milliseconds()))
	return err
}

// pollBackoff doubles the interval with every failure, up to MaxPollBackoff.
func pollBackoff(interval time.Duration, failures int) time.Duration {
	delay := interval
	for i := 1; i < failures && delay < MaxPollBackoff; i++ {
		delay *= 2
	}
	return min(delay, MaxPollBackoff)
}

// UsePullRequestHost replaces how Agency reads GitHub; tests use it.
func (s *Store) UsePullRequestHost(h github.PullRequestHost) { s.host = h }

// WakePullRequests asks the poll loop to poll now.
func (s *Store) WakePullRequests() {
	select {
	case s.pollWake <- struct{}{}:
	default:
	}
}

// applyAndAdvance applies one observation in its own transaction, then opens a
// round or moves the ticket on a merge.
func (s *Store) applyAndAdvance(ctx context.Context, id string, o *github.Observation) error {
	ctx = s.spanScope(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	w, err := loadPullRequest(ctx, tx, `id = ?`, id)
	if err != nil {
		return err
	}
	if w.Status != PRWatching && w.Status != PREscalated && w.Status != PRClosed {
		return nil
	}
	// The poll read GitHub before a newer observation was stored, for example
	// by a round completed meanwhile; applying it would undo that one and could
	// report the agent's own push as someone else's. The next poll replaces it.
	if w.ObservedAt != nil && !o.ObservedAt.IsZero() && o.ObservedAt.Before(*w.ObservedAt) {
		return nil
	}
	t, err := readTicket(ctx, tx, w.TicketID)
	if err != nil {
		return err
	}
	c, err := projectConfig(ctx, tx, t.Project)
	if err != nil {
		return err
	}
	current, err := watchCurrent(ctx, tx, t, c, w)
	if err != nil {
		return err
	}
	if !current {
		if err := abandonWatch(ctx, tx, w, "The ticket left the pull request stage or the stage no longer has a pullRequest block"); err != nil {
			return err
		}
		return s.commit(ctx, tx)
	}
	if err := s.applyObservation(ctx, tx, w, o, time.Now().UTC()); err != nil {
		return err
	}
	now := time.Now().UTC()
	if o.Merged {
		err = s.moveOnMerged(ctx, tx, w, t, c, now)
	} else {
		err = s.maybeOpenRound(ctx, tx, w, t, c, now)
	}
	if err != nil {
		return err
	}
	return s.commit(ctx, tx)
}

// PollPullRequests observes every watch that is due, in batches.
func (s *Store) PollPullRequests(ctx context.Context) error {
	if err := s.remindPullRequests(ctx); err != nil {
		slog.Error("pull request reminders", "error", err)
	}
	now := time.Now().UTC()
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.repository, p.number, p.stage, p.head_branch, t.project, t.workflow, p.ticket_id, p.stage_agent FROM pull_requests p JOIN tickets t ON t.id = p.ticket_id
 WHERE p.status IN (`+activePRStatuses+`) AND t.archived_at IS NULL AND (p.next_poll_at IS NULL OR p.next_poll_at <= ?) ORDER BY p.created_at, p.rowid`, timeText(now))
	if err != nil {
		return err
	}
	type target struct {
		id                             string
		ref                            github.Ref
		project, workflow, stage, head string
		ticketID                       int64
		stageAgent                     string
	}
	var targets []target
	type brokenWatch struct {
		id         string
		ticketID   int64
		repository string
		number     int
		stageAgent string
	}
	var broken []brokenWatch
	for rows.Next() {
		var id, repository, stage, head, project, workflowName, stageAgent string
		var number int
		var ticketID int64
		if err := rows.Scan(&id, &repository, &number, &stage, &head, &project, &workflowName, &ticketID, &stageAgent); err != nil {
			rows.Close()
			return err
		}
		repo, err := github.ParseRepository(repository)
		if err != nil {
			broken = append(broken, brokenWatch{id, ticketID, repository, number, stageAgent})
			continue
		}
		targets = append(targets, target{id, github.Ref{Repo: repo, Number: number}, project, workflowName, stage, head, ticketID, stageAgent})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Ask GitHub to compare the head with the base only for stages that require it.
	configs := map[string]*workflow.Config{}
	for i := range targets {
		t := &targets[i]
		c, seen := configs[t.project]
		if !seen {
			if loaded, err := projectConfig(ctx, s.db, t.project); err == nil {
				c = &loaded
			}
			configs[t.project] = c
		}
		if c == nil {
			continue
		}
		if stage, ok := c.Spec.Workflows[t.workflow].Stage(t.stage); ok && stage.PullRequest != nil && stage.PullRequest.RequireUpToDate {
			t.ref.CompareHead = t.head
		}
	}
	for _, b := range broken {
		pollCtx, span := s.pollSpan(ctx, b.ticketID, b.stageAgent, b.id, b.repository, b.number, time.Now())
		failure := tracing.ErrorType(errors.New("the watch has no github.com repository"), "no_repository")
		err := s.recordPollFailure(pollCtx, b.id, failure, time.Minute)
		tracing.End(span, failure)
		if err != nil {
			return err
		}
	}
	if len(targets) == 0 {
		return nil
	}
	if s.host == nil {
		return errors.New("no GitHub host configured")
	}
	refs := make([]github.Ref, len(targets))
	for i, t := range targets {
		refs[i] = t.ref
	}
	polledAt := time.Now()
	results := s.host.Observe(ctx, refs)
	var firstErr error
	for i, t := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var result github.Result
		if i < len(results) {
			result = results[i]
		} else {
			result.Err = errors.New("GitHub returned no result")
		}
		pollCtx, span := s.pollSpan(ctx, t.ticketID, t.stageAgent, t.id, t.ref.Owner+"/"+t.ref.Name, t.ref.Number, polledAt)
		span.SetAttributes(attribute.Int("agency.github.batch_size", len(targets)), attribute.Int("agency.github.requests", result.Requests))
		if rl := result.RateLimit; rl != nil {
			span.SetAttributes(attribute.Int("agency.github.rate_limit.remaining", rl.Remaining), attribute.Int("agency.github.rate_limit.cost", rl.Cost),
				attribute.String("agency.github.rate_limit.reset", rl.ResetAt.UTC().Format(time.RFC3339)))
		}
		if result.Err != nil {
			err := s.recordPollFailure(pollCtx, t.id, result.Err, s.pollInterval)
			tracing.End(span, tracing.ErrorType(result.Err, pollErrorClass(result.Err)))
			if err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		before, _ := loadPullRequest(pollCtx, s.db, `id = ?`, t.id)
		err := s.applyAndAdvance(pollCtx, t.id, result.Observation)
		outcome := s.notePollOutcome(pollCtx, t.id, before, result.Observation)
		span.SetAttributes(attribute.String("agency.pull_request.outcome", outcome))
		if n, _ := pollCtx.Value(pollNotesKey{}).(*pollNotes); err == nil && outcome == "unchanged" && (n == nil || n.events == 0) {
			// A routine poll found nothing Agency acts on: it is not recorded.
			tracing.Discard(span)
		}
		tracing.End(span, err)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("pull request %s: %w", t.ref, err)
		}
	}
	return firstErr
}

// RunPullRequests polls the watches every interval until ctx ends.
func (s *Store) RunPullRequests(ctx context.Context, interval time.Duration) {
	s.pollInterval = interval
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.PollPullRequests(ctx); err != nil && ctx.Err() == nil {
			slog.Error("pull request poll", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.pollWake:
		}
	}
}

// pollSpan starts the root span of one poll of one watched pull request. All
// pull requests of a batch share its start time.
func (s *Store) pollSpan(ctx context.Context, ticketID int64, stageAgent, id, repository string, number int, start time.Time) (context.Context, trace.Span) {
	// A deferred span: only a poll that finds something Agency acts on, or that
	// fails, is recorded. It hangs under the stage agent's turn.
	parent := s.TraceParent(ctx, ticketID, TraceCaller{Agent: stageAgent})
	ctx, span := s.trace.StartDeferred(ctx, ticketID, parent, "pull_request.poll", trace.WithSpanKind(trace.SpanKindClient), trace.WithTimestamp(start), trace.WithAttributes(
		attribute.String("agency.pull_request.id", id), attribute.String("agency.pull_request.repository", repository), attribute.Int("agency.pull_request.number", number),
		attribute.String(tracing.KeyServerAddress, "api.github.com"), attribute.String("graphql.operation.type", "query")))
	return context.WithValue(ctx, pollNotesKey{}, &pollNotes{}), span
}

type pollNotesKey struct{}

// pollNotes counts what a poll found, so that a poll that found nothing is discarded.
type pollNotes struct{ events int }

// notePollEvent records something a poll found as an event on the poll's span.
func notePollEvent(ctx context.Context, name string, kv ...attribute.KeyValue) {
	if n, ok := ctx.Value(pollNotesKey{}).(*pollNotes); ok {
		n.events++
	}
	trace.SpanFromContext(ctx).AddEvent(name, trace.WithAttributes(kv...))
}

func pollErrorClass(err error) string {
	var limit *github.RateLimitError
	switch {
	case errors.As(err, &limit):
		return "rate_limited"
	case strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "Could not resolve"):
		return "not_found"
	}
	return "gh_failed"
}

// notePollOutcome says what a successful poll did to the watch and records
// it as events on the poll's span. "unchanged" means nothing Agency acts on.
func (s *Store) notePollOutcome(ctx context.Context, id string, before *prRow, o *github.Observation) string {
	after, err := loadPullRequest(ctx, s.db, `id = ?`, id)
	if err != nil || before == nil || after == nil {
		if o != nil && o.Merged {
			notePollEvent(ctx, "pull_request.merged")
			return "merged"
		}
		return "unchanged"
	}
	pr := attribute.Int("agency.pull_request.number", after.Number)
	switch {
	case o != nil && o.Merged:
		notePollEvent(ctx, "pull_request.merged", pr, attribute.String("agency.pull_request.merged_by", after.MergedBy), attribute.String("agency.git.merge_commit", after.MergeCommit))
		return "merged"
	case before.Status != after.Status:
		switch {
		case after.Status == PRWatching && before.Status == PRClosed:
			notePollEvent(ctx, "pull_request.reopened", pr)
			return "reopened"
		case after.Status == PREscalated:
			notePollEvent(ctx, "pull_request.escalated", pr)
		case after.Status == PRClosed:
			notePollEvent(ctx, "pull_request.closed", pr)
		}
		return after.Status
	case !before.RoundOpen && after.RoundOpen:
		kv := []attribute.KeyValue{pr, attribute.Int("agency.pull_request.round", after.Round)}
		if round, err := currentRound(ctx, s.db, after); err == nil && round != nil {
			kv = append(kv, attribute.StringSlice("agency.pull_request.items", append([]string{}, round.Items...)), attribute.StringSlice("agency.pull_request.conditions", append([]string{}, round.Conditions...)))
		}
		notePollEvent(ctx, "pull_request.round_opened", kv...)
		return "round_opened"
	}
	if n, ok := ctx.Value(pollNotesKey{}).(*pollNotes); ok && n.events > 0 {
		return "items_changed"
	}
	return "unchanged"
}
