package ticketoutput

import (
	"agency/internal/auth"
	"agency/internal/tickets"
	"encoding/json"
	"fmt"
	"go.yaml.in/yaml/v3"
	"io"
	"os"
	"strings"
	"time"
)

// Viewer is who reads the printed ticket: the text addresses a project lead
// differently, and a Paseo agent that is not the ticket's agent is told to yield.
type Viewer struct {
	Lead         bool
	PaseoAgentID string
}

// EnvironmentViewer is the CLI's caller, from its token and Paseo session.
func EnvironmentViewer() Viewer {
	claims, _ := auth.Peek(os.Getenv("AGENCY_TOKEN"))
	return Viewer{Lead: claims.Role == "project_lead", PaseoAgentID: os.Getenv("PASEO_AGENT_ID")}
}

// PrintTicket prints the ticket for the CLI's caller.
func PrintTicket(out io.Writer, format string, action, baseURL string, t tickets.Ticket) error {
	return PrintTicketFor(out, format, action, baseURL, t, EnvironmentViewer())
}

// PrintTicketFor prints the ticket for the given viewer. The server uses it
// for text it sends to agents, so that its own environment never applies.
func PrintTicketFor(out io.Writer, format string, action, baseURL string, t tickets.Ticket, viewer Viewer) error {
	if action == "claim" && t.Agent == nil {
		return fmt.Errorf("server did not return a ticket agent association")
	}
	lead := viewer.Lead
	if caller := viewer.PaseoAgentID; caller != "" && !lead && t.Agent != nil && t.Agent.AgentID != caller && action != "claim" {
		t.NextAction = "yield"
		t.Prompt = ""
		t.NextStages = nil
	}
	if format == "json" && action != "instructions" {
		return json.NewEncoder(out).Encode(t)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "# Ticket %d\n\n", t.ID)
	switch action {
	case "claim":
		fmt.Fprintf(&text, "Ticket %d is linked to Paseo agent %s on host %s.\n", t.ID, t.Agent.AgentID, t.Agent.HostID)
	case "instructions":
		if t.ArchivedAt != nil {
			fmt.Fprintf(&text, "Ticket %d is archived.\n", t.ID)
		} else {
			fmt.Fprintf(&text, "You have been assigned ticket %d.\n", t.ID)
		}
	case "create":
		if t.Stage == "" {
			fmt.Fprintf(&text, "Ticket %d successfully created.\n", t.ID)
		} else {
			fmt.Fprintf(&text, "Ticket %d successfully created in stage %s.\n", t.ID, t.Stage)
		}
	case "transition":
		if t.PreviousStage == t.Stage {
			fmt.Fprintf(&text, "Ticket %d is already in stage %s. No transition was made.\n", t.ID, t.Stage)
		} else {
			fmt.Fprintf(&text, "Ticket %d successfully transitioned from %s to %s.\n", t.ID, t.PreviousStage, t.Stage)
		}
	default:
		if t.Stage != "" {
			fmt.Fprintf(&text, "Current stage: %s.\n", t.Stage)
		}
		if t.Status != "" {
			fmt.Fprintf(&text, "Status: %s.", t.Status)
			if t.StatusReason != "" {
				fmt.Fprintf(&text, " %s.", strings.TrimSuffix(t.StatusReason, "."))
			}
			text.WriteByte('\n')
		}
	}
	if t.Description != "" {
		fmt.Fprintf(&text, "\n## Description\n\n%s\n", t.Description)
	}
	if t.ArchivedAt != nil {
		fmt.Fprintf(&text, "\nArchived at %s.\n", t.ArchivedAt.Format("2006-01-02T15:04:05Z07:00"))
	}
	if len(t.HumanGates) > 0 {
		text.WriteString("\n## Human approval\n\n")
		for _, g := range t.HumanGates {
			fmt.Fprintf(&text, "%s → %s, check %s: **%s** (approval %s).\n", g.Stage, g.To, g.Name, g.Status, g.ID)
			if g.Wakeup != nil {
				fmt.Fprintf(&text, "Wake-up delivery: %s. %s\n", g.Wakeup.Status, g.Wakeup.Error)
			}
		}
	}
	reviewTurn := t.Review != nil && t.Review.Status == "reviewing" && t.NextAction != "yield" && t.Agent != nil && t.Agent.Name == t.Review.ReviewerAgent
	if r := t.Review; r != nil {
		fmt.Fprintf(&text, "\n## Review\n\n%s: **%s**, round %d of %d, next: %s. Stage agent %s, reviewer %s (%s). %d unresolved blocking findings%s.\n", r.Reviewer, r.Status, r.Round, r.MaxRounds, strings.ReplaceAll(r.Turn, "_", " "), r.StageAgent, r.Reviewer, r.ReviewerAgent, r.OpenBlockingFindings, suggestionCounts(r))
		if r.DiffRange != "" {
			fmt.Fprintf(&text, "\nGit range of the current round: `git diff %s`\n", r.DiffRange)
		}
		switch r.Status {
		case "changes_requested":
			fmt.Fprintf(&text, "\nStage agent: read the findings with `agency ticket review show %d`, fix and commit or dispute each open blocking finding (`agency ticket review reply %d F1 --fixed` or `--dispute -m MESSAGE`), then run `agency ticket transition %d`.\n", t.ID, t.ID, t.ID)
			if r.UndecidedSuggestions > 0 {
				fmt.Fprintf(&text, "Decide every suggestion too: `agency ticket review reply %d F2 --applied [-m MESSAGE]` after committing the change, or `--declined -m REASON`.\n", t.ID)
			}
		case "approved":
			if r.UndecidedSuggestions > 0 {
				fmt.Fprintf(&text, "\nThe review is approved at commit %s. Stage agent: decide the %d undecided suggestions (read them with `agency ticket review show %d`): decline with `agency ticket review reply %d F1 --declined -m REASON`, or commit the change and run `agency ticket review reply %d F1 --applied [-m MESSAGE]`, which needs another review round. Then run `agency ticket transition %d`.\n", r.ApprovedCommit, r.UndecidedSuggestions, t.ID, t.ID, t.ID, t.ID)
			} else {
				fmt.Fprintf(&text, "\nThe review is approved at commit %s. Stage agent: run `agency ticket transition %d` again.\n", r.ApprovedCommit, t.ID)
			}
		case "escalated":
			fmt.Fprintf(&text, "\nUnresolved findings were escalated. An admin decides them with `agency ticket review decide %d`; wait for Agency to wake you.\n", t.ID)
		}
	}
	if p := t.PullRequest; p != nil {
		writePullRequest(&text, t, *p)
	}
	if q := t.Question; q != nil {
		writeQuestion(&text, t, *q, lead)
	}
	retros := 0
	if t.RetroCount != nil {
		retros = *t.RetroCount
	}
	requests := t.RetroRequests
	if retros > 0 || len(requests) > 0 {
		noun := "retros"
		if retros == 1 {
			noun = "retro"
		}
		fmt.Fprintf(&text, "\n## Retros\n\n%d %s recorded.", retros, noun)
		if retros > 0 {
			fmt.Fprintf(&text, " Read them with `agency ticket retro list %d`.", t.ID)
		}
		text.WriteString("\n")
		if len(requests) > 0 {
			text.WriteString("\n" + RetroRequestLines(t.ID, requests))
		}
	}
	if t.Verification != nil {
		fmt.Fprintf(&text, "\n## Last transition verification\n\n%s → %s: **%s** (attempt %s).\n", t.Verification.From, t.Verification.To, t.Verification.Status, t.Verification.ID)
		writeVerificationSummary(&text, t, *t.Verification)
	}
	if !reviewTurn {
		writeStageVerification(&text, t, lead)
	}
	if action == "instructions" && t.ArchivedAt == nil && t.NextAction != "yield" {
		text.WriteString("\n## Working with agency\n\n")
		text.WriteString("1. Read the ticket title, description, and current stage instructions.\n")
		if t.Project != "" {
			text.WriteString("2. Complete the work requested by the current stage instructions.\n")
			text.WriteString("3. When the stage work is complete, run a transition command from Next steps below. If several are listed, choose the one appropriate for the work.\n")
			text.WriteString("4. Read the transition response. If next_action is yield or an agent handoff is reported, end your turn: Agency activates the next agent. Otherwise follow the new stage instructions. Repeat until a terminal stage says no next transition is required. If already in a terminal stage, stop and report completion.\n")
			text.WriteString("5. A transition may run server-side checks, listed under Verification when leaving the stage, and take several minutes. Run it as a single command, not chained with other commands, as a foreground command with a shell timeout long enough for the checks. Pause repository writes while it runs. If your shell tool stops it, the checks keep running: run the same transition again to wait for the attempt and get its result. A 409 \"transition verification is already running\" means another request's verification of this ticket is still running: wait a few minutes, then read its result under Last transition verification in `agency ticket show` and follow it. For command failures, use stdout and stderr to fix the issue and retry. If status is waiting_for_human, end your turn and wait for Agency's wake-up message. Do not accept a human gate yourself, poll for approval, or change repository files while waiting. On wake-up, read the ticket, verify it is still assigned to you, and retry the requested transition. Do not assume a transition succeeded. Read the whole response and do not truncate it: it contains the next step and the next stage's instructions.\n")
		} else {
			text.WriteString("2. This ticket needs a project workflow before stage-based work can begin. Report this to the requester.\n")
		}
		fmt.Fprintf(&text, "\nTo refresh the ticket and its current instructions, execute:\n\n```sh\nagency ticket show%s %d\n```\n", serverArgument(baseURL), t.ID)
	}
	switch {
	case t.ArchivedAt != nil:
		text.WriteString("\n## Next steps\n\nThis ticket is archived. No further work is required.\n")
	case t.NextAction == "yield" && t.PullRequest != nil && t.PullRequest.Stage == t.Stage && !t.PullRequest.RoundOpen && isActivePullRequest(*t.PullRequest):
		fmt.Fprintf(&text, "\n## Next steps\n\nNo round is open. Agency watches PR #%d and wakes you when something needs you. End your turn now; do not poll GitHub or change repository files.\n", t.PullRequest.Number)
	case !lead && t.NextAction == "yield" && t.Question != nil && (t.Question.Status == tickets.QuestionOpen || t.Question.Status == tickets.QuestionEscalated):
		fmt.Fprintf(&text, "\n## Waiting for an answer\n\nYou asked %s. End your turn now; Agency wakes you with the answer. Do not transition the ticket, poll, or change repository files while you wait.\n", t.Question.Label)
	case lead && t.Project != "":
		fmt.Fprintf(&text, "\n## Next steps\n\nYou are viewing this ticket as the project lead. Dispatch a backlog ticket with `agency ticket dispatch %d`, send its worker a message with `agency ticket message send %d -m MESSAGE`, and read questions and messages with `agency ticket question show %d` and `agency ticket message list %d`. Stage transitions belong to the worker.\n", t.ID, t.ID, t.ID, t.ID)
	case t.NextAction == "yield":
		text.WriteString("\n## Agent handoff\n\nYour turn is complete. End your turn now; do not perform the destination stage or change repository files. Agency will create or resume the assigned agent and send its instructions. No idle acknowledgement is needed.\n")
		if t.Handoff != nil {
			fmt.Fprintf(&text, "\n%s → %s · stage %s · **%s** (handoff %s).\n", t.Handoff.FromAgent, t.Handoff.ToAgent, t.Handoff.Stage, t.Handoff.Status, t.Handoff.ID)
			if t.Handoff.Error != "" {
				fmt.Fprintf(&text, "\n%s\n", t.Handoff.Error)
			}
		}
	case t.Project == "":
		text.WriteString("\n## Next steps\n\nThis ticket has no project workflow. Stage transitions are unavailable.\n")
	default:
		if t.Prompt != "" {
			text.WriteString("\n## Stage instructions\n\n")
			text.WriteString(t.Prompt)
			if !strings.HasSuffix(t.Prompt, "\n") {
				text.WriteByte('\n')
			}
		}
		text.WriteString("\n## Next steps\n\n")
		switch {
		case reviewTurn:
			fmt.Fprintf(&text, "You are the reviewer. Do not modify files, commit, switch branches or transition the ticket.\n\n1. Show the review: `agency ticket review show %d`\n2. Inspect the exact changes with `git diff %s`.\n3. Add findings: `agency ticket review finding add %d --severity blocking|suggestion [--file FILE --line N] --title TITLE -m BODY`.\n4. In later rounds, resolve or reopen each fixed or disputed finding: `agency ticket review reply %d F1 --resolve` or `--reopen -m MESSAGE`.\n5. End the round with `agency ticket review submit %d -m SUMMARY`, then end your turn.\n", t.ID, t.Review.DiffRange, t.ID, t.ID, t.ID)
		case t.Stage == "backlog" && t.Agent == nil && action != "instructions" && action != "claim":
			fmt.Fprintf(&text, "Dispatch an agent to start this ticket:\n\n```sh\nagency ticket dispatch%s %d\n```\n", serverArgument(baseURL), t.ID)
		case t.Terminal:
			text.WriteString("This is a terminal stage. No next transition is required.\n")
		case len(t.NextStages) > 0:
			text.WriteString("When the stage work is complete, execute:\n\n```sh\nagency ticket transition")
			text.WriteString(serverArgument(baseURL))
			fmt.Fprintf(&text, " %d\n```\n\n%s\n", t.ID, tickets.TransitionGuidance(t.ID))
		default:
			text.WriteString("No other stage is defined in this workflow.\n")
		}
	}
	metadata := map[string]any{
		"kind": "ticket", "action": action, "id": t.ID, "title": t.Title,
		"created_at": t.CreatedAt, "updated_at": t.UpdatedAt,
	}
	if t.Status != "" {
		metadata["status"] = t.Status
	}
	if t.StatusReason != "" {
		metadata["status_reason"] = t.StatusReason
	}
	if t.Agent != nil {
		metadata["agent"] = t.Agent
	}
	if t.AgentState != nil {
		metadata["agent_state"] = t.AgentState
	}
	if t.NextAction != "" {
		metadata["next_action"] = t.NextAction
	}
	if t.Handoff != nil {
		metadata["handoff"] = t.Handoff
	}
	if t.ArchivedAt != nil {
		metadata["archived_at"] = t.ArchivedAt
	}
	if t.Question != nil {
		metadata["question"] = map[string]any{"label": t.Question.Label, "status": t.Question.Status}
	}
	if t.RetroCount != nil && *t.RetroCount > 0 {
		metadata["retros"] = *t.RetroCount
	}
	if len(t.RetroRequests) > 0 {
		metadata["retro_requests"] = len(t.RetroRequests)
	}
	if t.CreatedBy != "" {
		metadata["created_by"] = t.CreatedBy
	}
	if p := t.PullRequest; p != nil {
		metadata["pull_request"] = map[string]any{"number": p.Number, "url": p.URL, "status": p.Status, "round": p.Round, "max_rounds": p.MaxRounds, "round_open": p.RoundOpen, "ready": p.Ready}
	}
	if t.Project != "" {
		metadata["project"], metadata["workflow"], metadata["stage"] = t.Project, t.Workflow, t.Stage
		metadata["terminal"] = t.Terminal
		if len(t.NextStages) > 0 {
			metadata["next_stages"] = t.NextStages
		}
	}
	if t.PreviousStage != "" {
		metadata["previous_stage"] = t.PreviousStage
	}
	if format == "json" {
		return json.NewEncoder(out).Encode(struct {
			Ticket       tickets.Ticket `json:"ticket"`
			Instructions string         `json:"instructions"`
		}{t, text.String()})
	}
	return printMarkdown(out, metadata, text.String())
}

