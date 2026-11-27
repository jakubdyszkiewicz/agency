package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"

	"go.yaml.in/yaml/v3"
)

type reviewClient struct {
	c        *api.Client
	ticketID string
}

func newReviewClient(base, id string) (*reviewClient, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return nil, errors.New("ticket ID must be a positive integer")
	}
	// Submitting a round runs a Git snapshot in the worker workspace (up to 60s).
	c, err := newAPI(base, 2*time.Minute)
	if err != nil {
		return nil, err
	}
	return &reviewClient{c: c, ticketID: strconv.FormatInt(n, 10)}, nil
}

func (r *reviewClient) call(resp *http.Response, err error, status int, out any) error {
	if err != nil {
		return fmt.Errorf("contact agency server: %w", err)
	}
	defer resp.Body.Close()
	return decodeAPIResponse(resp, status, out)
}

// current finds the review of the ticket's current stage.
func (r *reviewClient) current(ctx context.Context) (tickets.Review, error) {
	var ticket tickets.Ticket
	resp, err := r.c.GetTicket(ctx, r.ticketID)
	if err := r.call(resp, err, http.StatusOK, &ticket); err != nil {
		return tickets.Review{}, err
	}
	if ticket.Review == nil {
		return tickets.Review{}, fmt.Errorf("ticket %s has no review in its current stage", r.ticketID)
	}
	var review tickets.Review
	resp, err = r.c.GetReview(ctx, r.ticketID, ticket.Review.ID)
	return review, r.call(resp, err, http.StatusOK, &review)
}

// findingNumber accepts F3, f3 or 3.
func findingNumber(value string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimLeft(strings.ToUpper(value), "F"), 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("finding %q must look like F1", value)
	}
	return n, nil
}

func reviewCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected ticket review show, reply, submit, decide or finding; run agency --help")
	}
	switch args[0] {
	case "show":
		return reviewShow(ctx, args[1:], out, stderr)
	case "reply":
		return reviewReply(ctx, args[1:], out, stderr)
	case "submit":
		return reviewSubmit(ctx, args[1:], out, stderr)
	case "decide":
		return reviewDecide(ctx, args[1:], out, stderr)
	case "finding":
		return findingCommand(ctx, args[1:], out, stderr)
	}
	return fmt.Errorf("unknown review command %q", args[0])
}

func reviewShow(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket review show", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	round := fs.Int("round", 0, "show the Git range of this round instead of the current one")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: agency ticket review show [--round N] [--server URL] ID")
	}
	rc, err := newReviewClient(*base, fs.Arg(0))
	if err != nil {
		return err
	}
	review, err := rc.current(ctx)
	if err != nil {
		return err
	}
	if *round != 0 {
		found := false
		for _, r := range review.Rounds {
			if r.Number == *round {
				review.DiffRange, review.HeadCommit, found = r.DiffRange, r.HeadCommit, true
			}
		}
		if !found {
			return fmt.Errorf("review %s has no round %d", review.ID, *round)
		}
	}
	return printReview(out, *format, "show", review, false)
}

