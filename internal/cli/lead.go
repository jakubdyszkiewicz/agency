package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/auth"
	"agency/internal/server"
)

// tokenProject is the project of a project lead's token, used as the default
// of --project. See auth.Peek.
func tokenProject() string {
	claims, ok := auth.Peek(os.Getenv("AGENCY_TOKEN"))
	if !ok || claims.Role != "project_lead" {
		return ""
	}
	subject, err := auth.ParseSubject(claims.Subject)
	if err != nil || len(subject) != 4 {
		return ""
	}
	return subject[1]
}

// finishCall decodes an API response of a generated client call.
func finishCall(resp *http.Response, err error, status int, out any) error {
	if err != nil {
		return fmt.Errorf("contact agency server: %w", err)
	}
	defer resp.Body.Close()
	return decodeAPIResponse(resp, status, out)
}

func projectLeadCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "start" && args[0] != "stop" && args[0] != "show") {
		return errors.New("expected project lead start, stop or show; run agency --help")
	}
	action := args[0]
	fs := flags("project lead "+action, stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	replace := false
	if action == "start" {
		fs.BoolVar(&replace, "replace", false, "end the current lead session and start a new one")
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: agency project lead %s [--server URL] PROJECT", action)
	}
	project := fs.Arg(0)
	// The CLI waits as long as the server may take to answer.
	timeout := server.WriteBudget("StopLead")
	if action == "start" {
		timeout = server.WriteBudget("StartLead")
	}
	c, err := newAPI(*base, timeout)
	if err != nil {
		return err
	}
	switch action {
	case "start":
		var receipt api.LeadReceipt
		resp, err := c.StartLead(ctx, project, api.StartLead{ServerUrl: *base, Replace: apimapping.Opt(replace)})
		if err := finishCall(resp, err, http.StatusOK, &receipt); err != nil {
			return err
		}
		if *format == "json" {
			return json.NewEncoder(out).Encode(receipt)
		}
		return printMarkdown(out, map[string]any{"kind": "lead", "action": "start", "project": project, "session_id": receipt.SessionId, "status": receipt.Status, "agent_id": receipt.AgentId, "workspace": receipt.Workspace},
			fmt.Sprintf("# Project %s lead started\n\nStarted the lead in the project's main directory %s and sent its Agency instructions. Talk to it in its Paseo thread to groom features.\n", project, receipt.Workspace.Directory))
	case "stop":
		var session api.LeadSession
		resp, err := c.StopLead(ctx, project)
		if err := finishCall(resp, err, http.StatusOK, &session); err != nil {
			return err
		}
		if *format == "json" {
			return json.NewEncoder(out).Encode(session)
		}
		return printMarkdown(out, map[string]any{"kind": "lead", "action": "stop", "project": project, "session_id": session.Id, "status": session.Status},
			fmt.Sprintf("# Project %s lead stopped\n\nThe lead session ended and its credential no longer works. Its unanswered questions went to the admin; the old thread stays readable in Paseo. The workspace is the project's main directory and was not archived.\n", project))
	}
	var state api.LeadState
	resp, err := c.GetLead(ctx, project)
	if err := finishCall(resp, err, http.StatusOK, &state); err != nil {
		return err
	}
	if *format == "json" {
		return json.NewEncoder(out).Encode(state)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Project %s lead\n\n", project)
	switch s := state.Session; {
	case s != nil:
		fmt.Fprintf(&b, "Session %s: **%s**, agent %s (%s), started by %s at %s.\n", s.Id, s.Status, s.AgentName, s.AgentId, s.StartedBy, s.CreatedAt.Format(time.RFC3339))
	case state.Configured:
		fmt.Fprintf(&b, "No lead is running. Start it with `agency project lead start %s`. Until then, workers' questions go to the admin.\n", project)
	default:
		b.WriteString("This project has no lead: its configuration has no `spec.lead`. Workers' questions go to the admin.\n")
	}
	if o := state.AgentState; o != nil {
		fmt.Fprintf(&b, "\nObserved: %s since %s.", o.State, o.Since.Format(time.RFC3339))
		if o.PendingPermissions != nil && len(*o.PendingPermissions) > 0 {
			fmt.Fprintf(&b, " Waiting for permission to use %s.", strings.Join(*o.PendingPermissions, ", "))
		}
		b.WriteByte('\n')
	}
	if state.Recent != nil {
		b.WriteString("\nEarlier sessions:\n\n")
		for _, s := range *state.Recent {
			fmt.Fprintf(&b, "- %s: %s", s.Id, s.Status)
			if s.EndedAt != nil {
				fmt.Fprintf(&b, ", ended %s", s.EndedAt.Format(time.RFC3339))
			}
			b.WriteByte('\n')
		}
	}
	return printMarkdown(out, map[string]any{"kind": "lead", "action": "show", "project": project, "configured": state.Configured, "running": state.Session != nil}, b.String())
}
