package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"agency/internal/ticketoutput"
	"agency/internal/tickets"
	"agency/internal/workflow"

	"go.yaml.in/yaml/v3"
)

type outputFormat string

func (f *outputFormat) String() string { return string(*f) }
func (f *outputFormat) Set(value string) error {
	if value == "text" {
		value = "markdown"
	}
	if value != "markdown" && value != "json" {
		return fmt.Errorf("output must be markdown or json (text is an alias for markdown)")
	}
	*f = outputFormat(value)
	return nil
}

func outputFlag(fs *flag.FlagSet) *outputFormat {
	f := outputFormat("markdown")
	fs.Var(&f, "o", "output format: markdown or json (text is an alias for markdown)")
	fs.Var(&f, "output", "output format: markdown or json (text is an alias for markdown)")
	return &f
}

// Accept options before or after positional arguments, like `ticket show 1 -o json`.
func parseFlags(fs *flag.FlagSet, args []string) error {
	var options, positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		options = append(options, arg)
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		option := fs.Lookup(name)
		if option == nil || name == "help" || name == "h" {
			return fs.Parse(options)
		}
		boolean, ok := option.Value.(interface{ IsBoolFlag() bool })
		if !hasValue && (!ok || !boolean.IsBoolFlag()) {
			if i+1 == len(args) {
				return fs.Parse(options)
			}
			i++
			options = append(options, args[i])
		}
	}
	return fs.Parse(append(append(options, "--"), positional...))
}

func printTicket(out io.Writer, format outputFormat, action, baseURL string, t tickets.Ticket) error {
	return ticketoutput.PrintTicket(out, string(format), action, baseURL, t)
}

func printArchive(out io.Writer, format outputFormat, result tickets.ArchiveResult) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(result)
	}
	message := "No Paseo workspace is linked."
	switch result.WorkspaceArchive.Status {
	case "archived":
		message = "The linked Paseo workspace and its owned sessions were archived."
	case "not_active":
		message = "The linked Paseo workspace is already archived or was not found. The ticket is archived."
	case "unavailable":
		message = result.WorkspaceArchive.Error
	}
	if dir := result.WorkspaceArchive.DirectoryLeftBehind; dir != "" {
		message += fmt.Sprintf("\n\nPaseo kept the directory %s (%s). It is not removed; commit or discard its changes and remove it yourself.", dir, result.WorkspaceArchive.DirectoryLeftBehindReason)
	}
	return printMarkdown(out, map[string]any{"kind": "ticket", "action": "archive", "id": result.Ticket.ID, "stage": result.Ticket.Stage, "archived_at": result.Ticket.ArchivedAt, "changed": result.Changed, "workspace_archive": result.WorkspaceArchive}, fmt.Sprintf("# Ticket %d archived\n\nThe ticket is hidden from the default board; its history remains available.\n\n%s\n", result.Ticket.ID, message))
}

func writeVerificationChecks(text *strings.Builder, result tickets.VerificationResult) {
	if result.Error != "" {
		fmt.Fprintf(text, "\n%s\n", result.Error)
	}
	for _, gate := range result.Gates {
		fmt.Fprintf(text, "\n### Gate %s: %s\n\nApproval: %s\n", gate.Name, gate.Status, gate.ID)
		if gate.Status == "pending" {
			text.WriteString("\nWaiting for human approval.\n")
		}
	}

	for _, check := range result.Checks {
		fmt.Fprintf(text, "\n### Check %s: %s\n\nCommand: `%s`\n\nDirectory: `%s`\n", check.Name, check.Status, check.Command, check.Directory)
		if check.ExitCode != nil {
			fmt.Fprintf(text, "\nExit code: %d\n", *check.ExitCode)
		}
		if check.Error != "" {
			fmt.Fprintf(text, "\n%s\n", check.Error)
		}
		for _, stream := range []struct {
			name, content string
			truncated     bool
		}{{"stdout", check.Stdout, check.StdoutTruncated}, {"stderr", check.Stderr, check.StderrTruncated}} {
			fence := "```"
			for strings.Contains(stream.content, fence) {
				fence += "`"
			}
			fmt.Fprintf(text, "\n#### %s\n\n%stext\n%s", stream.name, fence, stream.content)
			if !strings.HasSuffix(stream.content, "\n") {
				text.WriteByte('\n')
			}
			fmt.Fprintf(text, "%s\n", fence)
			if stream.truncated {
				text.WriteString("\nEarlier output was dropped; the last 32 KiB are kept.\n")
			}
		}
	}
}

