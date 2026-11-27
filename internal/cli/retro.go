package cli

import (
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
	"agency/internal/ticketoutput"
	"agency/internal/tickets"
)

const retroUsage = "usage: agency ticket retro submit (-m TEXT | --file FILE) [--server URL] ID"

// retroBody returns the retro text from exactly one of -m and --file.
func retroBody(message, file string, hasMessage, hasFile bool, stdin io.Reader) (string, error) {
	if hasMessage == hasFile {
		return "", errors.New(retroUsage + "\nuse exactly one of -m and --file")
	}
	body := message
	if hasFile {
		var data []byte
		var err error
		if file == "-" {
			data, err = io.ReadAll(io.LimitReader(stdin, tickets.MaxRetroText*4+1))
		} else {
			data, err = os.ReadFile(file)
		}
		if err != nil {
			return "", err
		}
		body = string(data)
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return "", errors.New(retroUsage + "\nthe retro is empty")
	}
	if len(body) > tickets.MaxRetroText {
		return "", fmt.Errorf("retro exceeds %d bytes", tickets.MaxRetroText)
	}
	return body, nil
}

func retroAuthor(r api.TicketRetro) string {
	if r.AgentName != nil && *r.AgentName != "" {
		return "the " + *r.AgentName + " agent"
	}
	return "admin " + strings.TrimPrefix(r.Author, "admin/")
}

func retroCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "submit" && args[0] != "list" && args[0] != "request") {
		return errors.New("expected ticket retro submit, list or request; run agency --help")
	}
	action := args[0]
	fs := flags("ticket retro "+action, stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	var message, file string
	if action == "submit" {
		fs.StringVar(&message, "m", "", "the retro text")
		fs.StringVar(&file, "file", "", "read the retro from `FILE` (- for standard input)")
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		if action == "submit" {
			return errors.New(retroUsage)
		}
		return errors.New("usage: agency ticket retro " + action + " [--server URL] ID")
	}
	id, err := ticketArg(fs.Arg(0))
	if err != nil {
		return err
	}
	var body string
	if action == "submit" {
		set := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
		if body, err = retroBody(message, file, set["m"], set["file"], os.Stdin); err != nil {
			return err
		}
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	if action == "submit" {
		var r api.TicketRetro
		resp, err := c.SubmitRetro(ctx, id, api.RetroText{Body: body})
		if err := finishCall(resp, err, http.StatusCreated, &r); err != nil {
			return err
		}
		if *format == "json" {
			return json.NewEncoder(out).Encode(r)
		}
		return printMarkdown(out, map[string]any{"kind": "retro", "action": "submit", "ticket_id": r.TicketId, "retro": r.Label, "stage": r.Stage},
			fmt.Sprintf("# Ticket %d: retro %s recorded\n\nStage %s, by %s. Thank you; the admin and project lead can read it.\n", r.TicketId, r.Label, r.Stage, retroAuthor(r)))
	}
	if action == "request" {
		var requests []api.RetroRequest
		resp, err := c.RequestRetros(ctx, id)
		if err := finishCall(resp, err, http.StatusOK, &requests); err != nil {
			return err
		}
		if requests == nil {
			requests = []api.RetroRequest{}
		}
		if *format == "json" {
			return json.NewEncoder(out).Encode(requests)
		}
		text := fmt.Sprintf("# Ticket %s: retro requests\n\n", id)
		if len(requests) == 0 {
			text += "No stage agent session worked on this ticket, so there is nobody to ask.\n"
		} else {
			mapped := make([]tickets.RetroRequest, len(requests))
			for i, r := range requests {
				mapped[i] = tickets.RetroRequest{AgentName: r.AgentName, Status: string(r.Status), Attempts: r.Attempts, Retros: r.Retros}
				if r.Error != nil {
					mapped[i].Error = *r.Error
				}
			}
			n, _ := strconv.ParseInt(id, 10, 64)
			text += ticketoutput.RetroRequestLines(n, mapped)
		}
		return printMarkdown(out, map[string]any{"kind": "retro_request_list", "ticket_id": id, "count": len(requests)}, text)
	}
	var list []api.TicketRetro
	resp, err := c.ListRetros(ctx, id)
	if err := finishCall(resp, err, http.StatusOK, &list); err != nil {
		return err
	}
	if list == nil {
		list = []api.TicketRetro{}
	}
	if *format == "json" {
		return json.NewEncoder(out).Encode(list)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Ticket %s: retros\n\n%d retros.\n\n", id, len(list))
	for _, r := range list {
		fmt.Fprintf(&b, "## %s · stage %s · %s · %s\n\n%s\n\n", r.Label, r.Stage, retroAuthor(r), r.CreatedAt.UTC().Format(time.RFC3339), quoteBlock(r.Body))
	}
	return printMarkdown(out, map[string]any{"kind": "retro_list", "ticket_id": id, "count": len(list)}, b.String())
}

// parseSince reads --since: an RFC 3339 time, or a positive duration before
// now, as a Go duration or whole days.
func parseSince(value string, now time.Time) (time.Time, error) {
	bad := errors.New("--since must be an RFC 3339 time or a duration such as 24h or 7d")
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t.UTC(), nil
	}
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 || n > 36500 {
			return time.Time{}, bad
		}
		return now.Add(-time.Duration(n) * 24 * time.Hour).UTC(), nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return time.Time{}, bad
	}
	return now.Add(-d).UTC(), nil
}

func projectRetroCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	const usage = "usage: agency project retro list [--since TIME] [--server URL] [-o json] [PROJECT]"
	if len(args) == 0 || args[0] != "list" {
		return errors.New("expected project retro list; run agency --help")
	}
	fs := flags("project retro list", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	var sinceText string
	fs.StringVar(&sinceText, "since", "", "only retros recorded at or after this RFC 3339 time or this long ago (36h, 7d)")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	project := tokenProject()
	if fs.NArg() == 1 {
		project = fs.Arg(0)
	}
	if fs.NArg() > 1 || project == "" {
		return errors.New(usage)
	}
	params := &api.ListProjectRetrosParams{}
	var since *time.Time
	if sinceText != "" {
		t, err := parseSince(sinceText, time.Now())
		if err != nil {
			return err
		}
		since = &t
		params.Since = since
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	var list []api.ProjectRetro
	resp, err := c.ListProjectRetros(ctx, project, params)
	if err := finishCall(resp, err, http.StatusOK, &list); err != nil {
		return err
	}
	if list == nil {
		list = []api.ProjectRetro{}
	}
	if *format == "json" {
		return json.NewEncoder(out).Encode(list)
	}
	sinceSuffix := ""
	meta := map[string]any{"kind": "project_retro_list", "project": project, "count": len(list)}
	if since != nil {
		sinceSuffix = " since " + since.Format(time.RFC3339Nano)
		meta["since"] = since.Format(time.RFC3339Nano)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Project %s: retros\n\n", project)
	if len(list) == 0 {
		fmt.Fprintf(&b, "No retros recorded%s.\n", sinceSuffix)
		return printMarkdown(out, meta, b.String())
	}
	var order []int64
	groups := map[int64][]api.ProjectRetro{}
	for _, r := range list {
		if _, ok := groups[r.TicketId]; !ok {
			order = append(order, r.TicketId)
		}
		groups[r.TicketId] = append(groups[r.TicketId], r)
	}
	plural := func(n int, noun string) string {
		if n == 1 {
			return "1 " + noun
		}
		return fmt.Sprintf("%d %ss", n, noun)
	}
	fmt.Fprintf(&b, "%s on %s%s.\n\n", plural(len(list), "retro"), plural(len(order), "ticket"), sinceSuffix)
	for _, id := range order {
		g := groups[id]
		archived := ""
		if g[0].TicketArchived {
			archived = " (archived)"
		}
		fmt.Fprintf(&b, "## Ticket %d: %s%s\n\n", id, g[0].TicketTitle, archived)
		for _, r := range g {
			author := "admin " + strings.TrimPrefix(r.Author, "admin/")
			if r.AgentName != nil && *r.AgentName != "" {
				author = "the " + *r.AgentName + " agent"
			}
			fmt.Fprintf(&b, "### %s · stage %s · %s · %s\n\n%s\n\n", r.Label, r.Stage, author, r.CreatedAt.UTC().Format(time.RFC3339), quoteBlock(r.Body))
		}
	}
	return printMarkdown(out, meta, b.String())
}
