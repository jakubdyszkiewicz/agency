package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"agency/internal/agentruntime"
	"agency/internal/workflow"
)

// reviewPlan is what a transition request decided to do with the review.
// It is applied atomically with the verification result.
type reviewPlan struct {
	kind string // open, round, replace or pass
	rev  *Review
	snap agentruntime.GitSnapshot
}

// dispatchBase is the revision the dispatch named with --base, as the user wrote
// it. The pull-request stage derives the branch name from it.
func dispatchBase(ctx context.Context, db dbq, ticketID int64) string {
	var base string
	err := db.QueryRowContext(ctx, `SELECT base_ref FROM ticket_dispatches WHERE ticket_id = ? AND status = 'launched' AND base_ref <> '' ORDER BY created_at DESC, rowid DESC LIMIT 1`, ticketID).Scan(&base)
	if err != nil {
		return ""
	}
	return base
}

// dispatchBaseRevision is the revision reviews compare the worktree with: the
// commit the worktree started from, or the base ref of a dispatch that did not
// record one.
func dispatchBaseRevision(ctx context.Context, db dbq, ticketID int64) string {
	var base string
	err := db.QueryRowContext(ctx, `SELECT CASE WHEN base_commit <> '' THEN base_commit ELSE base_ref END FROM ticket_dispatches WHERE ticket_id = ? AND status = 'launched' AND base_ref <> '' ORDER BY created_at DESC, rowid DESC LIMIT 1`, ticketID).Scan(&base)
	if err != nil {
		return ""
	}
	return base
}

// reviewFor loads the full review that applies to the ticket's stage version.
func reviewFor(ctx context.Context, db dbq, t Ticket, c workflow.Config) (*Review, error) {
	s, err := currentReview(ctx, db, t, c)
	if err != nil || s == nil {
		return nil, err
	}
	r, err := loadReview(ctx, db, s.ID)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) snapshot(ctx context.Context, t Ticket, rev *Review) (agentruntime.GitSnapshot, error) {
	if t.Agent == nil || t.Agent.Runtime != "paseo" {
		return agentruntime.GitSnapshot{}, errors.New("review requires a claimed Paseo workspace")
	}
	req := agentruntime.GitSnapshotRequest{Base: dispatchBaseRevision(ctx, s.db, t.ID)}
	if rev != nil {
		req.Previous = rev.HeadCommit
	}
	if req.Base == "" && rev == nil {
		return agentruntime.GitSnapshot{}, errors.New("review needs the dispatch base of this ticket, which was not recorded; dispatch the ticket again with agency ticket dispatch --base")
	}
	snap, err := s.tracedSnapshot(ctx, t, req)
	if err != nil {
		return snap, fmt.Errorf("could not inspect the worktree for review: %w", err)
	}
	return snap, nil
}

func blockingLabels(findings []Finding, statuses ...string) string {
	var blocking []Finding
	for _, f := range findings {
		if f.Severity == "blocking" {
			blocking = append(blocking, f)
		}
	}
	return findingLabels(blocking, statuses...)
}

// undecidedSuggestions are the submitted suggestions without a decision.
func undecidedSuggestions(r *Review) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Severity == "suggestion" && f.Status == "open" {
			out = append(out, f)
		}
	}
	return out
}

// costText explains what applying a suggestion costs in the review's phase.
func costText(r *Review) string {
	switch {
	case r.Status == ReviewChangesRequested:
		return "You are submitting another round anyway, so applying a suggestion now costs no extra round."
	case r.Round < r.MaxRounds:
		return fmt.Sprintf("Applying a suggestion moves HEAD past the approved commit %s, so the next transition opens review round %d of %d, an incremental review of your new commits.", short(r.ApprovedCommit), r.Round+1, r.MaxRounds)
	}
	return fmt.Sprintf("Applying a suggestion moves HEAD past the approved commit %s and every review round is used, so the next transition starts a new review at round 1 with a full review of the branch.", short(r.ApprovedCommit))
}

