package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"awf/internal/tickets"
	"awf/internal/workflow"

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
		if !hasValue && !(ok && boolean.IsBoolFlag()) {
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
	if action == "claim" && t.Agent == nil {
		return fmt.Errorf("server did not return a ticket agent association")
	}
	if caller := os.Getenv("PASEO_AGENT_ID"); caller != "" && t.Agent != nil && t.Agent.AgentID != caller && action != "claim" {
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
	if t.Verification != nil {
		fmt.Fprintf(&text, "\n## Last transition verification\n\n%s → %s: **%s** (attempt %s).\n", t.Verification.From, t.Verification.To, t.Verification.Status, t.Verification.ID)
		writeVerificationChecks(&text, *t.Verification)
	}
	if action == "instructions" && t.ArchivedAt == nil && t.NextAction != "yield" {
		text.WriteString("\n## Claim this ticket\n\n")
		text.WriteString("Before starting work, register your Paseo agent so the board can open this conversation. If the claim conflicts with another agent, stop and report the conflict; do not hand off the ticket yourself.\n")
		fmt.Fprintf(&text, "\n```sh\nawf ticket claim%s %d\n```\n", serverArgument(baseURL), t.ID)
		text.WriteString("\n## Working with awf\n\n")
		text.WriteString("1. Read the ticket title, description, and current stage instructions.\n")
		if t.Project != "" {
			text.WriteString("2. Complete the work requested by the current stage instructions.\n")
			text.WriteString("3. When the stage work is complete, run a transition command from Next steps below. If several are listed, choose the one appropriate for the work.\n")
			text.WriteString("4. Read the transition response. If next_action is yield or an agent handoff is reported, end your turn: AWF activates the next agent. Otherwise follow the new stage instructions. Repeat until a terminal stage says no next transition is required. If already in a terminal stage, stop and report completion.\n")
			text.WriteString("5. A transition may run server-side checks. Pause repository writes while it runs. For command failures, use stdout and stderr to fix the issue and retry. If status is waiting_for_human, end your turn and wait for AWF's wake-up message. Do not accept a human gate yourself, poll for approval, or change repository files while waiting. On wake-up, read the ticket, verify it is still assigned to you, and retry the requested transition. Do not assume a transition succeeded.\n")
		} else {
			text.WriteString("2. This ticket needs a project workflow before stage-based work can begin. Report this to the requester.\n")
		}
		fmt.Fprintf(&text, "\nTo refresh the ticket and its current instructions, execute:\n\n```sh\nawf ticket show%s %d\n```\n", serverArgument(baseURL), t.ID)
	}
	if t.ArchivedAt != nil {
		text.WriteString("\n## Next steps\n\nThis ticket is archived. No further work is required.\n")
	} else if t.NextAction == "yield" {
		text.WriteString("\n## Agent handoff\n\nYour turn is complete. End your turn now; do not perform the destination stage or change repository files. AWF will create or resume the assigned agent and send its instructions. No idle acknowledgement is needed.\n")
		if t.Handoff != nil {
			fmt.Fprintf(&text, "\n%s → %s · stage %s · **%s** (handoff %s).\n", t.Handoff.FromAgent, t.Handoff.ToAgent, t.Handoff.Stage, t.Handoff.Status, t.Handoff.ID)
			if t.Handoff.Error != "" {
				fmt.Fprintf(&text, "\n%s\n", t.Handoff.Error)
			}
		}
	} else if t.Project == "" {
		text.WriteString("\n## Next steps\n\nThis ticket has no project workflow. Stage transitions are unavailable.\n")
	} else {
		if t.Prompt != "" {
			text.WriteString("\n## Stage instructions\n\n")
			text.WriteString(t.Prompt)
			if !strings.HasSuffix(t.Prompt, "\n") {
				text.WriteByte('\n')
			}
		}
		text.WriteString("\n## Next steps\n\n")
		if t.Stage == "backlog" && t.Agent == nil && action != "instructions" && action != "claim" {
			fmt.Fprintf(&text, "Dispatch an agent to start this ticket:\n\n```sh\nawf ticket dispatch%s %d\n```\n", serverArgument(baseURL), t.ID)
		} else if t.Terminal {
			text.WriteString("This is a terminal stage. No next transition is required.\n")
		} else if len(t.NextStages) > 0 {
			if len(t.NextStages) == 1 {
				text.WriteString("When the stage work is complete, execute:\n")
			} else {
				text.WriteString("When the stage work is complete, choose a next stage and execute its command:\n")
			}
			for _, stage := range t.NextStages {
				text.WriteString("\n```sh\n")
				fmt.Fprintf(&text, "awf ticket transition --to %s", stage)
				text.WriteString(serverArgument(baseURL))
				fmt.Fprintf(&text, " %d\n```\n", t.ID)
			}
		} else {
			text.WriteString("No other stage is defined in this workflow.\n")
		}
	}
	metadata := map[string]any{
		"kind": "ticket", "action": action, "id": t.ID, "title": t.Title,
		"created_at": t.CreatedAt, "updated_at": t.UpdatedAt,
	}
	if t.Agent != nil {
		metadata["agent"] = t.Agent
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
				text.WriteString("\nOutput truncated after 32 KiB.\n")
			}
		}
	}
}

func printVerificationFailure(out io.Writer, format outputFormat, result tickets.VerificationResult) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(struct {
			Error        string                     `json:"error"`
			Verification tickets.VerificationResult `json:"verification"`
		}{(&tickets.VerificationFailure{Result: result}).Error(), result})
	}
	var body strings.Builder
	if result.Status == "waiting_for_human" {
		fmt.Fprintf(&body, "# Ticket %d: waiting for human approval\n\nThe ticket remains in %s. A human must accept the requested transition to %s.\n", result.TicketID, result.From, result.To)
	} else {
		fmt.Fprintf(&body, "# Ticket %d: transition blocked\n\nVerification failed for %s → %s. The ticket remains in %s.\n", result.TicketID, result.From, result.To, result.From)
	}
	writeVerificationChecks(&body, result)
	if result.Status == "waiting_for_human" {
		body.WriteString("\nEnd your turn and wait. AWF will send a wake-up message after human acceptance; then retry the transition.\n")
	} else {
		body.WriteString("\nFix the reported issue and retry the transition.\n")
	}
	return printMarkdown(out, map[string]any{"kind": "verification", "action": "transition", "id": result.TicketID, "attempt_id": result.ID, "stage": result.From, "requested_stage": result.To, "status": result.Status}, body.String())
}

func serverArgument(baseURL string) string {
	if baseURL == "http://127.0.0.1:8080" {
		return ""
	}
	return " --server '" + strings.ReplaceAll(baseURL, "'", "'\"'\"'") + "'"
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
