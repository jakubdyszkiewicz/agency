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

	"awf/internal/api"
	"awf/internal/ticketoutput"
	"awf/internal/tickets"
)

const retroUsage = "usage: awf ticket retro submit (-m TEXT | --file FILE) [--server URL] ID"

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
		return errors.New("expected ticket retro submit, list or request; run awf --help")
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
		return errors.New("usage: awf ticket retro " + action + " [--server URL] ID")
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