// replyGate checks what the stage agent must answer before it can submit, from
// the stored review alone. It does not depend on HEAD.
func replyGate(rev *Review) error {
	if rev == nil || (rev.Status != ReviewChangesRequested && rev.Status != ReviewApproved) {
		return nil
	}
	var parts []string
	if rev.Status == ReviewChangesRequested {
		if left := blockingLabels(rev.Findings, "open", "reopened", "upheld"); left != "" {
			parts = append(parts, fmt.Sprintf("%s still need a reply. Fix and commit them or dispute them with a reason: agency ticket review reply %d F1 --fixed, or --dispute -m MESSAGE. Upheld findings cannot be disputed.", left, rev.TicketID))
		}
	}
	if open := undecidedSuggestions(rev); len(open) > 0 {
		var labels []string
		var b strings.Builder
		for _, f := range open {
			labels = append(labels, fmt.Sprintf("F%d", f.Number))
			fmt.Fprintf(&b, "\n- F%d %s\n  decline: agency ticket review reply %d F%d --declined -m REASON\n  apply:   commit the change, then agency ticket review reply %d F%d --applied [-m MESSAGE]\n", f.Number, f.Title, rev.TicketID, f.Number, rev.TicketID, f.Number)
		}
		parts = append(parts, fmt.Sprintf("Suggestions %s need your decision before the stage can advance. Suggestions never block approval, but each one needs a recorded decision:\n%s\n%s Read the suggestions in full with agency ticket review show %d.",
			strings.Join(labels, ", "), b.String(), costText(rev), rev.TicketID))
	}
	if len(parts) == 0 {
		return nil
	}
	return errors.New(strings.Join(parts, "\n\n"))
}

// appliedWithoutCommit lists suggestions answered as applied in the current
// phase, which still have no commit recorded.
func appliedWithoutCommit(rev *Review) string {
	var labels []string
	for _, f := range rev.Findings {
		if f.Severity != "suggestion" || f.Status != "applied" {
			continue
		}
		for i := len(f.Comments) - 1; i >= 0; i-- {
			c := f.Comments[i]
			if c.Role == "stage_agent" && c.Action == "applied" {
				if c.Commit == "" && c.Round == rev.Round {
					labels = append(labels, fmt.Sprintf("F%d", f.Number))
				}
				break
			}
		}
	}
	return strings.Join(labels, ", ")
}

func appliedError(rev *Review) error {
	left := appliedWithoutCommit(rev)
	if left == "" {
		return nil
	}
	verb := "was"
	if strings.Contains(left, ",") {
		verb = "were"
	}
	if rev.Status == ReviewChangesRequested {
		return fmt.Errorf("%s %s answered as applied, but HEAD is still the reviewed commit %s. Commit the change, or decline it with a reason instead.", left, verb, short(rev.HeadCommit))
	}
	cost := fmt.Sprintf("the next transition then opens review round %d of %d", rev.Round+1, rev.MaxRounds)
	if rev.Round >= rev.MaxRounds {
		cost = "the next transition then starts a new review at round 1"
	}
	return fmt.Errorf("%s %s answered as applied, but HEAD is still the approved commit %s. Commit the change (%s), or decline it with a reason instead.", left, verb, short(rev.ApprovedCommit), cost)
}