// serverArgument names the server in suggested commands only when a plain agency
// invocation would not reach it: agents have AGENCY_SERVER in their environment.
func serverArgument(baseURL string) string {
	implicit := os.Getenv("AGENCY_SERVER")
	if implicit == "" {
		implicit = "http://127.0.0.1:8080"
	}
	if baseURL == "" || baseURL == implicit {
		return ""
	}
	return " --server '" + strings.ReplaceAll(baseURL, "'", "'\"'\"'") + "'"
}

func printMarkdown(out io.Writer, metadata map[string]any, body string) error {
	// yaml/v3's interface handling panics for *time.Time values in map metadata.
	// Use time values consistently for optional archive/acceptance timestamps.
	normalized := make(map[string]any, len(metadata))
	for key, value := range metadata {
		if stamp, ok := value.(*time.Time); ok {
			if stamp == nil {
				normalized[key] = nil
			} else {
				normalized[key] = *stamp
			}
		} else {
			normalized[key] = value
		}
	}
	var frontmatter strings.Builder
	encoder := yaml.NewEncoder(&frontmatter)
	encoder.SetIndent(2)
	if err := encoder.Encode(normalized); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "---\n%s---\n\n%s", frontmatter.String(), body)
	return err
}

func isActivePullRequest(p tickets.PullRequestSummary) bool {
	switch p.Status {
	case tickets.PRWatching, tickets.PREscalated, tickets.PRClosed, tickets.PRFailed:
		return true
	}
	return false
}