func reviewReply(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket review reply", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	fixed := fs.Bool("fixed", false, "stage agent: the finding is fixed in the latest commit")
	dispute := fs.Bool("dispute", false, "stage agent: the finding is not valid (requires -m)")
	applied := fs.Bool("applied", false, "stage agent: the suggestion is applied in a commit")
	declined := fs.Bool("declined", false, "stage agent: the suggestion is not applied (requires -m REASON)")
	resolve := fs.Bool("resolve", false, "reviewer: the fix or dispute resolves the finding")
	reopen := fs.Bool("reopen", false, "reviewer: the finding still applies (requires -m)")
	message := fs.String("m", "", "message")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: agency ticket review reply [--fixed|--dispute|--applied|--declined|--resolve|--reopen] [-m MESSAGE] [--server URL] ID FINDING")
	}
	action, chosen := "comment", 0
	for flag, name := range map[*bool]string{fixed: "fixed", dispute: "disputed", applied: "applied", declined: "declined", resolve: "resolved", reopen: "reopened"} {
		if *flag {
			action, chosen = name, chosen+1
		}
	}
	if chosen > 1 {
		return errors.New("choose at most one of --fixed, --dispute, --applied, --declined, --resolve and --reopen")
	}
	if *declined && strings.TrimSpace(*message) == "" {
		return errors.New("--declined needs a reason: -m REASON")
	}
	number, err := findingNumber(fs.Arg(1))
	if err != nil {
		return err
	}
	rc, err := newReviewClient(*base, fs.Arg(0))
	if err != nil {
		return err
	}
	review, err := rc.current(ctx)
	if err != nil {
		return err
	}
	var finding tickets.Finding
	body := api.ReplyToFinding{Action: api.ReplyToFindingAction(action), Message: apimapping.Opt(*message)}
	resp, err := rc.c.ReplyToFinding(ctx, rc.ticketID, review.ID, number, body)
	if err := rc.call(resp, err, http.StatusOK, &finding); err != nil {
		return err
	}
	return printFinding(out, *format, "reply", rc.ticketID, review.ID, finding)
}

func reviewSubmit(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket review submit", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	summary := fs.String("m", "", "summary of the round")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: agency ticket review submit [-m SUMMARY] [--server URL] ID")
	}
	rc, err := newReviewClient(*base, fs.Arg(0))
	if err != nil {
		return err
	}
	review, err := rc.current(ctx)
	if err != nil {
		return err
	}
	var result tickets.Review
	resp, err := rc.c.SubmitReview(ctx, rc.ticketID, review.ID, api.SubmitReview{Summary: apimapping.Opt(*summary)})
	if err := rc.call(resp, err, http.StatusOK, &result); err != nil {
		return err
	}
	return printReview(out, *format, "submit", result, true)
}

func reviewDecide(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket review decide", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	dismiss := fs.Bool("dismiss", false, "close the finding")
	uphold := fs.Bool("uphold", false, "keep the finding; it must be fixed")
	all := fs.Bool("all", false, "decide every escalated finding")
	message := fs.String("m", "", "message")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *dismiss == *uphold {
		return errors.New("choose exactly one of --dismiss and --uphold")
	}
	if (*all && fs.NArg() != 1) || (!*all && fs.NArg() != 2) {
		return errors.New("usage: agency ticket review decide --dismiss|--uphold [--all] [-m MESSAGE] [--server URL] ID [FINDING]")
	}
	decision := "dismiss"
	if *uphold {
		decision = "uphold"
	}
	rc, err := newReviewClient(*base, fs.Arg(0))
	if err != nil {
		return err
	}
	review, err := rc.current(ctx)
	if err != nil {
		return err
	}
	var numbers []int64
	if *all {
		for _, f := range review.Findings {
			if f.Status == "escalated" {
				numbers = append(numbers, f.Number)
			}
		}
		if len(numbers) == 0 {
			return errors.New("this review has no escalated findings")
		}
	} else {
		n, err := findingNumber(fs.Arg(1))
		if err != nil {
			return err
		}
		numbers = []int64{n}
	}
	var result tickets.Review
	for _, n := range numbers {
		body := api.DecideFinding{Decision: api.DecideFindingDecision(decision), Message: apimapping.Opt(*message)}
		resp, err := rc.c.DecideFinding(ctx, rc.ticketID, review.ID, n, body)
		if err := rc.call(resp, err, http.StatusOK, &result); err != nil {
			return err
		}
	}
	return printReview(out, *format, "decide", result, false)
}

type findingFile struct {
	Findings []struct {
		Severity string `yaml:"severity"`
		File     string `yaml:"file"`
		Line     int    `yaml:"line"`
		Title    string `yaml:"title"`
		Body     string `yaml:"body"`
	} `yaml:"findings"`
}

func findingCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected ticket review finding add, edit or delete")
	}
	action := args[0]
	if action != "add" && action != "edit" && action != "delete" {
		return fmt.Errorf("unknown finding command %q", action)
	}
	fs := flags("ticket review finding "+action, stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	severity := fs.String("severity", "", "blocking or suggestion")
	file := fs.String("file", "", "repository-relative file the finding concerns")
	line := fs.Int("line", 0, "line in the file")
	title := fs.String("title", "", "one-line title")
	message := fs.String("m", "", "finding text")
	var bulk *string
	if action == "add" {
		bulk = fs.String("f", "", "YAML file with a findings list")
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	want := 1
	if action != "add" {
		want = 2
	}
	if fs.NArg() != want {
		return fmt.Errorf("usage: agency ticket review finding %s [flags] ID%s", action, map[bool]string{true: " FINDING", false: ""}[want == 2])
	}
	rc, err := newReviewClient(*base, fs.Arg(0))
	if err != nil {
		return err
	}
	review, err := rc.current(ctx)
	if err != nil {
		return err
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch action {
	case "add":
		type input struct {
			severity, file, title, body string
			line                        int
		}
		var list []input
		if *bulk != "" {
			data, err := os.ReadFile(*bulk)
			if err != nil {
				return err
			}
			var parsed findingFile
			decoder := yaml.NewDecoder(bytes.NewReader(data))
			decoder.KnownFields(true)
			if err := decoder.Decode(&parsed); err != nil || len(parsed.Findings) == 0 {
				return fmt.Errorf("%s must contain a findings list: %v", *bulk, err)
			}
			for _, f := range parsed.Findings {
				list = append(list, input{f.Severity, f.File, f.Title, f.Body, f.Line})
			}
		} else {
			list = []input{{*severity, *file, *title, *message, *line}}
		}
		var added []tickets.Finding
		for _, in := range list {
			if in.severity == "" || in.title == "" {
				return errors.New("a finding needs a severity and a title")
			}
			body := api.CreateFinding{Severity: api.CreateFindingSeverity(in.severity), Title: in.title, Body: in.body, File: apimapping.Opt(in.file), Line: apimapping.Opt(in.line)}
			var finding tickets.Finding
			resp, err := rc.c.CreateFinding(ctx, rc.ticketID, review.ID, body)
			if err := rc.call(resp, err, http.StatusCreated, &finding); err != nil {
				return fmt.Errorf("after adding %d findings: %w", len(added), err)
			}
			added = append(added, finding)
		}
		if *format == "json" {
			return json.NewEncoder(out).Encode(added)
		}
		for _, f := range added {
			if err := printFinding(out, *format, "add", rc.ticketID, review.ID, f); err != nil {
				return err
			}
		}
		return nil
	case "edit":
		number, err := findingNumber(fs.Arg(1))
		if err != nil {
			return err
		}
		var patch api.UpdateFinding
		if given["severity"] {
			s := api.UpdateFindingSeverity(*severity)
			patch.Severity = &s
		}
		if given["file"] {
			patch.File = file
		}
		if given["line"] {
			patch.Line = line
		}
		if given["title"] {
			patch.Title = title
		}
		if given["m"] {
			patch.Body = message
		}
		var finding tickets.Finding
		resp, err := rc.c.UpdateFinding(ctx, rc.ticketID, review.ID, number, patch)
		if err := rc.call(resp, err, http.StatusOK, &finding); err != nil {
			return err
		}
		return printFinding(out, *format, "edit", rc.ticketID, review.ID, finding)
	default:
		number, err := findingNumber(fs.Arg(1))
		if err != nil {
			return err
		}
		resp, err := rc.c.DeleteFinding(ctx, rc.ticketID, review.ID, number)
		if err := rc.call(resp, err, http.StatusNoContent, nil); err != nil {
			return err
		}
		if *format == "json" {
			return json.NewEncoder(out).Encode(map[string]any{"ticket_id": rc.ticketID, "review_id": review.ID, "finding": number, "deleted": true})
		}
		return printMarkdown(out, map[string]any{"kind": "review", "action": "finding-delete", "id": rc.ticketID, "review_id": review.ID, "finding": number, "deleted": true},
			fmt.Sprintf("# Ticket %s: finding deleted\n\nF%d was removed from review %s.\n", rc.ticketID, number, review.ID))
	}
}

func writeFinding(b *strings.Builder, f tickets.Finding, thread bool) {
	where := ""
	if f.File != "" {
		where = " · `" + f.File
		if f.Line > 0 {
			where += fmt.Sprintf(":%d", f.Line)
		}
		where += "`"
	}
	fmt.Fprintf(b, "### F%d [%s] %s: %s%s\n", f.Number, f.Severity, f.Status, f.Title, where)
	if f.Body != "" {
		fmt.Fprintf(b, "\n%s\n", f.Body)
	}
	if f.Severity == "suggestion" && f.Status == "open" {
		b.WriteString("\nDecision: undecided.\n")
	}
	if f.Severity == "suggestion" && (f.Status == "applied" || f.Status == "declined") {
		for i := len(f.Comments) - 1; i >= 0; i-- {
			if c := f.Comments[i]; c.Role == "stage_agent" && c.Action == f.Status {
				fmt.Fprintf(b, "\nDecision: %s in round %d", c.Action, c.Round)
				if c.Message != "" {
					fmt.Fprintf(b, ": %s", strings.ReplaceAll(strings.TrimSpace(c.Message), "\n", " "))
				}
				b.WriteString("\n")
				break
			}
		}
	}
	if thread {
		for _, c := range f.Comments {
			if c.Action == "open" && c.Message == "" {
				continue
			}
			commit := ""
			if c.Commit != "" {
				commit = " at " + c.Commit[:min(len(c.Commit), 12)]
			}
			fmt.Fprintf(b, "\n- **%s** (%s, round %d%s)", c.Role, c.Action, c.Round, commit)
			if c.Message != "" {
				fmt.Fprintf(b, ": %s", strings.ReplaceAll(strings.TrimSpace(c.Message), "\n", "\n  "))
			}
		}
		if len(f.Comments) > 0 {
			b.WriteByte('\n')
		}
	}
	b.WriteByte('\n')
}

func printFinding(out io.Writer, format outputFormat, action, ticketID, reviewID string, f tickets.Finding) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(f)
	}
	var body strings.Builder
	fmt.Fprintf(&body, "# Ticket %s: finding F%d\n\n", ticketID, f.Number)
	writeFinding(&body, f, true)
	return printMarkdown(out, map[string]any{"kind": "review", "action": "finding-" + action, "id": ticketID, "review_id": reviewID, "finding": f.Number, "status": f.Status, "severity": f.Severity}, body.String())
}

