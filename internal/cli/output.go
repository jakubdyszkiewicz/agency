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
	if value != "text" && value != "json" {
		return fmt.Errorf("output must be text or json")
	}
	*f = outputFormat(value)
	return nil
}

func outputFlag(fs *flag.FlagSet) *outputFormat {
	f := outputFormat("text")
	fs.Var(&f, "o", "output format: text or json")
	fs.Var(&f, "output", "output format: text or json")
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
		fmt.Fprintf(&text, "Ticket %d\n", t.ID)
	}
	fmt.Fprintf(&text, "Title: %s\n", t.Title)
	if t.Description != "" {
		fmt.Fprintf(&text, "Description: %s\n", t.Description)
	}
	if t.Project == "" {
		text.WriteString("\nThis ticket has no project workflow. Stage transitions are unavailable.\n")
	} else {
		fmt.Fprintf(&text, "Project: %s\nWorkflow: %s\nStage: %s\n", t.Project, t.Workflow, t.Stage)
		if t.Prompt != "" {
			text.WriteString("\nFollow these instructions for this stage:\n\n")
			text.WriteString(t.Prompt)
			if !strings.HasSuffix(t.Prompt, "\n") {
				text.WriteByte('\n')
			}
		}
		if t.Terminal {
			text.WriteString("\nThis is a terminal stage. No next transition is required.\n")
		} else if len(t.NextStages) > 0 {
			if len(t.NextStages) == 1 {
				text.WriteString("\nWhen the stage work is complete, execute:\n")
			} else {
				text.WriteString("\nWhen the stage work is complete, choose a next stage and execute its command:\n")
			}
			for _, stage := range t.NextStages {
				fmt.Fprintf(&text, "awf ticket transition --to %s", stage)
				if baseURL != "http://127.0.0.1:8080" {
					fmt.Fprintf(&text, " --server '%s'", strings.ReplaceAll(baseURL, "'", "'\"'\"'"))
				}
				fmt.Fprintf(&text, " %d\n", t.ID)
			}
		} else {
			text.WriteString("\nNo other stage is defined in this workflow.\n")
		}
	}
	_, err := io.WriteString(out, text.String())
	return err
}

func printApply(out io.Writer, format outputFormat, result tickets.ApplyResult) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(result)
	}
	status := "unchanged"
	if result.Changed {
		status = "applied"
	}
	_, err := fmt.Fprintf(out, "Project %s %s.\n", result.Project, status)
	return err
}

func printProject(out io.Writer, format outputFormat, config workflow.Config) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(config)
	}
	encoder := yaml.NewEncoder(out)
	encoder.SetIndent(2)
	defer encoder.Close()
	return encoder.Encode(config)
}
