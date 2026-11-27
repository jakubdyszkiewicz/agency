package tickets_test

import (
	"strings"
	"testing"

	"agency/internal/tickets"
)

// approvedWithSuggestions opens a review whose round 1 approves with two
// suggestions.
func approvedWithSuggestions(t *testing.T, maxRounds int) (*reviewFixture, tickets.Review) {
	t.Helper()
	f := newReviewFixture(t, maxRounds, false)
	r := f.open(head1)
	f.add(r, "suggestion", "", "Add a diagram")
	f.add(r, "suggestion", "", "Name the limit")
	r = f.submit(r)
	if r.Status != "approved" || r.UndecidedSuggestions != 2 || r.OpenBlockingFindings != 0 {
		t.Fatalf("approved with suggestions: %+v", r.ReviewSummary)
	}
	return f, r
}

func (f *reviewFixture) reply(r tickets.Review, n int64, actor tickets.ReviewActor, action, msg string) error {
	_, err := f.store.ReplyToFinding(f.ctx, f.ticket.ID, r.ID, n, actor, tickets.ReplyInput{Action: action, Message: msg})
	return err
}

func TestSuggestionDecisionsOnApprovedReview(t *testing.T) {
	f, r := approvedWithSuggestions(t, 3)
	before := r
	if err := f.reply(r, 1, stageAgent, "declined", "  "); err == nil || !strings.Contains(err.Error(), "needs a reason") {
		t.Fatalf("blank reason: %v", err)
	}
	for _, who := range []tickets.ReviewActor{reviewer, admin, {Subject: "x", Agent: "other"}} {
		wantErr(t, f.reply(r, 1, who, "declined", "no"), tickets.ErrForbidden, "only the stage agent can apply or decline suggestions")
	}
	wantErr(t, f.reply(r, 1, stageAgent, "fixed", ""), tickets.ErrConflict, "F1 is a suggestion; answer it with --applied")
	if err := f.reply(r, 1, stageAgent, "declined", "out of scope"); err != nil {
		t.Fatal(err)
	}
	if err := f.reply(r, 1, stageAgent, "comment", ""); err == nil {
		t.Fatal("comment without message accepted")
	}
	if err := f.reply(r, 2, stageAgent, "comment", "will do in implement"); err != nil {
		t.Fatal(err)
	}
	got := f.review()
	if got.Status != "approved" || got.Round != 1 || got.ApprovedCommit != head1 || got.FinishedAt == nil || got.Turn != "stage_agent" ||
		got.UndecidedSuggestions != 1 || got.DeclinedSuggestions != 1 || got.Findings[1].Status != "open" || before.ApprovedCommit != got.ApprovedCommit {
		t.Fatalf("approval must stand: %+v", got)
	}
	// A comment is not a decision.
	if _, err := f.request(head1); err == nil || !strings.Contains(err.Error(), "Suggestions F2 need your decision") {
		t.Fatalf("gate: %v", err)
	}
	// A decision can change within the phase.
	if err := f.reply(r, 1, stageAgent, "applied", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.reply(r, 1, stageAgent, "declined", "reconsidered"); err != nil {
		t.Fatal(err)
	}
	// Blocking findings keep their rules; the reviewer cannot reply now.
	wantErr(t, f.reply(r, 2, reviewer, "resolved", ""), tickets.ErrConflict, "not reviewing")
}

func TestSuggestionGateAllowsAdvanceWithoutNewRound(t *testing.T) {
	f, r := approvedWithSuggestions(t, 3)
	for _, n := range []int64{1, 2} {
		if err := f.reply(r, n, stageAgent, "declined", "not needed"); err != nil {
			t.Fatal(err)
		}
	}
	moved, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	if err != nil || moved.Stage != "implement" {
		t.Fatalf("advance: %+v %v", moved, err)
	}
	if all, _ := f.store.Reviews(f.ctx, f.ticket.ID); len(all) != 1 || all[0].Round != 1 {
		t.Fatalf("no extra round: %+v", all)
	}
	// After the stage advanced the review is history.
	wantErr(t, f.reply(r, 1, stageAgent, "applied", ""), tickets.ErrConflict, "no longer matches")
}

func TestSuggestionAppliedNeedsCommit(t *testing.T) {
	f, r := approvedWithSuggestions(t, 3)
	if err := f.reply(r, 1, stageAgent, "declined", "no"); err != nil {
		t.Fatal(err)
	}
	if err := f.reply(r, 2, stageAgent, "applied", "added"); err != nil {
		t.Fatal(err)
	}
	_, err := f.request(head1)
	if err == nil || !strings.Contains(err.Error(), "F2 was answered as applied, but HEAD is still the approved commit "+head1[:12]) || !strings.Contains(err.Error(), "opens review round 2 of 3") {
		t.Fatalf("applied without commit: %v", err)
	}
	f.git.snap.ChangedFiles = []string{"design.md"}
	result, err := f.request(head2)
	if err == nil || result.Status != "waiting_for_review" || result.Review.Round != 2 {
		t.Fatalf("round 2: %+v %v", result, err)
	}
	f.deliver()
	got := f.review()
	last := got.Findings[1].Comments[len(got.Findings[1].Comments)-1]
	if got.Round != 2 || last.Action != "applied" || last.Commit != head2 || got.Findings[1].Status != "applied" {
		t.Fatalf("stamp: %+v", got.Findings[1])
	}
	// The decision is final once the next round opened.
	f.git.snap.Head = head2
	if msg := f.rt.messages[len(f.rt.messages)-1]; !strings.Contains(msg, "Suggestion decisions (no action needed)") || !strings.Contains(msg, "F2 [suggestion] Name the limit (status applied)") {
		t.Fatalf("review request: %q", msg)
	}
	r = f.submit(got)
	wantErr(t, f.reply(r, 1, stageAgent, "applied", ""), tickets.ErrConflict, "is final")
	moved, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "", "developer-session")
	if err != nil || moved.Stage != "implement" {
		t.Fatalf("advance: %+v %v", moved, err)
	}
}