// decideReview applies the committed-work rules to a stage agent's request.
func decideReview(rev *Review, snap agentruntime.GitSnapshot) (reviewPlan, error) {
	if !snap.Clean {
		return reviewPlan{}, fmt.Errorf("The worktree has uncommitted changes (%s). A review covers committed work only: commit your work, then request the transition again.", firstLines(snap.Status, 5))
	}
	rewritten := func() error {
		return fmt.Errorf("The previously reviewed commit %s is not an ancestor of HEAD. History must not be rewritten during a review; restore it (for example with git reset --hard or git revert) and request the transition again.", short(rev.HeadCommit))
	}
	switch {
	case rev == nil:
		if snap.MergeBase == "" {
			return reviewPlan{}, errors.New("Agency could not find the merge base with the dispatch base.")
		}
		if snap.Head == snap.MergeBase {
			return reviewPlan{}, errors.New("There is nothing to review: HEAD has no commits beyond the dispatch base. Commit your work and request the transition again.")
		}
		return reviewPlan{kind: "open", snap: snap}, nil
	case rev.Status == ReviewApproved:
		if err := replyGate(rev); err != nil {
			return reviewPlan{}, err
		}
		if snap.Head == rev.ApprovedCommit {
			if err := appliedError(rev); err != nil {
				return reviewPlan{}, err
			}
			return reviewPlan{kind: "pass", rev: rev, snap: snap}, nil
		}
		if !snap.Ancestor {
			return reviewPlan{}, rewritten()
		}
		if rev.Round < rev.MaxRounds {
			return reviewPlan{kind: "round", rev: rev, snap: snap}, nil
		}
		if snap.MergeBase == "" {
			return reviewPlan{}, errors.New("Agency could not find the merge base with the dispatch base.")
		}
		return reviewPlan{kind: "replace", rev: rev, snap: snap}, nil
	case rev.Status == ReviewChangesRequested:
		if !snap.Ancestor {
			return reviewPlan{}, rewritten()
		}
		if err := replyGate(rev); err != nil {
			return reviewPlan{}, err
		}
		if snap.Head == rev.HeadCommit {
			if fixed := blockingLabels(rev.Findings, "fixed"); fixed != "" {
				return reviewPlan{}, fmt.Errorf("%s were answered as fixed, but HEAD is still the reviewed commit %s. Commit the fixes, or dispute the findings instead.", fixed, short(rev.HeadCommit))
			}
			if err := appliedError(rev); err != nil {
				return reviewPlan{}, err
			}
		}
		return reviewPlan{kind: "round", rev: rev, snap: snap}, nil
	}
	return reviewPlan{}, fmt.Errorf("review %s is %s", rev.ID, rev.Status)
}

func waitingMessage(r ReviewSummary) string {
	if r.Status == ReviewEscalated {
		return fmt.Sprintf("Review %s is escalated: an admin must decide %d findings. End your turn and wait for Agency to wake you. Do not poll or change repository files.", r.Reviewer, r.OpenBlockingFindings)
	}
	return fmt.Sprintf("Review %s round %d/%d: the %s agent is reviewing commit %s. End your turn and wait for Agency to wake you with the verdict. Do not poll or change repository files.", r.Reviewer, r.Round, r.MaxRounds, r.ReviewerAgent, short(r.HeadCommit))
}

