package ticketoutput_test

import (
	"bytes"
	"strings"
	"testing"

	"awf/internal/ticketoutput"
	"awf/internal/tickets"
)

func TestShowPointsToRetros(t *testing.T) {
	show := func(count *int) string {
		var out bytes.Buffer
		tk := tickets.Ticket{ID: 10, Title: "t", Status: tickets.StatusBacklog, RetroCount: count}
		if err := ticketoutput.PrintTicket(&out, "", "show", "http://awf", tk); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	two, zero := 2, 0
	if out := show(&two); !strings.Contains(out, "## Retros") || !strings.Contains(out, "2 retros recorded. Read them with `awf ticket retro list 10`.") || !strings.Contains(out, "retros: 2") {
		t.Fatalf("with retros:\n%s", out)
	}
	for _, count := range []*int{nil, &zero} {
		if out := show(count); strings.Contains(out, "Retros") || strings.Contains(out, "retros:") {
			t.Fatalf("without retros:\n%s", out)
		}
	}
}

func TestShowListsRetroRequests(t *testing.T) {
	two := 2
	requests := []tickets.RetroRequest{
		{AgentName: "ticket-owner", Status: "sent", Attempts: 1, Retros: []string{"R1"}},
		{AgentName: "developer", Status: "sent", Attempts: 1, Retros: []string{}},
		{AgentName: "tester", Status: "failed", Attempts: 3, Error: "paseo: agent 77b1 not found", Retros: []string{}},
	}
	var out bytes.Buffer
	tk := tickets.Ticket{ID: 42, Title: "t", Status: tickets.StatusDone, RetroCount: &two, RetroRequests: requests}
	if err := ticketoutput.PrintTicket(&out, "", "show", "http://awf", tk); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Retros", "AWF asked 3 agents for a retro:",
		"- the ticket-owner agent: sent, answered with R1",
		"- the developer agent: sent, no retro yet",
		"- the tester agent: failed after 3 attempts: paseo: agent 77b1 not found. no retro yet",
		"Ask again with `awf ticket retro request 42`.", "retro_requests: 3",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, out.String())
		}
	}
	// Requests without retros still show the section; none shows nothing.
	out.Reset()
	tk = tickets.Ticket{ID: 42, Title: "t", Status: tickets.StatusDone, RetroRequests: requests[:2]}
	if err := ticketoutput.PrintTicket(&out, "", "show", "http://awf", tk); err != nil || !strings.Contains(out.String(), "0 retros recorded.") || strings.Contains(out.String(), "Ask again") {
		t.Fatalf("requests only:\n%s %v", out.String(), err)
	}
}
