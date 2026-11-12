package tickets_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"awf/internal/tickets"
)

func TestRetrosAreRecordedOldestFirstWithTheirAuthor(t *testing.T) {
	f := newLeadFixture(t, true, false)
	r1, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.worker(), "  The prompt hid where docs live.\n")
	if err != nil || r1.Label != "R1" || r1.Body != "The prompt hid where docs live." || r1.AgentName != "developer" || r1.AgentID != "dev-1" || r1.Stage != f.get().Stage || r1.Author != f.worker().Subject {
		t.Fatalf("worker retro: %+v %v", r1, err)
	}
	r2, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.admin(), "Operator view.")
	if err != nil || r2.Label != "R2" || r2.AgentName != "" || r2.AgentID != "" || r2.Author != "admin/alice" {
		t.Fatalf("admin retro: %+v %v", r2, err)
	}
	list, err := f.store.Retros(f.ctx, f.ticket.ID)
	if err != nil || len(list) != 2 || list[0].Label != "R1" || list[1].Label != "R2" || list[0].CreatedAt.IsZero() || list[1].CreatedAt.Before(list[0].CreatedAt) {
		t.Fatalf("list: %+v %v", list, err)
	}
	// A retro changes nothing else on the ticket.
	if got := f.get(); !got.UpdatedAt.Equal(f.ticket.UpdatedAt) && got.UpdatedAt.Before(f.ticket.UpdatedAt) {
		t.Fatalf("updated_at moved: %v", got.UpdatedAt)
	}
}

func TestRetroTextIsValidated(t *testing.T) {
	f := newLeadFixture(t, false, false)
	for _, body := range []string{"", " \n\t ", "bad \xff utf8", strings.Repeat("x", tickets.MaxRetroText+1)} {
		if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.worker(), body); !errors.Is(err, tickets.ErrInvalid) {
			t.Fatalf("%.20q: %v", body, err)
		}
	}
	if r, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.worker(), strings.Repeat("x", tickets.MaxRetroText)); err != nil || len(r.Body) != tickets.MaxRetroText {
		t.Fatalf("max size: %v", err)
	}
}

func TestRetroSubmitterMustBeTheCurrentAgentOrAdmin(t *testing.T) {
	f := newLeadFixture(t, true, false)
	other := f.worker()
	other.Agent = "tester"
	released := f.worker()
	released.Session = "binding-old"
	foreign := f.worker()
	foreign.Project = "other"
	for name, c := range map[string]tickets.Caller{"another named agent": other, "stale session": released, "other project": foreign} {
		if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, c, "x"); !errors.Is(err, tickets.ErrAgentConflict) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.leadCaller(), "x"); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("lead: %v", err)
	}
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, tickets.Caller{}, "x"); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("unknown: %v", err)
	}
	// A replaced session loses the right.
	if _, err := f.store.Claim(f.ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws", AgentID: "dev-2", AuthSessionID: "binding-2", Handoff: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.worker(), "x"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("replaced: %v", err)
	}
}

func TestRetrosSurviveArchiveAndGoWithDelete(t *testing.T) {
	f := newLeadFixture(t, false, false)
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.worker(), "keep me"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Archive(f.ctx, f.ticket.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.admin(), "late"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("archived submit: %v", err)
	}
	if list, err := f.store.Retros(f.ctx, f.ticket.ID); err != nil || len(list) != 1 {
		t.Fatalf("archived list: %+v %v", list, err)
	}
	if err := f.store.Delete(f.ctx, f.ticket.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Retros(f.ctx, f.ticket.ID); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("deleted list: %v", err)
	}
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM ticket_retros`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows left: %d %v", n, err)
	}
}

func TestRetrosRespectTheLeadsProject(t *testing.T) {
	f := newLeadFixture(t, true, false)
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.admin(), "x"); err != nil {
		t.Fatal(err)
	}
	if list, err := f.store.Retros(tickets.WithProjectScope(f.ctx, "example-project"), f.ticket.ID); err != nil || len(list) != 1 {
		t.Fatalf("own project: %+v %v", list, err)
	}
	if _, err := f.store.Retros(tickets.WithProjectScope(f.ctx, "other"), f.ticket.ID); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("other project: %v", err)
	}
}

func TestGetCountsRetrosExceptForWorkers(t *testing.T) {
	f := newLeadFixture(t, false, false)
	if got := f.get(); got.RetroCount == nil || *got.RetroCount != 0 {
		t.Fatalf("count before: %v", got.RetroCount)
	}
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.worker(), "x"); err != nil {
		t.Fatal(err)
	}
	if got := f.get(); got.RetroCount == nil || *got.RetroCount != 1 {
		t.Fatalf("admin count: %v", got.RetroCount)
	}
	scoped, err := f.store.Get(tickets.WithProjectScope(f.ctx, "example-project"), f.ticket.ID)
	if err != nil || scoped.RetroCount == nil || *scoped.RetroCount != 1 {
		t.Fatalf("lead count: %+v %v", scoped.RetroCount, err)
	}
	worker, err := f.store.Get(tickets.WithWorkerView(f.ctx), f.ticket.ID)
	if err != nil || worker.RetroCount != nil {
		t.Fatalf("worker count: %v %v", worker.RetroCount, err)
	}
}

func TestMigrationFrom13AddsRetros(t *testing.T) {
	f := newLeadFixture(t, false, false)
	f.exec(`DROP TABLE ticket_retros; DROP INDEX agent_handoffs_retro; DROP INDEX agent_handoffs_active; CREATE UNIQUE INDEX agent_handoffs_active ON agent_handoffs(ticket_id) WHERE status IN ('pending','delivering','failed') AND purpose NOT IN ('question','message'); PRAGMA user_version = 13`)
	f.store.Close()
	s, err := tickets.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SubmitRetro(f.ctx, f.ticket.ID, f.admin(), "after migration"); err != nil {
		t.Fatal(err)
	}
}
