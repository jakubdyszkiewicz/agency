package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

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
	if format == "json" {
		return json.NewEncoder(out).Encode(t)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "# Ticket %d\n\n", t.ID)
	switch action {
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
	if t.Project == "" {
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
		if t.Terminal {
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
				if baseURL != "http://127.0.0.1:8080" {
					fmt.Fprintf(&text, " --server '%s'", strings.ReplaceAll(baseURL, "'", "'\"'\"'"))
				}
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
	return printMarkdown(out, metadata, text.String())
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
	var frontmatter strings.Builder
	encoder := yaml.NewEncoder(&frontmatter)
	encoder.SetIndent(2)
	if err := encoder.Encode(metadata); err != nil {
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
