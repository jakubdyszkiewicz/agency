package tickets

import (
	"agency/internal/workflow"
	"context"
	"path/filepath"
	"testing"
)

func TestAttachmentPersistenceAndTicketDeletion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "agency.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, CreateInput{Title: "attachment"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.AddAttachment(ctx, Attachment{TicketID: ticket.ID, Filename: "log.txt", MIME: "text/plain", Commit: "abc"}, []byte("log"))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, data, err := s.Attachment(ctx, ticket.ID, a.ID)
	if err != nil || string(data) != "log" || got.Stage != "" || got.Commit != "abc" {
		t.Fatal(got, string(data), err)
	}
	if err = s.Delete(ctx, ticket.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.db.QueryRow(`SELECT count(*) FROM ticket_attachments`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestAttachmentStagesFollowTicketAndListAcrossStages(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "agency.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := workflow.Config{APIVersion: "agency/v1", Kind: "Project", Metadata: workflow.Metadata{Project: "test"}, Spec: workflow.Spec{Repository: "github.com/example/project", Workflows: map[string]workflow.Workflow{"feature": {Stages: []workflow.Stage{{Name: "work"}}}}}}
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, CreateInput{Title: "test", Project: "test", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"backlog", "work", "done"} {
		a, err := s.AddAttachment(ctx, Attachment{TicketID: ticket.ID, Filename: want, MIME: "text/plain", Stage: "forged"}, []byte(want))
		if err != nil || a.Stage != want {
			t.Fatalf("attachment stage = %q, want %q: %v", a.Stage, want, err)
		}
		if want != "done" {
			if _, err := s.Transition(ctx, ticket.ID, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	list, err := s.Attachments(ctx, ticket.ID)
	if err != nil || len(list) != 3 {
		t.Fatalf("attachments: %+v %v", list, err)
	}
	for i, want := range []string{"backlog", "work", "done"} {
		if list[i].Stage != want {
			t.Fatalf("attachments: %+v", list)
		}
	}
}