func printReview(out io.Writer, format outputFormat, action string, r tickets.Review, yield bool) error {
	if format == "json" {
		result := struct {
			tickets.Review
			NextAction string `json:"next_action,omitempty"`
		}{Review: r}
		if yield {
			result.NextAction = "yield"
		}
		return json.NewEncoder(out).Encode(result)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Ticket %d: review %s\n\n", r.TicketID, r.Reviewer)
	fmt.Fprintf(&b, "Status: **%s**, round %d of %d. Next: %s. Stage agent: %s. Reviewer: %s (%s).\n", r.Status, r.Round, r.MaxRounds, strings.ReplaceAll(r.Turn, "_", " "), r.StageAgent, r.Reviewer, r.ReviewerAgent)
	if total := r.UndecidedSuggestions + r.AppliedSuggestions + r.DeclinedSuggestions; total > 0 {
		fmt.Fprintf(&b, "\nSuggestions: %d (%d applied, %d declined, %d undecided).\n", total, r.AppliedSuggestions, r.DeclinedSuggestions, r.UndecidedSuggestions)
	}
	if r.DiffRange != "" {
		fmt.Fprintf(&b, "\n## Git range for this round\n\n```sh\ngit diff %s\n```\n", r.DiffRange)
		for _, round := range r.Rounds {
			if round.Number == r.Round {
				scope := "the whole branch from the merge base with the dispatch base"
				if round.Scope == "incremental" {
					scope = "only what changed since the previous round"
					fmt.Fprintf(&b, "\nChanged files: %s\n", strings.Join(round.ChangedFiles, ", "))
				}
				fmt.Fprintf(&b, "\nScope: %s round, %s.\n", round.Scope, scope)
			}
		}
	}
	b.WriteString("\n## Findings\n\n")
	if len(r.Findings) == 0 {
		b.WriteString("No findings.\n")
	}
	for _, f := range r.Findings {
		writeFinding(&b, f, true)
	}
	switch {
	case yield && r.Turn != "reviewer":
		b.WriteString("\n## Next steps\n\nYour round is complete. End your turn now; Agency activates the next agent.\n")
	case action == "show":
		switch r.Status {
		case "reviewing":
			fmt.Fprintf(&b, "\n## Next steps\n\nReviewer: add findings with `agency ticket review finding add %d`, resolve or reopen answered findings with `agency ticket review reply`, then `agency ticket review submit %d`.\n", r.TicketID, r.TicketID)
		case "changes_requested":
			fmt.Fprintf(&b, "\n## Next steps\n\nStage agent: fix and commit, or dispute, every open blocking finding with `agency ticket review reply %d F1 --fixed` or `--dispute -m MESSAGE`, then `agency ticket transition %d`.\n", r.TicketID, r.TicketID)
			suggestionSteps(&b, r)
		case "approved":
			if r.UndecidedSuggestions > 0 {
				fmt.Fprintf(&b, "\n## Next steps\n\nStage agent: decide every undecided suggestion, then run `agency ticket transition %d`.\n", r.TicketID)
				suggestionSteps(&b, r)
			} else {
				fmt.Fprintf(&b, "\n## Next steps\n\nStage agent: run `agency ticket transition %d` again.\n", r.TicketID)
			}
		case "escalated":
			fmt.Fprintf(&b, "\n## Next steps\n\nAn admin decides each escalated finding: `agency ticket review decide %d F1 --dismiss|--uphold`.\n", r.TicketID)
		}
	}
	metadata := map[string]any{"kind": "review", "action": action, "id": r.TicketID, "review_id": r.ID, "stage": r.Stage, "status": r.Status, "round": r.Round, "max_rounds": r.MaxRounds, "turn": r.Turn, "open_blocking_findings": r.OpenBlockingFindings, "undecided_suggestions": r.UndecidedSuggestions, "applied_suggestions": r.AppliedSuggestions, "declined_suggestions": r.DeclinedSuggestions, "base_commit": r.BaseCommit, "head_commit": r.HeadCommit}
	if yield && r.Turn != "reviewer" {
		metadata["next_action"] = "yield"
	}
	return printMarkdown(out, metadata, b.String())
}

// suggestionSteps names the undecided suggestions and both reply commands.
func suggestionSteps(b *strings.Builder, r tickets.Review) {
	var labels []string
	for _, f := range r.Findings {
		if f.Severity == "suggestion" && f.Status == "open" {
			labels = append(labels, fmt.Sprintf("F%d", f.Number))
		}
	}
	if len(labels) == 0 {
		return
	}
	fmt.Fprintf(b, "\nUndecided suggestions: %s. Apply one after committing the change with `agency ticket review reply %d F1 --applied [-m MESSAGE]`, or decline it with a reason: `agency ticket review reply %d F1 --declined -m REASON`. A commit after approval opens another review round.\n", strings.Join(labels, ", "), r.TicketID, r.TicketID)
}
