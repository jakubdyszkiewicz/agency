package tickets_test

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agency/internal/tickets"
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
	if _, err := f.store.Archive(f.ctx, f.ticket.ID, true); err != nil {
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
	f.exec(`DROP INDEX ticket_dispatches_active; CREATE UNIQUE INDEX ticket_dispatches_active ON ticket_dispatches(ticket_id) WHERE status IN ('preparing', 'launching'); ALTER TABLE ticket_dispatches DROP COLUMN host_id; ALTER TABLE ticket_dispatches DROP COLUMN workspace_id; DROP TABLE ticket_retros; DROP INDEX agent_handoffs_retro; DROP INDEX agent_handoffs_active; CREATE UNIQUE INDEX agent_handoffs_active ON agent_handoffs(ticket_id) WHERE status IN ('pending','delivering','failed') AND purpose NOT IN ('question','message'); DROP INDEX lead_notifications_retro; ALTER TABLE lead_notifications DROP COLUMN project; ALTER TABLE lead_notifications DROP COLUMN retro_from; ALTER TABLE lead_notifications DROP COLUMN retro_to; ALTER TABLE agent_handoffs DROP COLUMN trace_parent; ALTER TABLE approval_notifications DROP COLUMN trace_parent; ALTER TABLE ticket_dispatches DROP COLUMN trace_parent; ALTER TABLE ticket_dispatches DROP COLUMN base_commit; ALTER TABLE lead_notifications DROP COLUMN trace_parent; DROP TABLE ticket_trace_spans; PRAGMA user_version = 13`)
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

func (f *leadFixture) second(title string) tickets.Ticket {
	f.t.Helper()
	v, err := f.store.Create(f.ctx, tickets.CreateInput{Title: title, Project: "example-project", Workflow: "feature"})
	if err != nil {
		f.t.Fatal(err)
	}
	return v
}

func TestProjectRetrosListEveryTicketOldestFirst(t *testing.T) {
	f := newLeadFixture(t, false, false)
	second := f.second("Fix flaky test")
	if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.worker(), "From the worker."); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SubmitRetro(f.ctx, second.ID, f.admin(), "From the admin."); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Archive(f.ctx, second.ID, true); err != nil {
		t.Fatal(err)
	}
	list, err := f.store.ProjectRetros(f.ctx, "example-project", nil)
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if list[0].TicketID != f.ticket.ID || list[0].TicketTitle != "Add export" || list[0].TicketWorkflow != "feature" || list[0].TicketArchived || list[0].AgentName != "developer" {
		t.Fatalf("first: %+v", list[0])
	}
	if list[1].TicketID != second.ID || list[1].TicketTitle != "Fix flaky test" || !list[1].TicketArchived || list[1].Label != "R1" || list[1].Author != "admin/alice" {
		t.Fatalf("second: %+v", list[1])
	}
	// Retros of another project are not listed, and an unknown project is not found.
	other := f.config
	other.Metadata.Project = "other"
	if _, err := f.store.Apply(f.ctx, other); err != nil {
		t.Fatal(err)
	}
	if list, err := f.store.ProjectRetros(f.ctx, "other", nil); err != nil || len(list) != 0 || list == nil {
		t.Fatalf("empty project: %+v %v", list, err)
	}
	if _, err := f.store.ProjectRetros(f.ctx, "missing", nil); !errors.Is(err, tickets.ErrProjectNotFound) {
		t.Fatalf("unknown project: %v", err)
	}
	if _, err := f.store.ProjectRetros(tickets.WithProjectScope(f.ctx, "other"), "example-project", nil); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("lead of another project: %v", err)
	}
	if list, err := f.store.ProjectRetros(tickets.WithProjectScope(f.ctx, "example-project"), "example-project", nil); err != nil || len(list) != 2 {
		t.Fatalf("own lead: %+v %v", list, err)
	}
	if err := f.store.Delete(f.ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := f.store.ProjectRetros(f.ctx, "example-project", nil); err != nil || len(list) != 1 {
		t.Fatalf("after delete: %+v %v", list, err)
	}
}

func TestProjectRetrosSinceIsInclusiveAndExact(t *testing.T) {
	f := newLeadFixture(t, false, false)
	for i := 0; i < 3; i++ {
		if _, err := f.store.SubmitRetro(f.ctx, f.ticket.ID, f.admin(), "retro"); err != nil {
			t.Fatal(err)
		}
	}
	for number, stamp := range map[int]string{1: "2026-11-12T10:00:00Z", 2: "2026-11-12T10:00:00.5Z", 3: "2026-11-12T10:00:01Z"} {
		f.exec(`UPDATE ticket_retros SET created_at = ? WHERE ticket_id = ? AND number = ?`, stamp, f.ticket.ID, number)
	}
	for since, want := range map[string]string{
		"2026-11-12T10:00:00.4Z": "[2 3]", "2026-11-12T10:00:00Z": "[1 2 3]", "2026-11-12T10:00:00.5Z": "[2 3]",
		"2026-11-12T10:00:01Z": "[3]", "2026-11-12T12:00:00+02:00": "[1 2 3]", "2030-01-01T00:00:00Z": "[]",
	} {
		if got := fmt.Sprint(sinceNumbers(t, f, since)); got != want {
			t.Fatalf("since %s: got %s, want %s", since, got, want)
		}
	}
}

func sinceNumbers(t *testing.T, f *leadFixture, value string) []int {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatal(err)
	}
	list, err := f.store.ProjectRetros(f.ctx, "example-project", &at)
	if err != nil {
		t.Fatal(err)
	}
	numbers := []int{}
	for _, r := range list {
		numbers = append(numbers, r.Number)
	}
	return numbers
}
