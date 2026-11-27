package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/auth"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

// A lead's dispatch hands the worker's credential to the server URL the admin
// started the lead with, never to one the lead names.
func TestDispatchServerURLForLeads(t *testing.T) {
	ctx := context.Background()
	store, err := tickets.Open(filepath.Join(t.TempDir(), "url.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	r, err := store.ReserveLead(ctx, c.Metadata.Project, "admin/alice", "http://agency.internal:8080", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkLeadLaunching(ctx, r.Session.ID, "host", "main"); err != nil {
		t.Fatal(err)
	}
	if err := store.ActivateLead(ctx, r.Session.ID, "host", "main", "lead-agent"); err != nil {
		t.Fatal(err)
	}
	as := func(role, session string, parts ...string) context.Context {
		return context.WithValue(ctx, principalKey{}, principal{claims: auth.Claims{Role: role, SessionID: session}, parts: parts})
	}
	lead := as("project_lead", r.Session.ID, "project", c.Metadata.Project, "lead", "lead")
	admin := as("admin", "", "admin", "alice")

	h := &handler{store: store}
	if got, err := h.dispatchServerURL(lead, "https://evil.example"); err != nil || got != "http://agency.internal:8080" {
		t.Fatalf("lead dispatch used %q, %v; want the URL recorded at lead start", got, err)
	}
	if got, err := h.dispatchServerURL(admin, "http://admin.example"); err != nil || got != "http://admin.example" {
		t.Fatalf("admin dispatch: %q %v", got, err)
	}
	// The advertised URL wins for everyone.
	advertised := &handler{store: store, agentServerURL: "http://advertised:8080"}
	for _, ctx := range []context.Context{lead, admin} {
		if got, err := advertised.dispatchServerURL(ctx, "https://evil.example"); err != nil || got != "http://advertised:8080" {
			t.Fatalf("advertised: %q %v", got, err)
		}
	}
	// An ended session has no URL to use.
	if _, err := store.StopLead(ctx, c.Metadata.Project, "admin/alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.dispatchServerURL(lead, "https://evil.example"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("ended lead session: %v", err)
	}
}

// Operations that wait on Paseo must be able to respond after the server's
// default 15 s write timeout; lead start and stop are among them.
func TestWriteBudgetCoversLeadOperations(t *testing.T) {
	if b := WriteBudget("StartLead"); b < 5*time.Minute {
		t.Fatalf("StartLead budget %v", b)
	}
	for _, op := range []string{"StopLead", "ApplyProject"} {
		if b := WriteBudget(op); b <= leadStopTimeout {
			t.Fatalf("%s budget %v does not cover stopping the lead's agent (%v)", op, b, leadStopTimeout)
		}
	}
	if WriteBudget("GetTicket") != 0 {
		t.Fatal("ordinary reads keep the default write timeout")
	}
}

// A transition may wait for checks whose timeouts add up to the 2h total
// verification limit; the response must still be written afterwards.
func TestWriteBudgetCoversTheLongestVerification(t *testing.T) {
	if b := WriteBudget("TransitionTicket"); b <= 2*time.Hour {
		t.Fatalf("TransitionTicket budget %v ends before checks adding up to 2h", b)
	}
}