// applyReviewPlan writes the round a transition request opened. It reports a
// user-facing reason when the review changed since the plan was made.
func applyReviewPlan(ctx context.Context, tx *sql.Tx, ticket Ticket, config workflow.Config, spec workflow.Review, plan reviewPlan, checkedHead string) (ReviewSummary, string, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	reviewer := spec.Reviewers[0]
	id := plan.rev
	switch plan.kind {
	case "open", "replace":
		if plan.kind == "replace" {
			if _, err := tx.ExecContext(ctx, `UPDATE review_comments SET commit_hash = ? WHERE commit_hash = '' AND role = 'stage_agent' AND action = 'applied' AND round = ?
 AND finding_id IN (SELECT id FROM review_findings WHERE review_id = ?)`, plan.snap.Head, plan.rev.Round, plan.rev.ID); err != nil {
				return ReviewSummary{}, "", err
			}
			if _, err := cancelReviews(ctx, tx, "Replaced by a new review", true, `id = ?`, plan.rev.ID); err != nil {
				return ReviewSummary{}, "", err
			}
		}
		current, err := reviewFor(ctx, tx, ticket, config)
		if err != nil {
			return ReviewSummary{}, "", err
		}
		if current != nil && (plan.kind == "open" || current.ID != plan.rev.ID) && current.Status != ReviewCanceled {
			return ReviewSummary{}, "the review changed during verification", nil
		}
		reviewID := rand.Text()
		stageAgent := assignedAgentName(ticket, config)
		if _, err := tx.ExecContext(ctx, `INSERT INTO reviews (id, ticket_id, stage, stage_version, workflow_digest, stage_agent, status, round, max_rounds, base_commit, checked_commit, created_at)
 VALUES (?, ?, ?, ?, ?, ?, 'reviewing', 1, ?, ?, ?, ?)`, reviewID, ticket.ID, ticket.Stage, stageVersion(ticket), configDigest(config), stageAgent, spec.Rounds(), plan.snap.MergeBase, checkedHead, now); err != nil {
			return ReviewSummary{}, "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_rounds (review_id, number, scope, prev_commit, head_commit, changed_files, submitted_at) VALUES (?, 1, 'full', ?, ?, '[]', ?)`,
			reviewID, plan.snap.MergeBase, plan.snap.Head, now); err != nil {
			return ReviewSummary{}, "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_verdicts (review_id, round, reviewer, agent) VALUES (?, 1, ?, ?)`, reviewID, reviewer.Name, reviewer.Agent); err != nil {
			return ReviewSummary{}, "", err
		}
		if err := queueReviewHandoff(ctx, tx, &ticket, config, reviewer.Agent, "review_request", reviewID); err != nil {
			return ReviewSummary{}, "", err
		}
		s, err := reviewSummary(ctx, tx, reviewID)
		return s, "", err
	case "round":
		files := plan.snap.ChangedFiles
		if plan.snap.ChangedFilesTruncated {
			files = append(append([]string(nil), files...), allFilesMarker)
		}
		res, err := tx.ExecContext(ctx, `UPDATE reviews SET status = 'reviewing', round = round + 1, checked_commit = ?, approved_commit = NULL, finished_at = NULL WHERE id = ? AND status = ? AND round = ?`,
			checkedHead, id.ID, id.Status, id.Round)
		if err != nil {
			return ReviewSummary{}, "", err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ReviewSummary{}, "the review changed during verification", nil
		}
		var grantedBy string
		err = tx.QueryRowContext(ctx, `SELECT c.actor FROM review_comments c JOIN review_findings f ON f.id = c.finding_id
 WHERE f.review_id = ? AND c.action = 'upheld' AND c.round = ? ORDER BY c.id DESC LIMIT 1`, id.ID, id.Round).Scan(&grantedBy)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ReviewSummary{}, "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_rounds (review_id, number, scope, prev_commit, head_commit, changed_files, granted_by, submitted_at) VALUES (?, ?, 'incremental', ?, ?, ?, ?, ?)`,
			id.ID, id.Round+1, id.HeadCommit, plan.snap.Head, jsonList(files), grantedBy, now); err != nil {
			return ReviewSummary{}, "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO review_verdicts (review_id, round, reviewer, agent) VALUES (?, ?, ?, ?)`, id.ID, id.Round+1, reviewer.Name, reviewer.Agent); err != nil {
			return ReviewSummary{}, "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE review_comments SET commit_hash = ? WHERE commit_hash = '' AND role = 'stage_agent' AND action IN ('fixed', 'disputed', 'applied') AND round = ?
 AND finding_id IN (SELECT id FROM review_findings WHERE review_id = ?)`, plan.snap.Head, id.Round, id.ID); err != nil {
			return ReviewSummary{}, "", err
		}
		if err := queueReviewHandoff(ctx, tx, &ticket, config, reviewer.Agent, "review_request", id.ID); err != nil {
			return ReviewSummary{}, "", err
		}
		s, err := reviewSummary(ctx, tx, id.ID)
		return s, "", err
	}
	return ReviewSummary{}, "", nil
}

func findingLine(f Finding) string {
	where := ""
	if f.File != "" {
		where = " · " + f.File
		if f.Line > 0 {
			where += fmt.Sprintf(":%d", f.Line)
		}
	}
	return fmt.Sprintf("F%d [%s] %s%s (status %s)", f.Number, f.Severity, f.Title, where, f.Status)
}

func lastMessage(f Finding, roles ...string) string {
	for i := len(f.Comments) - 1; i >= 0; i-- {
		c := f.Comments[i]
		for _, r := range roles {
			if c.Role == r && c.Message != "" {
				return c.Message
			}
		}
	}
	return ""
}

func indent(text, prefix string) string {
	return prefix + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n"+prefix)
}

// reviewHandoffMessage tells an agent what the review expects in this phase.
func reviewHandoffMessage(j HandoffJob, t Ticket, r Review) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Agency handoff %s: you are the named agent %s for ticket %d, stage %s.\n", j.ID, j.ToAgent, t.ID, t.Stage)
	b.WriteString("Agency has already assigned this ticket to your Paseo session. Do not replace or hand off its owner yourself.\n")
	fmt.Fprintf(&b, "Before doing any work, run:\nagency ticket show %d\n", t.ID)
	fmt.Fprintf(&b, "Confirm agent.agent_id is %s (your assigned session ID), stage is %s, and handoff.id is %s. If any differs, stop: this assignment is stale.\n", j.AgentID, t.Stage, j.ID)
	b.WriteString("This exact handoff ID may be delivered more than once; do not repeat work already completed for this ID.\n")
	fmt.Fprintf(&b, "\nTicket: %s\n%s\n\n", t.Title, t.Description)
	diff := r.DiffRange
	switch j.Purpose {
	case "review_request":
		fmt.Fprintf(&b, "You are the REVIEWER (%s, review %s) for the work of the %s agent. Round %d of %d.\n", r.Reviewer, r.ID, r.StageAgent, r.Round, r.MaxRounds)
		b.WriteString("Never modify files, commit, switch branches, or transition the ticket: the worktree is shared and Agency rejects your submission if it changed.\n\n")
		if t.Prompt != "" {
			fmt.Fprintf(&b, "Review instructions:\n%s\n\n", t.Prompt)
		}
		if r.Round == 1 {
			fmt.Fprintf(&b, "Round 1 is a full review of the whole branch. Review the complete diff and the resulting files:\n\n  git diff %s\n\n", diff)
			b.WriteString("Record every finding before you submit. Blocking findings must be resolved before approval. Suggestions never block approval, but the stage agent must apply or decline each one with a reason, so raise a suggestion only when it is worth a decision.\n")
		} else {
			fmt.Fprintf(&b, "This is an incremental review of what changed since your last round:\n\n  git diff %s\n\n", diff)
			var changed []string
			for _, round := range r.Rounds {
				if round.Number == r.Round {
					changed = round.ChangedFiles
				}
			}
			fmt.Fprintf(&b, "New findings are only accepted for files changed in this round: %s\n\n", strings.Join(changed, ", "))
			b.WriteString("Resolve or reopen every finding below, then raise new findings only for regressions in the changed files.\n\n")
			for _, f := range r.Findings {
				if f.Status != "fixed" && f.Status != "disputed" {
					continue
				}
				fmt.Fprintf(&b, "%s\n", findingLine(f))
				if m := lastMessage(f, "stage_agent"); m != "" {
					fmt.Fprintf(&b, "  Stage agent (%s):\n%s\n", f.Status, indent(m, "    "))
				}
			}
			first := true
			for _, f := range r.Findings {
				if f.Severity != "suggestion" || (f.Status != "applied" && f.Status != "declined") {
					continue
				}
				if first {
					b.WriteString("\nSuggestion decisions (no action needed):\n")
					first = false
				}
				fmt.Fprintf(&b, "%s\n", findingLine(f))
				if m := lastMessage(f, "stage_agent"); m != "" {
					fmt.Fprintf(&b, "  Stage agent (%s):\n%s\n", f.Status, indent(m, "    "))
				}
			}
			b.WriteString("\nresolve: agency ticket review reply " + fmt.Sprint(t.ID) + " F1 --resolve [-m MESSAGE]\nreopen:  agency ticket review reply " + fmt.Sprint(t.ID) + " F1 --reopen -m MESSAGE\n")
		}
		fmt.Fprintf(&b, "\nAdd a finding: agency ticket review finding add %d --severity blocking|suggestion [--file FILE [--line N]] --title TITLE -m BODY\n", t.ID)
		fmt.Fprintf(&b, "Or several at once: agency ticket review finding add %d -f findings.yaml\n", t.ID)
		fmt.Fprintf(&b, "Show the review: agency ticket review show %d\n", t.ID)
		fmt.Fprintf(&b, "When done: agency ticket review submit %d -m SUMMARY\n", t.ID)
		b.WriteString("Submitting ends your round and the response says next_action: yield; end your turn then. Agency derives the verdict.\n")
	case "review_response":
		fmt.Fprintf(&b, "The reviewer (%s) requested changes in review %s, round %d of %d. You are the stage agent.\n\n", r.Reviewer, r.ID, r.Round, r.MaxRounds)
		b.WriteString("Findings you must answer:\n\n")
		for _, f := range r.Findings {
			if f.Severity == "blocking" && (f.Status == "open" || f.Status == "reopened" || f.Status == "upheld") {
				fmt.Fprintf(&b, "%s\n%s\n", findingLine(f), indent(f.Body, "    "))
				if m := lastMessage(f, "reviewer", "admin"); m != "" && m != f.Body {
					fmt.Fprintf(&b, "  Latest comment:\n%s\n", indent(m, "    "))
				}
				b.WriteString("\n")
			}
		}
		fmt.Fprintf(&b, "Fix each finding and commit, then answer it: agency ticket review reply %d F1 --fixed [-m MESSAGE]\n", t.ID)
		fmt.Fprintf(&b, "Or dispute it with a reason: agency ticket review reply %d F1 --dispute -m MESSAGE. Findings upheld by an admin cannot be disputed.\n", t.ID)
		if open := undecidedSuggestions(&r); len(open) > 0 {
			b.WriteString("\nSuggestions that need your decision:\n\n")
			for _, f := range open {
				fmt.Fprintf(&b, "%s\n%s\n\n", findingLine(f), indent(f.Body, "    "))
			}
			b.WriteString("Suggestions never block approval, but every suggestion needs a decision before you can resubmit: apply it or decline it with a reason.\n")
			fmt.Fprintf(&b, "Apply: commit the change, then agency ticket review reply %d F1 --applied [-m MESSAGE]\n", t.ID)
			fmt.Fprintf(&b, "Decline: agency ticket review reply %d F1 --declined -m REASON\n", t.ID)
			fmt.Fprintf(&b, "%s Decline when the suggestion is wrong, out of scope or not worth the change, and say why; never decline only to move on.\n\n", costText(&r))
		}
		fmt.Fprintf(&b, "When every blocking finding and every suggestion has an answer and your work is committed, run agency ticket transition %d.\n", t.ID)
		b.WriteString(TransitionGuidance(t.ID) + "\n")
		b.WriteString("Your worktree must be clean and history must not be rewritten. A fixed answer requires a new commit.\n")
		b.WriteString("If next_action is yield, end your turn; Agency activates the reviewer.\n")
	case "review_result":
		fmt.Fprintf(&b, "Review %s (%s) is APPROVED at commit %s. You are the stage agent.\n\n", r.ID, r.Reviewer, short(r.ApprovedCommit))
		if open := undecidedSuggestions(&r); len(open) > 0 {
			b.WriteString("Before the stage can advance, decide every suggestion below:\n\n")
			for _, f := range open {
				fmt.Fprintf(&b, "%s\n%s\n\n", findingLine(f), indent(f.Body, "    "))
			}
			b.WriteString("Choose for each suggestion on its merits:\n")
			fmt.Fprintf(&b, "- Decline with a reason: agency ticket review reply %d F1 --declined -m REASON. Nothing is committed and the approval stands.\n", t.ID)
			fmt.Fprintf(&b, "- Apply: commit the change, then agency ticket review reply %d F1 --applied [-m MESSAGE]. %s\n", t.ID, costText(&r))
			b.WriteString("Apply a suggestion when it is worth that review; decline it with a real reason when it is wrong, out of scope or not worth another round. Never decline only to move on.\n")
			fmt.Fprintf(&b, "Then request the transition: agency ticket transition %d\n", t.ID)
			b.WriteString(TransitionGuidance(t.ID) + "\n")
		} else {
			fmt.Fprintf(&b, "Request the transition again: agency ticket transition %d\n", t.ID)
			b.WriteString(TransitionGuidance(t.ID) + "\n")
			b.WriteString("A new commit now needs another review round. Command checks that already passed on the approved commit are not run again.\n")
		}
		b.WriteString("Follow the response. If waiting_for_human, end your turn and wait for Agency's wake-up; never approve the human gate yourself.\n")
	}
	return b.String()
}