func printVerificationFailure(out io.Writer, format outputFormat, result tickets.VerificationResult) error {
	if format == "json" {
		next := ""
		if result.Status == "waiting_for_review" || result.Status == "waiting_for_pull_request" {
			next = "yield"
		}
		return json.NewEncoder(out).Encode(struct {
			Error        string                     `json:"error"`
			NextAction   string                     `json:"next_action,omitempty"`
			Verification tickets.VerificationResult `json:"verification"`
		}{(&tickets.VerificationFailure{Result: result}).Error(), next, result})
	}
	var body strings.Builder
	if result.Status == "waiting_for_review" {
		fmt.Fprintf(&body, "# Ticket %d: waiting for review\n\nThe ticket remains in %s while the reviewer works.\n", result.TicketID, result.From)
		if r := result.Review; r != nil {
			fmt.Fprintf(&body, "\nReview %s: **%s**, round %d of %d, turn: %s. Reviewing commit %s.\n", r.Reviewer, r.Status, r.Round, r.MaxRounds, strings.ReplaceAll(r.Turn, "_", " "), r.HeadCommit)
		}
		if result.Error != "" {
			fmt.Fprintf(&body, "\n%s\n", result.Error)
		}
		body.WriteString("\nnext_action: yield. End your turn now.\n")
		return printMarkdown(out, map[string]any{"kind": "verification", "action": "transition", "id": result.TicketID, "attempt_id": result.ID, "stage": result.From, "requested_stage": result.To, "status": result.Status, "next_action": "yield"}, body.String())
	}
	if result.Status == "waiting_for_pull_request" {
		fmt.Fprintf(&body, "# Ticket %d: waiting for the pull request\n\nThe ticket remains in %s until a human merges the pull request.\n", result.TicketID, result.From)
		if p := result.PullRequest; p != nil {
			fmt.Fprintf(&body, "\nPR #%d (%s): **%s**, round %d of %d.\n", p.Number, p.URL, p.Status, p.Round, p.MaxRounds)
		}
		if result.Error != "" {
			fmt.Fprintf(&body, "\n%s\n", result.Error)
		}
		body.WriteString("\nnext_action: yield. End your turn now.\n")
		return printMarkdown(out, map[string]any{"kind": "verification", "action": "transition", "id": result.TicketID, "attempt_id": result.ID, "stage": result.From, "requested_stage": result.To, "status": result.Status, "next_action": "yield"}, body.String())
	}
	if result.Status == "waiting_for_human" {
		fmt.Fprintf(&body, "# Ticket %d: waiting for human approval\n\nThe ticket remains in %s. A human must accept the requested transition to %s.\n", result.TicketID, result.From, result.To)
	} else {
		fmt.Fprintf(&body, "# Ticket %d: transition blocked\n\nVerification failed for %s → %s. The ticket remains in %s.\n", result.TicketID, result.From, result.To, result.From)
	}
	writeVerificationChecks(&body, result)
	if result.Status == "waiting_for_human" {
		body.WriteString("\nEnd your turn and wait. Agency will send a wake-up message after human acceptance; then retry the transition.\n")
	} else {
		body.WriteString("\nFix the reported issue and retry the transition.\n")
	}
	return printMarkdown(out, map[string]any{"kind": "verification", "action": "transition", "id": result.TicketID, "attempt_id": result.ID, "stage": result.From, "requested_stage": result.To, "status": result.Status}, body.String())
}

func printApply(out io.Writer, format outputFormat, result tickets.ApplyResult) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(result)
	}
	status := "unchanged"
	if result.Changed {
		status = "applied"
	}
	return printMarkdown(out, map[string]any{
		"kind": "project", "action": "apply", "project": result.Project, "changed": result.Changed,
	}, fmt.Sprintf("# Project %s\n\nProject %s %s.\n", result.Project, result.Project, status))
}

func printProject(out io.Writer, format outputFormat, config workflow.Config) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(config)
	}
	var definition strings.Builder
	encoder := yaml.NewEncoder(&definition)
	encoder.SetIndent(2)
	if err := encoder.Encode(config); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	return printMarkdown(out, map[string]any{
		"kind": "project", "action": "show", "project": config.Metadata.Project,
	}, fmt.Sprintf("# Project %s\n\n## Workflow definition\n\n```yaml\n%s```\n", config.Metadata.Project, definition.String()))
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

func printDelete(out io.Writer, format outputFormat, id int64) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(struct {
			ID      int64 `json:"id"`
			Deleted bool  `json:"deleted"`
		}{id, true})
	}
	return printMarkdown(out, map[string]any{"kind": "ticket", "action": "delete", "id": id, "deleted": true}, fmt.Sprintf("# Ticket %d\n\nDeleted ticket %d.\n", id, id))
}
