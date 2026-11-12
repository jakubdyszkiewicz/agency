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
