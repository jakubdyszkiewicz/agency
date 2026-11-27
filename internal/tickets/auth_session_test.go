package tickets_test

import (
	"context"
	"path/filepath"
	"testing"

	"agency/internal/tickets"
)

func TestAuthAgentTracksCurrentRuntime(t *testing.T) {
	ctx := context.Background()
	s, err := tickets.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := definition(t)
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "test", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	in := tickets.ClaimInput{Runtime: "paseo", HostID: "host", AgentID: "runtime-a", AuthSessionID: "binding-a"}
	if _, err = s.Claim(ctx, ticket.ID, in); err != nil {
		t.Fatal(err)
	}
	if id, err := s.AuthAgent(ctx, ticket.ID, c.Metadata.Project, "developer", "binding-a"); err != nil || id != "runtime-a" {
		t.Fatalf("current: %s %v", id, err)
	}
	for _, test := range []struct{ project, name, session string }{{"other", "developer", "binding-a"}, {c.Metadata.Project, "designer", "binding-a"}, {c.Metadata.Project, "developer", "binding-b"}} {
		if _, err := s.AuthAgent(ctx, ticket.ID, test.project, test.name, test.session); err == nil {
			t.Fatalf("unexpected authorization: %+v", test)
		}
	}
	in.AgentID, in.AuthSessionID, in.Handoff = "runtime-b", "binding-b", true
	if _, err = s.Claim(ctx, ticket.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthAgent(ctx, ticket.ID, c.Metadata.Project, "developer", "binding-a"); err == nil {
		t.Fatal("previous runtime credential remained authorized")
	}
	if id, err := s.AuthAgent(ctx, ticket.ID, c.Metadata.Project, "developer", "binding-b"); err != nil || id != "runtime-b" {
		t.Fatalf("replacement: %s %v", id, err)
	}
}
