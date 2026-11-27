package ticketoutput_test

import (
	"bytes"
	"strings"
	"testing"

	"agency/internal/ticketoutput"
	"agency/internal/tickets"
)

func TestShowPointsToRetros(t *testing.T) {
	show := func(count *int) string {
		var out bytes.Buffer
		tk := tickets.Ticket{ID: 10, Title: "t", Status: tickets.StatusBacklog, RetroCount: count}
		if err := ticketoutput.PrintTicket(&out, "", "show", "http://agency", tk); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	two, zero := 2, 0
	if out := show(&two); !strings.Contains(out, "## Retros") || !strings.Contains(out, "2 retros recorded. Read them with `agency ticket retro list 10`.") || !strings.Contains(out, "retros: 2") {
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
	if err := ticketoutput.PrintTicket(&out, "", "show", "http://agency", tk); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Retros", "Agency asked 3 agents for a retro:",
		"- the ticket-owner agent: sent, answered with R1",
		"- the developer agent: sent, no retro yet",
		"- the tester agent: failed after 3 attempts: paseo: agent 77b1 not found. no retro yet",
		"Ask again with `agency ticket retro request 42`.", "retro_requests: 3",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, out.String())
		}
	}
	// Requests without retros still show the section; none shows nothing.
	out.Reset()
	tk = tickets.Ticket{ID: 42, Title: "t", Status: tickets.StatusDone, RetroRequests: requests[:2]}
	if err := ticketoutput.PrintTicket(&out, "", "show", "http://agency", tk); err != nil || !strings.Contains(out.String(), "0 retros recorded.") || strings.Contains(out.String(), "Ask again") {
		t.Fatalf("requests only:\n%s %v", out.String(), err)
	}
}

// Agents' shell tools time out and may kill a long transition, so the
// instructions say how to run it and what a 409 for a running check means.
func TestInstructionsExplainLongTransitions(t *testing.T) {
	var out bytes.Buffer
	tk := tickets.Ticket{ID: 25, Title: "t", Project: "agency", Stage: "implement", NextStages: []string{"testing"}, Prompt: "Implement it."}
	if err := ticketoutput.PrintTicket(&out, "", "instructions", "", tk); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	working, next, ok := strings.Cut(text, "## Next steps")
	if !ok {
		t.Fatalf("no next steps:\n%s", text)
	}
	for _, part := range []struct{ name, text string }{{"Working with agency", working}, {"Next steps", next}} {
		for _, want := range []string{
			"take several minutes",
			"as a single command, not chained with other commands, as a foreground command with a shell timeout long enough for the checks",
			"the checks keep running",
			"409 \"transition verification is already running\"",
			"wait a few minutes, then read its result under Last transition verification in `agency ticket show",
			// Ticket 33: an agent that cut the response off missed the next stage's instructions.
			"Read the whole response and do not truncate it",
			"the next stage's instructions",
		} {
			if !strings.Contains(part.text, want) {
				t.Fatalf("%s is missing %q:\n%s", part.name, want, text)
			}
		}
	}
}

func TestShowReportsTheBaseComparison(t *testing.T) {
	show := func(p tickets.PullRequestSummary) string {
		var out bytes.Buffer
		tk := tickets.Ticket{ID: 10, Title: "t", Stage: "pull-request", Status: tickets.StatusWorking, PullRequest: &p}
		if err := ticketoutput.PrintTicket(&out, "", "show", "http://agency", tk); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	base := tickets.PullRequestSummary{Number: 7, Status: tickets.PRWatching, Stage: "pull-request", BaseBranch: "main", HeadBranch: "f", RequireUpToDate: true}
	three, zero, one := 3, 0, 1
	unknown := show(base)
	base.BaseHead = "e2b3e2a1234567890"
	base.BehindBy = &three
	behind := show(base)
	base.BehindBy = &one
	single := show(base)
	base.BehindBy = &zero
	current := show(base)
	off := base
	off.RequireUpToDate = false
	for out, want := range map[string]string{
		unknown: "Base main: not compared yet.",
		behind:  "Base main at e2b3e2a: the branch is 3 commits behind; Agency wakes the agent to merge it once the PR is otherwise ready.",
		single:  "the branch is 1 commit behind",
		current: "Base main at e2b3e2a: the branch is up to date.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("want %q in:\n%s", want, out)
		}
	}
	if out := show(off); strings.Contains(out, "Base main") {
		t.Fatalf("nothing is said when the setting is off:\n%s", out)
	}
}
