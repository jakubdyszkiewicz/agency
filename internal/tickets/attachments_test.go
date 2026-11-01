package tickets

import (
	"context"
	"path/filepath"
	"testing"
)

func TestAttachmentPersistenceAndTicketDeletion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "awf.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, CreateInput{Title: "attachment"})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.AddAttachment(ctx, Attachment{TicketID: ticket.ID, Filename: "log.txt", MIME: "text/plain", Stage: "test", Commit: "abc"}, []byte("log"))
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
	if err != nil || string(data) != "log" || got.Stage != "test" || got.Commit != "abc" {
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