func writePullRequest(text *strings.Builder, t tickets.Ticket, p tickets.PullRequestSummary) {
	fmt.Fprintf(text, "\n## Pull request\n\nPR #%d (%s) in %s: **%s**, round %d of %d. Agent login %s, %s into %s.\n", p.Number, p.URL, p.Repository, p.Status, p.Round, p.MaxRounds, p.AgentLogin, p.HeadBranch, p.BaseBranch)
	fmt.Fprintf(text, "\nChecks: %d passed, %d failed, %d pending of %d.", p.Checks.Passed, p.Checks.Failed, p.Checks.Pending, p.Checks.Total)
	if p.ReviewDecision != "" {
		fmt.Fprintf(text, " Review decision: %s.", p.ReviewDecision)
	}
	if p.Ready {
		text.WriteString(" The PR is ready to merge.")
	}
	text.WriteByte('\n')
	if p.RequireUpToDate {
		switch {
		case p.BehindBy == nil:
			fmt.Fprintf(text, "\nBase %s: not compared yet.\n", p.BaseBranch)
		case *p.BehindBy > 0:
			fmt.Fprintf(text, "\nBase %s at %s: the branch is %d %s behind; Agency wakes the agent to merge it once the PR is otherwise ready.\n", p.BaseBranch, shortCommit(p.BaseHead), *p.BehindBy, map[bool]string{true: "commit", false: "commits"}[*p.BehindBy == 1])
		default:
			fmt.Fprintf(text, "\nBase %s at %s: the branch is up to date.\n", p.BaseBranch, shortCommit(p.BaseHead))
		}
	}
	if p.Escalation != "" {
		fmt.Fprintf(text, "\n%s\n", p.Escalation)
	}
	if p.PollError != "" {
		fmt.Fprintf(text, "\nLast poll failed: %s\n", p.PollError)
	}
	if p.Warning != "" {
		fmt.Fprintf(text, "\n**Warning:** %s.\n", p.Warning)
	}
	if p.MergeCommit != "" {
		fmt.Fprintf(text, "\nMerged as %s by %s.\n", p.MergeCommit, p.MergedBy)
	}
	if len(p.Conditions) > 0 {
		fmt.Fprintf(text, "\nConditions to fix: %s.\n", strings.Join(p.Conditions, ", "))
	}
	if len(p.Items) > 0 {
		title := "Items of the latest round"
		if p.RoundOpen {
			title = fmt.Sprintf("Items of round %d", p.Round)
		}
		fmt.Fprintf(text, "\n### %s\n\n", title)
		for _, it := range p.Items {
			where := ""
			if it.Path != "" {
				where = " " + it.Path
				if it.Line > 0 {
					where += fmt.Sprintf(":%d", it.Line)
				}
			}
			fmt.Fprintf(text, "- %s [%s] **%s**%s %s", it.Label, it.Kind, it.Status, where, it.URL)
			if it.Excerpt != "" {
				fmt.Fprintf(text, ": %s", it.Excerpt)
			}
			text.WriteByte('\n')
		}
	}
	if p.RoundOpen && t.NextAction != "yield" {
		fmt.Fprintf(text, "\nHandle the round: read the threads and comments in full with gh, fix and reply, commit and push, then run `agency ticket transition %d` and end your turn. Run `agency ticket pr escalate %d -m MESSAGE` if you cannot make progress.\n", t.ID, t.ID)
	}
}

