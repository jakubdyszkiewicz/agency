package tickets_test

import (
	"context"
	"testing"

	"agency/internal/tickets"
)

func TestBoundAttachmentsEnforceCurrentAgentAndOwner(t *testing.T) {
	ctx := context.Background()
	f := newHandoffFixture(t, false)
	project := f.config.Metadata.Project
	developer := "project/example-project/ticket/1/agent/developer"
	tester := "project/example-project/ticket/1/agent/tester"
	attachment := tickets.Attachment{TicketID: f.ticket.ID, Filename: "report.txt", MIME: "text/plain", Owner: developer}
	report, err := f.store.AddAttachmentBound(ctx, attachment, []byte("report"), project, "developer", "developer-binding")
	if err != nil {
		t.Fatal(err)
	}
	moved, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverHandoffs(ctx, "http://localhost", &handoffRuntime{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AddAttachmentBound(ctx, attachment, []byte("stale"), project, "developer", "developer-binding"); err == nil {
		t.Fatal("inactive agent added attachment")
	}
	if err := f.store.DeleteAttachmentBound(ctx, f.ticket.ID, report.ID, developer, project, "developer", "developer-binding"); err == nil {
		t.Fatal("inactive agent deleted attachment")
	}
	if err := f.store.DeleteAttachmentBound(ctx, f.ticket.ID, report.ID, tester, project, "tester", moved.Handoff.ID); err == nil {
		t.Fatal("tester deleted developer attachment")
	}
	own, err := f.store.AddAttachmentBound(ctx, tickets.Attachment{TicketID: f.ticket.ID, Filename: "test.txt", MIME: "text/plain", Owner: tester}, []byte("test"), project, "tester", moved.Handoff.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeleteAttachmentBound(ctx, f.ticket.ID, own.ID, tester, project, "tester", moved.Handoff.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.store.Attachment(ctx, f.ticket.ID, report.ID); err != nil {
		t.Fatalf("developer attachment missing: %v", err)
	}
}
