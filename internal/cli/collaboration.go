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
	"sort"
	"strconv"
	"strings"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/tickets"
)

func ticketArg(value string) (string, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return "", errors.New("ticket ID must be a positive integer")
	}
	return strconv.FormatInt(n, 10), nil
}

func oneLine(text string, limit int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if r := []rune(line); len(r) > limit {
		line = string(r[:limit-1]) + "…"
	}
	return strings.ReplaceAll(line, "|", "\\|")
}

// listTickets prints the board as a table, filtered by the flags.
func listTickets(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket list", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	project := fs.String("project", "", "only tickets of this project (defaults to the lead's project)")
	workflowName := fs.String("workflow", "", "only tickets of this workflow")
	status := fs.String("status", "", "only tickets with this status, such as working or awaiting_input")
	archived := fs.Bool("archived", false, "include archived tickets")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: agency ticket list [--project P] [--workflow W] [--status S] [--archived] [--server URL]")
	}
	if *project == "" {
		*project = tokenProject()
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	var board api.Board
	resp, err := c.GetBoard(ctx, &api.GetBoardParams{IncludeArchived: apimapping.Opt(*archived)})
	if err := finishCall(resp, err, http.StatusOK, &board); err != nil {
		return err
	}
	var kept []api.Ticket
	if board.Tickets != nil {
		for _, t := range *board.Tickets {
			if (*project == "" || (t.Project != nil && *t.Project == *project)) && (*workflowName == "" || (t.Workflow != nil && *t.Workflow == *workflowName)) && (*status == "" || string(t.Status) == *status) {
				kept = append(kept, t)
			}
		}
	}
	if kept == nil {
		kept = []api.Ticket{}
	}
	board.Tickets = &kept
	if *format == "json" {
		return json.NewEncoder(out).Encode(board)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Tickets\n\n%d tickets.\n", len(kept))
	if len(kept) > 0 {
		b.WriteString("\n| ID | Title | Project | Workflow | Stage | Status | Agent |\n| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, t := range kept {
			agent := ""
			if t.Agent != nil && t.Agent.Name != nil {
				agent = *t.Agent.Name
			}
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s | %s |\n", t.Id, oneLine(t.Title, 80), deref(t.Project), deref(t.Workflow), deref(t.Stage), t.Status, agent)
		}
	}
	return printMarkdown(out, map[string]any{"kind": "ticket_list", "count": len(kept)}, b.String())
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func editTicket(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket edit", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	title := fs.String("title", "", "new title")
	description := fs.String("description", "", "new description")
	file := fs.String("description-file", "", "read the new description from a file")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if fs.NArg() != 1 || (!set["title"] && !set["description"] && !set["description-file"]) || (set["description"] && set["description-file"]) {
		return errors.New("usage: agency ticket edit [--title T] [--description D | --description-file F] [--server URL] ID")
	}
	id, err := ticketArg(fs.Arg(0))
	if err != nil {
		return err
	}
	body := api.EditTicket{}
	if set["title"] {
		body.Title = title
	}
	if set["description"] {
		body.Description = description
	}
	if set["description-file"] {
		data, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		text := string(data)
		body.Description = &text
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	var result tickets.Ticket
	resp, err := c.EditTicket(ctx, id, body)
	if err := finishCall(resp, err, http.StatusOK, &result); err != nil {
		return err
	}
	return printTicket(out, *format, "show", *base, result)
}

func questionCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected ticket question ask, list, show, answer or escalate; run agency --help")
	}
	action := args[0]
	if action != "ask" && action != "list" && action != "show" && action != "answer" && action != "escalate" {
		return fmt.Errorf("unknown question command %q", action)
	}
	fs := flags("ticket question "+action, stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	var message, project, status string
	switch action {
	case "ask":
		fs.StringVar(&message, "m", "", "your question (required)")
	case "answer":
		fs.StringVar(&message, "m", "", "the answer (required)")
	case "escalate":
		fs.StringVar(&message, "m", "", "why the admin must decide (required)")
	case "list":
		fs.StringVar(&status, "status", "", "only questions with this status: open or escalated")
		fs.StringVar(&project, "project", "", "only questions of this project (defaults to the lead's project)")
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	if action == "list" {
		if fs.NArg() != 0 {
			return errors.New("usage: agency ticket question list [--status open|escalated] [--project P] [--server URL]")
		}
		if project == "" {
			project = tokenProject()
		}
		var list []api.TicketQuestion
		resp, err := c.ListQuestions(ctx, &api.ListQuestionsParams{Project: apimapping.Opt(project), Status: apimapping.Opt(status)})
		if err := finishCall(resp, err, http.StatusOK, &list); err != nil {
			return err
		}
		return printQuestions(out, *format, list, true)
	}
	usage := map[string]string{"ask": "agency ticket question ask -m MESSAGE [--server URL] ID", "show": "agency ticket question show [--server URL] ID [Q1]",
		"answer": "agency ticket question answer -m MESSAGE [--server URL] ID Q1", "escalate": "agency ticket question escalate -m MESSAGE [--server URL] ID Q1"}[action]
	max := 2
	if action == "ask" {
		max = 1
	}
	if fs.NArg() < 1 || fs.NArg() > max || (action != "show" && fs.NArg() != max) || (action != "show" && strings.TrimSpace(message) == "") {
		return errors.New("usage: " + usage)
	}
	id, err := ticketArg(fs.Arg(0))
	if err != nil {
		return err
	}
	switch action {
	case "ask":
		var q api.TicketQuestion
		resp, err := c.AskQuestion(ctx, id, api.QuestionText{Body: message})
		if err := finishCall(resp, err, http.StatusCreated, &q); err != nil {
			return err
		}
		return printQuestionAction(out, *format, "ask", q, "End your turn now. Agency delivers the question and wakes you with the answer; do not poll, transition the ticket or change repository files while you wait.")
	case "show":
		var list []api.TicketQuestion
		resp, err := c.ListTicketQuestions(ctx, id)
		if err := finishCall(resp, err, http.StatusOK, &list); err != nil {
			return err
		}
		if fs.NArg() == 2 {
			n, err := tickets.ParseQuestionNumber(fs.Arg(1))
			if err != nil {
				return err
			}
			var one []api.TicketQuestion
			for _, q := range list {
				if q.Number == n {
					one = append(one, q)
				}
			}
			if one == nil {
				return fmt.Errorf("ticket %s has no question %s", id, fs.Arg(1))
			}
			list = one
		}
		return printQuestions(out, *format, list, false)
	}
	number := strings.ToUpper(fs.Arg(1))
	if _, err := tickets.ParseQuestionNumber(number); err != nil {
		return err
	}
	var q api.TicketQuestion
	var resp *http.Response
	if action == "answer" {
		resp, err = c.AnswerQuestion(ctx, id, number, api.QuestionText{Body: message})
	} else {
		resp, err = c.EscalateQuestion(ctx, id, number, api.QuestionText{Body: message})
	}
	if err := finishCall(resp, err, http.StatusOK, &q); err != nil {
		return err
	}
	note := "Agency delivers the answer to the worker and wakes it."
	if action == "escalate" {
		note = "The admin sees the question and decides; the worker stays blocked until it is answered."
	}
	return printQuestionAction(out, *format, action, q, note)
}

func printQuestionAction(out io.Writer, format outputFormat, action string, q api.TicketQuestion, note string) error {
	yield := action == "ask"
	if format == "json" {
		result := struct {
			api.TicketQuestion
			NextAction string `json:"next_action,omitempty"`
		}{TicketQuestion: q}
		if yield {
			result.NextAction = "yield"
		}
		return json.NewEncoder(out).Encode(result)
	}
	metadata := map[string]any{"kind": "question", "action": action, "ticket_id": q.TicketId, "question": q.Label, "status": q.Status}
	if yield {
		metadata["next_action"] = "yield"
	}
	return printMarkdown(out, metadata, fmt.Sprintf("# Ticket %d: question %s %s\n\nStatus: **%s**. %s\n", q.TicketId, q.Label, map[string]string{"ask": "asked", "answer": "answered", "escalate": "escalated"}[action], q.Status, note))
}

func writeQuestion(b *strings.Builder, q api.TicketQuestion) {
	fmt.Fprintf(b, "## %s (stage %s): %s\n\nAsked by the %s agent.\n\n%s\n", q.Label, q.Stage, q.Status, q.AgentName, quoteBlock(q.Body))
	if q.Escalation != nil && *q.Escalation != "" {
		who := "Agency"
		if deref(q.EscalatedBy) != "" {
			who = *q.EscalatedBy
		}
		fmt.Fprintf(b, "\nEscalated by %s: %s\n", who, *q.Escalation)
	}
	if q.Answer != nil && *q.Answer != "" {
		fmt.Fprintf(b, "\nAnswered by %s:\n\n%s\n", deref(q.AnsweredBy), quoteBlock(*q.Answer))
	}
	if q.CancelReason != nil && *q.CancelReason != "" {
		fmt.Fprintf(b, "\nCanceled: %s\n", *q.CancelReason)
	}
	b.WriteByte('\n')
}

func quoteBlock(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

func printQuestions(out io.Writer, format outputFormat, list []api.TicketQuestion, table bool) error {
	if list == nil {
		list = []api.TicketQuestion{}
	}
	if format == "json" {
		return json.NewEncoder(out).Encode(list)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Questions\n\n%d questions.\n", len(list))
	if table && len(list) > 0 {
		b.WriteString("\n| Ticket | Question | Status | Asked by | Stage | Text |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, q := range list {
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n", q.TicketId, q.Label, q.Status, q.AgentName, q.Stage, oneLine(q.Body, 100))
		}
	} else {
		b.WriteByte('\n')
		for _, q := range list {
			writeQuestion(&b, q)
		}
	}
	return printMarkdown(out, map[string]any{"kind": "question_list", "count": len(list)}, b.String())
}

func messageCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "send" && args[0] != "list") {
		return errors.New("expected ticket message send or list; run agency --help")
	}
	action := args[0]
	fs := flags("ticket message "+action, stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	var message string
	interrupt := false
	if action == "send" {
		fs.StringVar(&message, "m", "", "the message (required)")
		fs.BoolVar(&interrupt, "interrupt", false, "steer into the worker's running turn (lead and admin only)")
	}
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 || (action == "send" && strings.TrimSpace(message) == "") {
		if action == "send" {
			return errors.New("usage: agency ticket message send [--interrupt] -m MESSAGE [--server URL] ID")
		}
		return errors.New("usage: agency ticket message list [--server URL] ID")
	}
	id, err := ticketArg(fs.Arg(0))
	if err != nil {
		return err
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	if action == "send" {
		var m api.TicketMessage
		resp, err := c.SendMessage(ctx, id, api.SendMessage{Body: message, Interrupt: apimapping.Opt(interrupt)})
		if err := finishCall(resp, err, http.StatusCreated, &m); err != nil {
			return err
		}
		if *format == "json" {
			return json.NewEncoder(out).Encode(m)
		}
		note := "Agency delivers it to the ticket's current agent."
		switch {
		case m.Status == api.Unrouted:
			note = "No project lead is running, so the message stays on the ticket for the admin."
		case m.Direction == api.ToLead:
			note = "Agency delivers it to the project lead when its current turn ends. Carry on with your work."
		}
		return printMarkdown(out, map[string]any{"kind": "message", "action": "send", "ticket_id": m.TicketId, "message": m.Label, "status": m.Status}, fmt.Sprintf("# Ticket %d: message %s sent\n\nStatus: **%s**. %s\n", m.TicketId, m.Label, m.Status, note))
	}
	var messages []api.TicketMessage
	var questions []api.TicketQuestion
	resp, err := c.ListTicketMessages(ctx, id)
	if err := finishCall(resp, err, http.StatusOK, &messages); err != nil {
		return err
	}
	resp, err = c.ListTicketQuestions(ctx, id)
	if err := finishCall(resp, err, http.StatusOK, &questions); err != nil {
		return err
	}
	if *format == "json" {
		if messages == nil {
			messages = []api.TicketMessage{}
		}
		if questions == nil {
			questions = []api.TicketQuestion{}
		}
		return json.NewEncoder(out).Encode(struct {
			Messages  []api.TicketMessage  `json:"messages"`
			Questions []api.TicketQuestion `json:"questions"`
		}{messages, questions})
	}
	// Questions and messages share one timeline.
	type entry struct {
		at   time.Time
		text string
	}
	var entries []entry
	for _, q := range questions {
		var b strings.Builder
		writeQuestion(&b, q)
		entries = append(entries, entry{q.CreatedAt, b.String()})
	}
	for _, m := range messages {
		var b strings.Builder
		fmt.Fprintf(&b, "## %s (stage %s): %s\n\n%s, from %s", m.Label, m.Stage, m.Status, strings.ReplaceAll(string(m.Direction), "_", " "), m.Sender)
		if m.Interrupt {
			b.WriteString(", interrupting")
		}
		fmt.Fprintf(&b, "\n\n%s\n", quoteBlock(m.Body))
		if m.CancelReason != nil && *m.CancelReason != "" {
			fmt.Fprintf(&b, "\nCanceled: %s\n", *m.CancelReason)
		}
		b.WriteByte('\n')
		entries = append(entries, entry{m.CreatedAt, b.String()})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].at.Before(entries[j].at) })
	var b strings.Builder
	fmt.Fprintf(&b, "# Ticket %s: questions and messages\n\n%d entries.\n\n", id, len(entries))
	for _, e := range entries {
		b.WriteString(e.text)
	}
	return printMarkdown(out, map[string]any{"kind": "message_list", "ticket_id": id, "count": len(entries)}, b.String())
}