func writeQuestion(text *strings.Builder, t tickets.Ticket, q tickets.Question, lead bool) {
	fmt.Fprintf(text, "\n## Question %s\n\n%s asked in stage %s: **%s**.\n\n%s\n", q.Label, "The "+q.AgentName+" agent", q.Stage, q.Status, quoteBlock(q.Body))
	if q.Escalation != "" {
		fmt.Fprintf(text, "\nEscalation: %s\n", q.Escalation)
	}
	if q.Answer != "" {
		fmt.Fprintf(text, "\nAnswered by %s:\n\n%s\n", q.AnsweredBy, quoteBlock(q.Answer))
	}
	if q.CancelReason != "" {
		fmt.Fprintf(text, "\nCanceled: %s\n", q.CancelReason)
	}
	if lead && q.Status == tickets.QuestionOpen {
		fmt.Fprintf(text, "\nAnswer it with `agency ticket question answer %d %s -m ANSWER`, or escalate it with `agency ticket question escalate %d %s -m NOTE`.\n", t.ID, q.Label, t.ID, q.Label)
	}
}

func quoteBlock(body string) string {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

// RetroRequestLines describes the retro requests of a ticket, one line each,
// with how to ask again when one failed.
func RetroRequestLines(id int64, requests []tickets.RetroRequest) string {
	var b strings.Builder
	noun := "agents"
	if len(requests) == 1 {
		noun = "agent"
	}
	fmt.Fprintf(&b, "Agency asked %d %s for a retro:\n", len(requests), noun)
	failed := false
	for _, r := range requests {
		fmt.Fprintf(&b, "- the %s agent: ", r.AgentName)
		answered := "no retro yet"
		if len(r.Retros) > 0 {
			answered = "answered with " + strings.Join(r.Retros, ", ")
		}
		switch r.Status {
		case "sent":
			b.WriteString("sent, " + answered)
		case "failed":
			failed = true
			fmt.Fprintf(&b, "failed after %d attempts", r.Attempts)
			if r.Error != "" {
				b.WriteString(": " + strings.TrimSuffix(r.Error, "."))
			}
			b.WriteString(". " + answered)
		case "canceled":
			b.WriteString("canceled, " + answered)
		default:
			b.WriteString("asking, " + answered)
		}
		b.WriteString("\n")
	}
	if failed {
		fmt.Fprintf(&b, "Ask again with `agency ticket retro request %d`.\n", id)
	}
	return b.String()
}

func suggestionCounts(r *tickets.ReviewSummary) string {
	var parts []string
	if r.UndecidedSuggestions > 0 {
		parts = append(parts, fmt.Sprintf("%d suggestions need a decision", r.UndecidedSuggestions))
	}
	if r.DeclinedSuggestions > 0 {
		parts = append(parts, fmt.Sprintf("%d declined", r.DeclinedSuggestions))
	}
	if len(parts) == 0 {
		return ""
	}
	return ", " + strings.Join(parts, ", ")
}
