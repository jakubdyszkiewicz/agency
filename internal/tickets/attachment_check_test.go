package tickets_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"agency/internal/tickets"
	"agency/internal/verification"
	"agency/internal/workflow"
)

type attachmentCheckFixture struct {
	store *tickets.Store
	id    int64
	runs  *int
}

// newAttachmentCheckFixture has an implement stage with an attachment check for
// video/webm and, when withCommand is set, a command check after it.
func newAttachmentCheckFixture(t *testing.T, withCommand bool, inDesign ...string) attachmentCheckFixture {
	t.Helper()
	ctx := context.Background()
	c := definition(t)
	w := c.Spec.Workflows["feature"]
	v := workflow.Verification{Checks: []workflow.Check{{Name: "qa-video", Kind: "attachment", Attachment: &workflow.AttachmentCheck{Types: []string{"video/webm"}}}}}
	if withCommand {
		v.Execution = "worker-workspace"
		v.Checks = append(v.Checks, workflow.Check{Name: "tests", Kind: "command", Command: &workflow.Command{Run: "true"}})
	}
	w.Stages[1].Verification = v
	c.Spec.Workflows["feature"] = w
	s, err := tickets.Open(filepath.Join(t.TempDir(), "attachment-check.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	runs := new(int)
	s.UseCheckRunner(func(context.Context, string, string, string, []workflow.Check) (string, []verification.CheckResult, error) {
		*runs++
		return "/workspace", []verification.CheckResult{{Name: "tests", Kind: "command", Status: "passed"}}, nil
	})
	if _, err := s.Apply(ctx, c); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Create(ctx, tickets.CreateInput{Title: "QA", Project: c.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Claim(ctx, ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "developer-session", AuthSessionID: "developer-binding"}); err != nil {
		t.Fatal(err)
	}
	f := attachmentCheckFixture{s, ticket.ID, runs}
	for _, stage := range []string{"design", "implement"} {
		if stage == "implement" {
			// Uploaded while the ticket is still in design.
			for _, name := range inDesign {
				f.upload(t, name, "video/webm")
			}
		}
		if _, err = s.TransitionAs(ctx, ticket.ID, stage, "developer-session"); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f attachmentCheckFixture) upload(t *testing.T, name, mime string) {
	t.Helper()
	if _, err := f.store.AddAttachment(context.Background(), tickets.Attachment{TicketID: f.id, Filename: name, MIME: mime}, []byte("data")); err != nil {
		t.Fatal(err)
	}
}

func (f attachmentCheckFixture) leave(t *testing.T) (tickets.VerificationResult, error) {
	t.Helper()
	_, err := f.store.TransitionAs(context.Background(), f.id, "", "developer-session")
	var failure *tickets.VerificationFailure
	if errors.As(err, &failure) {
		return failure.Result, err
	}
	history, herr := f.store.Verifications(context.Background(), f.id)
	if herr != nil || len(history) == 0 {
		t.Fatal(herr)
	}
	return history[len(history)-1], err
}

func TestAttachmentCheckNeedsEvidenceFromTheCurrentStage(t *testing.T) {
	f := newAttachmentCheckFixture(t, true)
	// Nothing uploaded, then only a PNG: the check fails and no command runs.
	for _, upload := range []func(){func() {}, func() { f.upload(t, "shot.png", "image/png") }} {
		upload()
		r, err := f.leave(t)
		if err == nil || r.Status != "failed" || len(r.Checks) != 1 || r.Checks[0].Kind != "attachment" || r.Checks[0].Status != "failed" {
			t.Fatalf("expected a failed attachment check: %+v %v", r, err)
		}
		for _, want := range []string{"video/webm", "stage implement", "agency ticket attachment upload"} {
			if !strings.Contains(r.Error, want) {
				t.Errorf("error %q lacks %q", r.Error, want)
			}
		}
	}
	if *f.runs != 0 {
		t.Fatalf("command checks ran %d times before the attachment check passed", *f.runs)
	}
	f.upload(t, "qa-flow.webm", "video/webm; codecs=vp8")
	r, err := f.leave(t)
	if err != nil || r.Status != "passed" || len(r.Checks) != 2 || r.Checks[0].Kind != "attachment" || r.Checks[1].Name != "tests" || *f.runs != 1 {
		t.Fatalf("expected the attachment check then the command check to pass: %+v %v", r, err)
	}
	if out := r.Checks[0].Stdout; !strings.Contains(out, "qa-flow.webm video/webm") || !strings.Contains(out, "#2") {
		t.Errorf("stdout does not list the matching attachment: %q", out)
	}
}

func TestAttachmentCheckIgnoresEarlierStages(t *testing.T) {
	// A video from the design stage is not evidence for implement.
	f := newAttachmentCheckFixture(t, false, "old.webm")
	if r, err := f.leave(t); err == nil || r.Status != "failed" {
		t.Fatalf("a video from an earlier stage must not count: %+v %v", r, err)
	}
	f.upload(t, "new.webm", "VIDEO/WEBM")
	if r, err := f.leave(t); err != nil || r.Status != "passed" || len(r.Checks) != 1 {
		t.Fatalf("an attachment-only stage needs no workspace or execution: %+v %v", r, err)
	}
}

func TestAttachmentCheckMatchesWildcards(t *testing.T) {
	check := workflow.AttachmentCheck{Types: []string{"Video/*", "text/markdown"}}
	for mediaType, want := range map[string]bool{"video/webm": true, "video/quicktime; x=y": true, "text/markdown": true, "text/plain": false, "image/png": false, "videos/x": false} {
		if got := check.Matches(mediaType); got != want {
			t.Errorf("%q: %v", mediaType, got)
		}
	}
}
