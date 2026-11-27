package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"agency/internal/api"
	"agency/internal/apimapping"
	"agency/internal/ticketoutput"
	"agency/internal/tracing"
)

const traceUsage = "usage: agency ticket trace [--since TIME] [--errors] [--all] [--server URL] [-o json] ID"

// traceCommand prints the trace of everything Agency did for a ticket.
func traceCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	fs := flags("ticket trace", stderr)
	base, format := serverFlag(fs), outputFlag(fs)
	since := fs.String("since", "", "only spans running at or after this RFC 3339 time or duration such as 2h or 7d")
	errorsOnly := fs.Bool("errors", false, "show only spans with status error and their ancestors")
	all := fs.Bool("all", false, "print every repetitive GitHub poll instead of folding them")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New(traceUsage)
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return errors.New(traceUsage)
	}
	var sinceTime *time.Time
	if *since != "" {
		t, err := parseSince(*since, time.Now())
		if err != nil {
			return err
		}
		sinceTime = &t
	}
	c, err := newAPI(*base, 30*time.Second)
	if err != nil {
		return err
	}
	fetch := func(params api.GetTicketTraceParams) ([]api.TraceSpan, error) {
		var spans []api.TraceSpan
		limit := 5000
		params.Limit = &limit
		for {
			resp, err := c.GetTicketTrace(ctx, fs.Arg(0), &params)
			var page api.TicketTrace
			if err := finishCall(resp, err, http.StatusOK, &page); err != nil {
				return nil, err
			}
			spans = append(spans, page.Spans...)
			if page.NextPageToken == nil || *page.NextPageToken == "" {
				return spans, nil
			}
			params.PageToken = page.NextPageToken
		}
	}
	spans, err := fetch(api.GetTicketTraceParams{Since: sinceTime})
	if err != nil {
		return err
	}
	// A since window can exclude the ancestors of an error span; fetch the whole
	// trace of each such span once, without since.
	if *errorsOnly && sinceTime != nil {
		have := map[string]bool{}
		for _, s := range spans {
			have[s.SpanId] = true
		}
		fetched := map[string]bool{}
		for _, s := range spans {
			if s.Status != api.TraceSpanStatus("error") || s.ParentSpanId == nil || have[*s.ParentSpanId] || fetched[s.TraceId] {
				continue
			}
			fetched[s.TraceId] = true
			trace := s.TraceId
			more, err := fetch(api.GetTicketTraceParams{TraceId: &trace})
			if err != nil {
				return err
			}
			for _, m := range more {
				if !have[m.SpanId] {
					have[m.SpanId] = true
					spans = append(spans, m)
				}
			}
		}
	}
	if *format == "json" {
		if spans == nil {
			spans = []api.TraceSpan{}
		}
		return json.NewEncoder(out).Encode(api.TicketTrace{TicketId: id, Spans: spans})
	}
	list := make([]tracing.Span, 0, len(spans))
	for _, s := range spans {
		list = append(list, apimapping.FromTraceSpan(s))
	}
	return ticketoutput.PrintTrace(out, id, list, ticketoutput.TraceOptions{Errors: *errorsOnly, All: *all, Now: time.Now()})
}