func TestSuggestionAppliedWithoutRoundsLeftReplacesReview(t *testing.T) {
	f, r := approvedWithSuggestions(t, 1)
	if err := f.reply(r, 1, stageAgent, "declined", "no"); err != nil {
		t.Fatal(err)
	}
	if err := f.reply(r, 2, stageAgent, "applied", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.request(head1); err == nil || !strings.Contains(err.Error(), "starts a new review at round 1") {
		t.Fatalf("variant: %v", err)
	}
	result, err := f.request(head2)
	if err == nil || result.Status != "waiting_for_review" || result.Review.Round != 1 {
		t.Fatalf("replace: %+v %v", result, err)
	}
	all, _ := f.store.Reviews(f.ctx, f.ticket.ID)
	old := all[0]
	if len(all) != 2 || old.Status != "canceled" || old.Findings[1].Comments[len(old.Findings[1].Comments)-1].Commit != head2 {
		t.Fatalf("old review: %+v", all)
	}
}

func TestSuggestionGateInChangesRequested(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.add(r, "blocking", "design.md", "Missing error model")
	f.add(r, "suggestion", "", "Add a diagram")
	r = f.submit(r)
	if msg := f.rt.messages[len(f.rt.messages)-1]; !strings.Contains(msg, "Suggestions that need your decision") || !strings.Contains(msg, "F2 [suggestion] Add a diagram") || !strings.Contains(msg, "Details of Add a diagram") ||
		!strings.Contains(msg, "--applied") || !strings.Contains(msg, "--declined -m REASON") || strings.Contains(msg, "Suggestions are optional") {
		t.Fatalf("review_response: %q", msg)
	}
	wantErr(t, f.reply(r, 1, stageAgent, "applied", ""), tickets.ErrConflict, "F1 is a blocking finding")
	_, err := f.request(head1)
	if err == nil || !strings.Contains(err.Error(), "F1 still need a reply") || !strings.Contains(err.Error(), "Suggestions F2 need your decision") {
		t.Fatalf("combined: %v", err)
	}
	if err := f.reply(r, 1, stageAgent, "disputed", "it exists"); err != nil {
		t.Fatal(err)
	}
	if err := f.reply(r, 2, stageAgent, "applied", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = f.request(head1); err == nil || !strings.Contains(err.Error(), "F2 was answered as applied, but HEAD is still the reviewed commit") || strings.Contains(err.Error(), "round") {
		t.Fatalf("applied without commit: %v", err)
	}
	if err := f.reply(r, 2, stageAgent, "declined", "not worth it"); err != nil {
		t.Fatal(err)
	}
	f.git.snap.ChangedFiles = []string{"design.md"}
	if result, err := f.request(head1); err == nil || result.Status != "waiting_for_review" || result.Review.Round != 2 {
		t.Fatalf("resubmit: %+v %v", result, err)
	}
}

func TestSuggestionDecisionRejectedWhileReviewing(t *testing.T) {
	f := newReviewFixture(t, 3, false)
	r := f.open(head1)
	f.add(r, "suggestion", "", "Nit")
	wantErr(t, f.reply(r, 1, stageAgent, "declined", "x"), tickets.ErrConflict, "is reviewing")
}

func TestSuggestionsDoNotEscalate(t *testing.T) {
	f := newReviewFixture(t, 1, false)
	r := f.open(head1)
	f.add(r, "suggestion", "", "Nit")
	r = f.submit(r)
	if r.Status != "approved" || r.OpenBlockingFindings != 0 {
		t.Fatalf("suggestions only: %+v", r.ReviewSummary)
	}
}

func TestReviewResultHandoffText(t *testing.T) {
	f, _ := approvedWithSuggestions(t, 3)
	msg := f.rt.messages[len(f.rt.messages)-1]
	for _, want := range []string{"APPROVED", "F1 [suggestion] Add a diagram", "Details of Name the limit", "--declined -m REASON", "--applied", "opens review round 2 of 3", "Never decline only to move on"} {
		if !strings.Contains(msg, want) {
			t.Errorf("review_result lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "Do not commit more changes first") {
		t.Errorf("old text remains:\n%s", msg)
	}
	f1, _ := approvedWithSuggestions(t, 1)
	if msg := f1.rt.messages[len(f1.rt.messages)-1]; !strings.Contains(msg, "starts a new review at round 1 with a full review") {
		t.Errorf("no rounds left variant:\n%s", msg)
	}
	plain := newReviewFixture(t, 3, false)
	plain.submit(plain.open(head1))
	if msg := plain.rt.messages[len(plain.rt.messages)-1]; strings.Contains(msg, "decide every suggestion") || !strings.Contains(msg, "A new commit now needs another review round") {
		t.Errorf("plain text:\n%s", msg)
	}
}
