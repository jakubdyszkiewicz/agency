package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
)

type pullRequestClient struct {
	c        *api.Client
	ticketID string
}

func newPullRequestClient(base, id string) (*pullRequestClient, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return nil, errors.New("ticket ID must be a positive integer")
	}
	c, err := newAPI(base, 30*time.Second)
	if err != nil {
		return nil, err
	}
	return &pullRequestClient{c: c, ticketID: strconv.FormatInt(n, 10)}, nil
}

func (p *pullRequestClient) call(resp *http.Response, err error, status int, out any) error {
	if err != nil {
		return fmt.Errorf("contact agency server: %w", err)
	}
	defer resp.Body.Close()
	return decodeAPIResponse(resp, status, out)
}

// active finds the ticket's active pull request watch.
func (p *pullRequestClient) active(ctx context.Context) (tickets.PullRequestSummary, error) {
	var list []tickets.PullRequestSummary
	resp, err := p.c.ListPullRequests(ctx, p.ticketID)
	if err := p.call(resp, err, http.StatusOK, &list); err != nil {
		return tickets.PullRequestSummary{}, err
	}
	for i := len(list) - 1; i >= 0; i-- {
		switch list[i].Status {
		case tickets.PRWatching, tickets.PREscalated, tickets.PRClosed, tickets.PRFailed:
			return list[i], nil
		}
	}
	return tickets.PullRequestSummary{}, fmt.Errorf("ticket %s has no active pull request watch", p.ticketID)
}

func pullRequestCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected ticket pr escalate or resume; run agency --help")
	}
	switch args[0] {
	case "escalate":
		return pullRequestEscalate(ctx, args[1:], out, stderr)
	case "resume":
		return pullRequestResume(ctx, args[1:], out, stderr)
	}
	return fmt.Errorf("unknown pr command %q", args[0])
}

func pullRequestEscalate(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket pr escalate", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	message := fs.String("m", "", "what blocks you (required)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 || strings.TrimSpace(*message) == "" {
		return errors.New("usage: agency ticket pr escalate -m MESSAGE [--server URL] ID")
	}
	pc, err := newPullRequestClient(*base, fs.Arg(0))
	if err != nil {
		return err
	}
	watch, err := pc.active(ctx)
	if err != nil {
		return err
	}
	var result tickets.PullRequestSummary
	resp, err := pc.c.EscalatePullRequest(ctx, pc.ticketID, watch.ID, api.EscalatePullRequest{Message: *message})
	if err := pc.call(resp, err, http.StatusOK, &result); err != nil {
		return err
	}
	return printPullRequest(out, *format, "escalate", result, true)
}

func pullRequestResume(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket pr resume", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	rounds := fs.Int("rounds", 0, "extra rounds to grant (defaults to one when the rounds are used up)")
	message := fs.String("m", "", "message for the stage agent's wake-up")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *rounds < 0 {
		return errors.New("usage: agency ticket pr resume [--rounds N] [-m MESSAGE] [--server URL] ID")
	}
	pc, err := newPullRequestClient(*base, fs.Arg(0))
	if err != nil {
		return err
	}
	watch, err := pc.active(ctx)
	if err != nil {
		return err
	}
	var result tickets.PullRequestSummary
	body := api.ResumePullRequest{Rounds: apimapping.Opt(*rounds), Message: apimapping.Opt(*message)}
	resp, err := pc.c.ResumePullRequest(ctx, pc.ticketID, watch.ID, body)
	if err := pc.call(resp, err, http.StatusOK, &result); err != nil {
		return err
	}
	return printPullRequest(out, *format, "resume", result, false)
}

func printPullRequest(out io.Writer, format outputFormat, action string, p tickets.PullRequestSummary, yield bool) error {
	if format == "json" {
		result := struct {
			tickets.PullRequestSummary
			NextAction string `json:"next_action,omitempty"`
		}{PullRequestSummary: p}
		if yield {
			result.NextAction = "yield"
		}
		return json.NewEncoder(out).Encode(result)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Ticket %d: pull request #%d\n\n%s: **%s**, round %d of %d.\n", p.TicketID, p.Number, p.URL, p.Status, p.Round, p.MaxRounds)
	if p.Escalation != "" {
		fmt.Fprintf(&b, "\n%s\n", p.Escalation)
	}
	switch {
	case yield:
		b.WriteString("\nAn admin was asked to act. End your turn now; Agency wakes you if the admin resumes the PR.\n")
	case action == "resume":
		b.WriteString("\nAgency polls the PR and opens a round at the next poll that finds work. For a closed PR, the stage agent was asked to open a new one.\n")
	}
	metadata := map[string]any{"kind": "pull_request", "action": action, "id": p.TicketID, "pull_request_id": p.ID, "number": p.Number, "status": p.Status, "round": p.Round, "max_rounds": p.MaxRounds}
	if yield {
		metadata["next_action"] = "yield"
	}
	return printMarkdown(out, metadata, b.String())
}
