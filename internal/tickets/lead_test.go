package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agency/internal/agentstate"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

type leadFixture struct {
	t      *testing.T
	ctx    context.Context
	store  *tickets.Store
	path   string
	config workflow.Config
	ticket tickets.Ticket
	lead   tickets.LeadSession
}

func (f *leadFixture) admin() tickets.Caller {
	return tickets.Caller{Role: tickets.RoleAdmin, Subject: "admin/alice"}
}
func (f *leadFixture) leadCaller() tickets.Caller {
	return tickets.Caller{Role: tickets.RoleLead, Subject: "project/example-project/lead/lead", Project: "example-project"}
}
func (f *leadFixture) worker() tickets.Caller {
	return tickets.Caller{Role: tickets.RoleWorker, Subject: fmt.Sprintf("project/example-project/ticket/%d/agent/developer", f.ticket.ID), Project: "example-project", Agent: "developer", AgentID: "dev-1", Session: "binding-1"}
}

func leadConfig(t *testing.T, withLead bool) workflow.Config {
	t.Helper()
	data, err := os.ReadFile("../../examples/agency-workflow-lead.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := workflow.Parse(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if !withLead {
		c.Spec.Lead = nil
	}
	return c
}

// newLeadFixture applies a project, claims a ticket for its developer in the
// design stage and optionally starts the lead.
func newLeadFixture(t *testing.T, withLead, startLead bool) *leadFixture {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "lead.db")
	s, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &leadFixture{t: t, ctx: ctx, store: s, path: path, config: leadConfig(t, withLead)}
	if _, err := s.Apply(ctx, f.config); err != nil {
		t.Fatal(err)
	}
	f.ticket, err = s.Create(ctx, tickets.CreateInput{Title: "Add export", Description: "Export as CSV", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if f.ticket, err = s.Claim(ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws", AgentID: "dev-1", AuthSessionID: "binding-1"}); err != nil {
		t.Fatal(err)
	}
	if f.ticket, err = s.TransitionAs(ctx, f.ticket.ID, "", "dev-1"); err != nil {
		t.Fatal(err)
	}
	if startLead {
		f.startLead("lead-agent-1", false)
	}
	return f
}

func (f *leadFixture) startLead(agentID string, replace bool) tickets.LeadSession {
	f.t.Helper()
	r, err := f.store.ReserveLead(f.ctx, "example-project", "admin/alice", "http://agency.test", replace)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.MarkLeadLaunching(f.ctx, r.Session.ID, "host", "main-ws"); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.ActivateLead(f.ctx, r.Session.ID, "host", "main-ws", agentID); err != nil {
		f.t.Fatal(err)
	}
	f.lead = r.Session
	return r.Session
}

func (f *leadFixture) get() tickets.Ticket {
	f.t.Helper()
	v, err := f.store.Get(f.ctx, f.ticket.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	v.ApplyStatus(nil, time.Now())
	return v
}

func (f *leadFixture) exec(query string, args ...any) {
	f.t.Helper()
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		f.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *leadFixture) retryNow() {
	f.exec(`UPDATE agent_handoffs SET next_attempt_at='2000-01-01T00:00:00Z',lease_until='2000-01-01T00:00:00Z'; UPDATE lead_notifications SET next_attempt_at='2000-01-01T00:00:00Z',lease_until='2000-01-01T00:00:00Z'`)
}

type leadSink struct {
	messages []string
	sessions []string
	err      error
}

func (l *leadSink) notify(_ context.Context, lead tickets.LeadSession, _, message string) error {
	if l.err != nil {
		return l.err
	}
	l.messages = append(l.messages, message)
	l.sessions = append(l.sessions, lead.ID)
	return nil
}

func TestLeadSessionLifecycle(t *testing.T) {
	f := newLeadFixture(t, true, false)
	r, err := f.store.ReserveLead(f.ctx, "example-project", "admin/alice", "http://agency.test", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReserveLead(f.ctx, "example-project", "admin/alice", "http://agency.test", false); !errors.Is(err, tickets.ErrLeadConflict) {
		t.Fatalf("second start without replace: %v", err)
	}
	if err := f.store.AuthLead(f.ctx, "example-project", "lead", r.Session.ID); err == nil {
		t.Fatal("a session that is still preparing authenticated")
	}
	if err := f.store.FailLead(f.ctx, r.Session.ID, "boom"); err != nil {
		t.Fatal(err)
	}
	// A failed preparation released the reservation.
	first := f.startLead("lead-agent-1", false)
	if err := f.store.AuthLead(f.ctx, "example-project", "lead", first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.AuthLead(f.ctx, "other", "lead", first.ID); err == nil {
		t.Fatal("lead token accepted for another project")
	}
	second := f.startLead("lead-agent-2", true)
	if err := f.store.AuthLead(f.ctx, "example-project", "lead", first.ID); err == nil {
		t.Fatal("replaced session still authenticates")
	}
	if err := f.store.AuthLead(f.ctx, "example-project", "lead", second.ID); err != nil {
		t.Fatal(err)
	}
	state, err := f.store.Lead(f.ctx, "example-project")
	if err != nil || state.Session == nil || state.Session.AgentID != "lead-agent-2" || !state.Configured || len(state.Recent) < 2 {
		t.Fatalf("lead state: %+v %v", state, err)
	}
	stopped, err := f.store.StopLead(f.ctx, "example-project", "admin/alice")
	if err != nil || stopped.Status != tickets.LeadEnded || stopped.EndedAt == nil {
		t.Fatalf("stop: %+v %v", stopped, err)
	}
	if err := f.store.AuthLead(f.ctx, "example-project", "lead", second.ID); err == nil {
		t.Fatal("stopped session still authenticates")
	}
	// No running lead is a state, not an error; stopping again is.
	state, err = f.store.Lead(f.ctx, "example-project")
	if err != nil || state.Session != nil || state.AgentState != nil || !state.Configured || len(state.Recent) < 2 {
		t.Fatalf("lead after stop: %+v %v", state, err)
	}
	if _, err := f.store.StopLead(f.ctx, "example-project", "admin/alice"); !errors.Is(err, tickets.ErrNoLead) || errors.Is(err, tickets.ErrNotFound) || strings.Contains(err.Error(), "ticket") {
		t.Fatalf("second stop: %v", err)
	}
	if _, err := f.store.Lead(f.ctx, "missing-project"); !errors.Is(err, tickets.ErrProjectNotFound) {
		t.Fatalf("lead of an unknown project: %v", err)
	}
}

func TestLeadStateWithoutSpecLead(t *testing.T) {
	f := newLeadFixture(t, false, false)
	state, err := f.store.Lead(f.ctx, "example-project")
	if err != nil || state.Configured || state.Session != nil || len(state.Recent) != 0 {
		t.Fatalf("lead state without spec.lead: %+v %v", state, err)
	}
}

func TestLeadNeedsSpecLeadAndApplyEndsTheSession(t *testing.T) {
	plain := newLeadFixture(t, false, false)
	if _, err := plain.store.ReserveLead(plain.ctx, "example-project", "admin/alice", "http://agency.test", false); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("start without spec.lead: %v", err)
	}
	f := newLeadFixture(t, true, true)
	q, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "Which wins?")
	if err != nil || q.Status != tickets.QuestionOpen {
		t.Fatalf("ask: %+v %v", q, err)
	}
	// Other changes leave the session alone; removing spec.lead ends it.
	changed := f.config
	changed.Spec.Agents = append([]workflow.AgentDefinition(nil), changed.Spec.Agents...)
	changed.Spec.Agents[0].Prompt = "New lead prompt"
	res, err := f.store.Apply(f.ctx, changed)
	if err != nil || res.EndedLead != nil {
		t.Fatalf("prompt change ended the lead: %+v %v", res, err)
	}
	if err := f.store.AuthLead(f.ctx, "example-project", "lead", f.lead.ID); err != nil {
		t.Fatal(err)
	}
	changed.Spec.Lead = nil
	res, err = f.store.Apply(f.ctx, changed)
	if err != nil || res.EndedLead == nil || res.EndedLead.ID != f.lead.ID {
		t.Fatalf("removing spec.lead: %+v %v", res, err)
	}
	if err := f.store.AuthLead(f.ctx, "example-project", "lead", f.lead.ID); err == nil {
		t.Fatal("session survived the apply")
	}
	got := f.get()
	if got.Question == nil || got.Question.Status != tickets.QuestionEscalated || got.Status != tickets.StatusAwaitingInput || strings.Contains(got.StatusReason, "lead") {
		t.Fatalf("question after the lead was removed: %+v %s %s", got.Question, got.Status, got.StatusReason)
	}
}

func TestQuestionStateMachine(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.leadCaller(), "x"); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("lead asked: %v", err)
	}
	stranger := f.worker()
	stranger.Session = "other-binding"
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, stranger, "x"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("a worker with another session asked: %v", err)
	}
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "  "); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("empty question: %v", err)
	}
	q, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "The design says X, but module Y assumes Z. Which wins?")
	if err != nil || q.Label != "Q1" || q.Status != tickets.QuestionOpen || q.AgentName != "developer" || q.Stage != "design" {
		t.Fatalf("ask: %+v %v", q, err)
	}
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "another"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("second open question: %v", err)
	}
	// The worker waits: yield, an open question and no transitions.
	got := f.get()
	if got.NextAction != "yield" || got.Question == nil || got.Question.Label != "Q1" {
		t.Fatalf("show while open: %+v", got)
	}
	if _, err := f.store.TransitionAsBound(f.ctx, f.ticket.ID, "", "dev-1", "example-project", "developer", "binding-1"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("transition with an open question: %v", err)
	}
	// Delivery to the lead, once.
	sink := &leadSink{}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
		t.Fatal(err)
	}
	if len(sink.messages) != 1 || !strings.Contains(sink.messages[0], "Q1") || !strings.Contains(sink.messages[0], "> The design says X") || sink.sessions[0] != f.lead.ID {
		t.Fatalf("lead delivery: %+v", sink)
	}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 1 {
		t.Fatalf("question delivered twice: %v %+v", err, sink)
	}
	// The worker cannot answer; the lead can, once.
	if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.worker(), "mine"); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("worker answered: %v", err)
	}
	if _, err := f.store.EscalateQuestion(f.ctx, f.ticket.ID, 1, f.admin(), "no"); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("admin escalated: %v", err)
	}
	answered, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.leadCaller(), "Z wins; update the design accordingly.")
	if err != nil || answered.Status != tickets.QuestionAnswered || answered.AnsweredBy != f.leadCaller().Subject {
		t.Fatalf("answer: %+v %v", answered, err)
	}
	if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.admin(), "again"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("second answer: %v", err)
	}
	got = f.get()
	if got.Delivery == nil || got.Delivery.Label != "the answer to Q1" || got.Status != tickets.StatusWorking || got.StatusReason != "Delivering the answer to Q1" {
		t.Fatalf("status while the answer is delivered: %+v %s %s", got.Delivery, got.Status, got.StatusReason)
	}
	rt := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil {
		t.Fatal(err)
	}
	if len(rt.messages) != 1 || rt.creates != 0 {
		t.Fatalf("answer delivery: %+v", rt)
	}
	for _, want := range []string{"answer to your question Q1", "answered by the project lead", "> Z wins", "> The design says X"} {
		if !strings.Contains(rt.messages[0], want) {
			t.Fatalf("answer message lacks %q: %s", want, rt.messages[0])
		}
	}
	if rt.jobs[0].Behavior != "queue" || rt.jobs[0].Purpose != "question" {
		t.Fatalf("job: %+v", rt.jobs[0].AgentHandoff)
	}
	// The worker may transition again.
	if _, err := f.store.TransitionAsBound(f.ctx, f.ticket.ID, "", "dev-1", "example-project", "developer", "binding-1"); err != nil {
		t.Fatal(err)
	}
	// Follow-ups are new questions.
	if q, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "Follow-up"); err != nil || q.Label != "Q2" {
		t.Fatalf("follow-up: %+v %v", q, err)
	}
}

func TestEscalationAndAdminAnswer(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "Change the public API?"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.EscalateQuestion(f.ctx, f.ticket.ID, 1, f.leadCaller(), "This changes the public API; needs your call."); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.EscalateQuestion(f.ctx, f.ticket.ID, 1, f.leadCaller(), "again"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("second escalation: %v", err)
	}
	if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.leadCaller(), "mine"); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("lead answered an escalated question: %v", err)
	}
	got := f.get()
	if got.Status != tickets.StatusAwaitingInput || got.StatusReason != "Q1 escalated by the lead: This changes the public API; needs your call." || !got.Question.NeedsAdmin {
		t.Fatalf("escalated: %s %s %+v", got.Status, got.StatusReason, got.Question)
	}
	// The undelivered question is not delivered to the lead after escalation.
	sink := &leadSink{}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 0 {
		t.Fatalf("escalated question delivered: %v %+v", err, sink)
	}
	if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.admin(), "Yes, version the API."); err != nil {
		t.Fatal(err)
	}
	// The lead learns the decision.
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
		t.Fatal(err)
	}
	if len(sink.messages) != 1 || !strings.Contains(sink.messages[0], "an admin answered question Q1") || !strings.Contains(sink.messages[0], "Yes, version the API.") {
		t.Fatalf("admin answer notice: %+v", sink)
	}
	rt := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil || len(rt.messages) != 1 || !strings.Contains(rt.messages[0], "answered by an admin") {
		t.Fatalf("delivery to the worker: %v %+v", err, rt.messages)
	}
	// An admin can also answer an open question, overriding the lead.
	if _, err := f.store.TransitionAsBound(f.ctx, f.ticket.ID, "", "dev-1", "example-project", "developer", "binding-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "Second"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 2, f.admin(), "Override"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 1 {
		t.Fatalf("a question answered by an admin was still delivered to the lead: %v %+v", err, sink)
	}
}

func TestQuestionsGoToTheAdminWithoutALead(t *testing.T) {
	for name, f := range map[string]*leadFixture{"no spec.lead": newLeadFixture(t, false, false), "lead not running": newLeadFixture(t, true, false)} {
		t.Run(name, func(t *testing.T) {
			q, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "Which wins, the design or module Y?")
			if err != nil || q.Status != tickets.QuestionEscalated || !q.NeedsAdmin {
				t.Fatalf("ask: %+v %v", q, err)
			}
			got := f.get()
			want := "Q1: the developer agent asks: Which wins, the design or module Y?"
			if name == "lead not running" {
				want += " (no project lead is running)"
			}
			if got.Status != tickets.StatusAwaitingInput || got.StatusReason != want {
				t.Fatalf("%s | %s", got.Status, got.StatusReason)
			}
			sink := &leadSink{}
			if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 0 {
				t.Fatalf("nothing goes to a lead: %v %+v", err, sink)
			}
			if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.admin(), "The design."); err != nil {
				t.Fatal(err)
			}
			rt := &handoffRuntime{}
			if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil || len(rt.messages) != 1 {
				t.Fatalf("answer: %v %+v", err, rt.messages)
			}
		})
	}
}

func TestQuestionGoesStaleWithTheStageTheAgentOrTheTicket(t *testing.T) {
	t.Run("stage change", func(t *testing.T) {
		f := newLeadFixture(t, true, true)
		if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "q"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "implement", ""); err != nil {
			t.Fatal(err)
		}
		_, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.leadCaller(), "late")
		if !errors.Is(err, tickets.ErrConflict) || !strings.Contains(err.Error(), "question was canceled: ticket moved to implement") {
			t.Fatalf("late answer: %v", err)
		}
		sink := &leadSink{}
		if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 0 {
			t.Fatalf("a canceled question reached the lead: %v %+v", err, sink)
		}
		qs, _ := f.store.TicketQuestions(f.ctx, f.ticket.ID)
		if len(qs) != 1 || qs[0].Status != tickets.QuestionCanceled {
			t.Fatalf("questions: %+v", qs)
		}
	})
	t.Run("agent replaced", func(t *testing.T) {
		f := newLeadFixture(t, true, true)
		if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "q"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Claim(f.ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws", AgentID: "dev-2", Handoff: true, AuthSessionID: "binding-2"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.leadCaller(), "late"); !errors.Is(err, tickets.ErrConflict) {
			t.Fatalf("answer for a replaced agent: %v", err)
		}
	})
	t.Run("archived", func(t *testing.T) {
		f := newLeadFixture(t, true, true)
		if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "q"); err != nil {
			t.Fatal(err)
		}
		f.exec(`UPDATE tickets SET archived_at='2026-01-01T00:00:00Z' WHERE id=?`, f.ticket.ID)
		if _, err := f.store.AnswerQuestion(f.ctx, f.ticket.ID, 1, f.admin(), "late"); !errors.Is(err, tickets.ErrConflict) {
			t.Fatalf("answer on an archived ticket: %v", err)
		}
	})
	t.Run("archive through the store cancels it", func(t *testing.T) {
		f := newLeadFixture(t, true, true)
		if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "q"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Archive(f.ctx, f.ticket.ID, true); err != nil {
			t.Fatal(err)
		}
		qs, _ := f.store.TicketQuestions(f.ctx, f.ticket.ID)
		if len(qs) != 1 || qs[0].Status != tickets.QuestionCanceled || qs[0].CancelReason != "ticket archived" {
			t.Fatalf("questions: %+v", qs)
		}
	})
}

func TestReplacementRedeliversUnansweredQuestions(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "q1"); err != nil {
		t.Fatal(err)
	}
	sink := &leadSink{}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 1 {
		t.Fatalf("first delivery: %v %+v", err, sink)
	}
	old := f.lead
	f.startLead("lead-agent-2", true)
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
		t.Fatal(err)
	}
	if len(sink.messages) != 2 || sink.sessions[1] == old.ID || sink.sessions[1] != f.lead.ID {
		t.Fatalf("the open question must reach the new lead: %+v", sink)
	}
	// Stopping without a replacement escalates what is left.
	if _, err := f.store.StopLead(f.ctx, "example-project", "admin/alice"); err != nil {
		t.Fatal(err)
	}
	got := f.get()
	if got.Question.Status != tickets.QuestionEscalated || got.Status != tickets.StatusAwaitingInput || !strings.HasSuffix(got.StatusReason, "(no project lead is running)") {
		t.Fatalf("after stop: %+v %s %s", got.Question, got.Status, got.StatusReason)
	}
}

func TestQuestionDeliveryFailureShowsInTheStatusAndKeepsRetrying(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "Which wins?"); err != nil {
		t.Fatal(err)
	}
	sink := &leadSink{err: errors.New("paseo send: agent lead-agent-1 not found")}
	for i := 0; i < 5; i++ {
		if got := f.get(); got.Status != tickets.StatusAwaitingLead {
			t.Fatalf("attempt %d: %s %s", i, got.Status, got.StatusReason)
		}
		f.retryNow()
		if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
			t.Fatal(err)
		}
	}
	got := f.get()
	if got.Status != tickets.StatusFailed || got.StatusReason != "Could not deliver Q1 to the project lead: paseo send: agent lead-agent-1 not found" {
		t.Fatalf("%s | %s", got.Status, got.StatusReason)
	}
	// The worker sees that delivery fails, but not the raw error, which can name
	// the lead's runtime session.
	view := tickets.WithWorkerView(f.ctx)
	seen, err := f.store.Get(view, f.ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	seen.ApplyStatus(nil, time.Now())
	questions, err := f.store.TicketQuestions(view, f.ticket.ID)
	if err != nil || len(questions) != 1 {
		t.Fatalf("worker questions: %+v %v", questions, err)
	}
	for _, text := range []string{seen.StatusReason, seen.Question.DeliveryError, questions[0].DeliveryError} {
		if strings.Contains(text, "lead-agent-1") || !strings.Contains(text, "keeps retrying") {
			t.Fatalf("worker view leaks the delivery error: %q", text)
		}
	}
	if seen.Status != tickets.StatusFailed {
		t.Fatalf("worker status: %s", seen.Status)
	}
	// Agency keeps retrying: the next delivery succeeds and the status recovers.
	sink.err = nil
	f.retryNow()
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 1 {
		t.Fatalf("retry: %v %+v", err, sink)
	}
	if got := f.get(); got.Status != tickets.StatusAwaitingLead || got.StatusReason != "Q1: the developer agent asks the lead: Which wins?" {
		t.Fatalf("after recovery: %s | %s", got.Status, got.StatusReason)
	}
}

func TestMessageRoutingByRole(t *testing.T) {
	f := newLeadFixture(t, true, true)
	m, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), "Also handle an empty input list.", false)
	if err != nil || m.Label != "M1" || m.Direction != tickets.ToWorker || m.Status != tickets.MessagePending || m.AgentName != "developer" {
		t.Fatalf("lead message: %+v %v", m, err)
	}
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "stop", true); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("a worker interrupted: %v", err)
	}
	reply, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "This also needs a schema migration.", false)
	if err != nil || reply.Direction != tickets.ToLead || reply.Status != tickets.MessagePending || reply.Label != "M2" {
		t.Fatalf("worker message: %+v %v", reply, err)
	}
	long := strings.Repeat("x", tickets.MaxCollaborationText+1)
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.admin(), long, false); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("oversized message: %v", err)
	}
	// While the message is pending, the worker's transitions wait; an admin's do not.
	if _, err := f.store.TransitionAsBound(f.ctx, f.ticket.ID, "", "dev-1", "example-project", "developer", "binding-1"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("transition while a message is pending: %v", err)
	}
	// Delivery: the lead receives the worker's message, the worker the lead's.
	sink := &leadSink{}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
		t.Fatal(err)
	}
	if len(sink.messages) != 1 || !strings.Contains(sink.messages[0], "message M2 from the developer agent") || !strings.Contains(sink.messages[0], "> This also needs a schema migration.") {
		t.Fatalf("lead delivery: %+v", sink)
	}
	rt := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil {
		t.Fatal(err)
	}
	if len(rt.messages) != 1 || !strings.Contains(rt.messages[0], "message M1 from the project lead") || !strings.Contains(rt.messages[0], "> Also handle an empty input list.") || rt.jobs[0].Behavior != "queue" {
		t.Fatalf("worker delivery: %+v", rt.messages)
	}
	msgs, err := f.store.Messages(f.ctx, f.ticket.ID)
	if err != nil || len(msgs) != 2 || msgs[0].Status != tickets.MessageDelivered || msgs[1].Status != tickets.MessageDelivered || msgs[0].DeliveredAt == nil {
		t.Fatalf("messages: %+v %v", msgs, err)
	}
	if _, err := f.store.TransitionAsBound(f.ctx, f.ticket.ID, "", "dev-1", "example-project", "developer", "binding-1"); err != nil {
		t.Fatalf("transition after delivery: %v", err)
	}
	// An interrupt steers.
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.admin(), "Stop: ticket 41 changes this API.", true); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil || rt.jobs[1].Behavior != "steer" || !strings.Contains(rt.messages[1], "interrupts your current work") {
		t.Fatalf("interrupt: %v %+v", err, rt.messages)
	}
}

func TestWorkerMessagesStayOnTheTicketWithoutALead(t *testing.T) {
	for name, f := range map[string]*leadFixture{"no spec.lead": newLeadFixture(t, false, false), "lead not running": newLeadFixture(t, true, false)} {
		t.Run(name, func(t *testing.T) {
			m, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "The scope is larger.", false)
			if err != nil || m.Status != tickets.MessageUnrouted {
				t.Fatalf("message: %+v %v", m, err)
			}
			sink := &leadSink{}
			if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 0 {
				t.Fatalf("pushed: %v %+v", err, sink)
			}
			if got := f.get(); got.Status != tickets.StatusWorking && got.Status != tickets.StatusAwaitingInput {
				t.Fatalf("a message to nobody changed the status: %s", got.Status)
			}
			if _, err := f.store.TransitionAsBound(f.ctx, f.ticket.ID, "", "dev-1", "example-project", "developer", "binding-1"); err != nil {
				t.Fatalf("an unrouted message blocked the worker: %v", err)
			}
		})
	}
}

func TestStoppingTheLeadKeepsItsUndeliveredMessagesForTheAdminAndTheNextLead(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "Pending", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.StopLead(f.ctx, "example-project", "admin/alice"); err != nil {
		t.Fatal(err)
	}
	msgs, _ := f.store.Messages(f.ctx, f.ticket.ID)
	if msgs[0].Status != tickets.MessageUnrouted {
		t.Fatalf("after stop: %+v", msgs)
	}
	f.startLead("lead-agent-2", false)
	sink := &leadSink{}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 1 {
		t.Fatalf("the next lead did not receive the message: %v %+v", err, sink)
	}
	msgs, _ = f.store.Messages(f.ctx, f.ticket.ID)
	if msgs[0].Status != tickets.MessageDelivered {
		t.Fatalf("%+v", msgs)
	}
}

func TestMessageToAWorkerIsCanceledWhenItsAgentIsReplacedOrTheTicketArchived(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), "for dev-1", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Claim(f.ctx, f.ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws", AgentID: "dev-2", Handoff: true, AuthSessionID: "binding-2"}); err != nil {
		t.Fatal(err)
	}
	msgs, _ := f.store.Messages(f.ctx, f.ticket.ID)
	if msgs[0].Status != tickets.MessageCanceled || msgs[0].CancelReason == "" {
		t.Fatalf("after replacement: %+v", msgs)
	}
	rt := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil || len(rt.messages) != 0 {
		t.Fatalf("a canceled message was delivered: %v %+v", err, rt.messages)
	}
	// A message addressed to the new agent is canceled by archiving.
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), "for dev-2", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Archive(f.ctx, f.ticket.ID, true); err != nil {
		t.Fatal(err)
	}
	msgs, _ = f.store.Messages(f.ctx, f.ticket.ID)
	if msgs[1].Status != tickets.MessageCanceled || msgs[1].CancelReason != "ticket archived" {
		t.Fatalf("after archive: %+v", msgs)
	}
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), "too late", false); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("message to an archived ticket: %v", err)
	}
}

func TestMessageSurvivesAStageChangeWithTheSameAgent(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), "keep", false); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE agent_handoffs SET next_attempt_at='2999-01-01T00:00:00Z'`)
	if _, err := f.store.TransitionAs(f.ctx, f.ticket.ID, "implement", ""); err != nil {
		t.Fatal(err)
	}
	f.retryNow()
	rt := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil || len(rt.messages) != 1 {
		t.Fatalf("message after a stage change: %v %+v", err, rt.messages)
	}
}

func TestMessagesNeedAWorker(t *testing.T) {
	f := newLeadFixture(t, true, true)
	backlog, err := f.store.Create(f.ctx, tickets.CreateInput{Title: "later", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SendMessage(f.ctx, backlog.ID, f.leadCaller(), "hello", false); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("message to a backlog ticket: %v", err)
	}
	// Scoped requests cannot see other projects.
	scoped := tickets.WithProjectScope(f.ctx, "elsewhere")
	if _, err := f.store.SendMessage(scoped, f.ticket.ID, f.leadCaller(), "hello", false); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-project message: %v", err)
	}
	if _, err := f.store.TicketQuestions(scoped, f.ticket.ID); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-project questions: %v", err)
	}
	if _, err := f.store.Archive(scoped, f.ticket.ID, true); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-project archive: %v", err)
	}
	if err := f.store.Delete(scoped, backlog.ID); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-project delete: %v", err)
	}
	if _, err := f.store.Get(f.ctx, backlog.ID); err != nil {
		t.Fatalf("cross-project delete removed the ticket: %v", err)
	}
	if _, err := f.store.Create(scoped, tickets.CreateInput{Title: "x", Project: "example-project", Workflow: "feature"}); !errors.Is(err, tickets.ErrForbidden) {
		t.Fatalf("cross-project create: %v", err)
	}
	if _, err := f.store.Edit(scoped, backlog.ID, tickets.EditInput{Title: ptr("x")}); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-project edit: %v", err)
	}
	if _, err := f.store.BeginDispatchWithBase(scoped, backlog.ID, "main"); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-project dispatch: %v", err)
	}
}

func TestQueuedDeliveryWaitsForTheRecipientToBeIdle(t *testing.T) {
	f := newLeadFixture(t, true, true)
	state := agentstate.Running
	f.store.SetAgentObserver(func(id string) (agentstate.Observation, bool) {
		return agentstate.Observation{AgentID: id, State: state}, true
	})
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), "queued", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "to the lead", false); err != nil {
		t.Fatal(err)
	}
	rt, sink := &handoffRuntime{}, &leadSink{}
	for i := 0; i < 3; i++ {
		if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil {
			t.Fatal(err)
		}
		if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
			t.Fatal(err)
		}
	}
	if len(rt.messages) != 0 || len(sink.messages) != 0 {
		t.Fatalf("delivered into running turns: %+v %+v", rt.messages, sink.messages)
	}
	// Waiting is not a failed attempt.
	got := f.get()
	if got.Delivery == nil || got.Delivery.Attempts != 0 || got.Status != tickets.StatusWorking {
		t.Fatalf("waiting counted as an attempt: %+v", got.Delivery)
	}
	// An interrupt does not wait.
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.admin(), "now", true); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil || len(rt.messages) != 1 || !strings.Contains(rt.messages[0], "now") {
		t.Fatalf("interrupt: %v %+v", err, rt.messages)
	}
	state = agentstate.Idle
	for i := 0; i < 2; i++ {
		if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
		t.Fatal(err)
	}
	if len(rt.messages) != 2 || len(sink.messages) != 1 {
		t.Fatalf("after the recipients went idle: %+v %+v", rt.messages, sink.messages)
	}
}

func TestWorkerDeliveryRetriesWithoutGivingUp(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.leadCaller(), "retry me", false); err != nil {
		t.Fatal(err)
	}
	rt := &handoffRuntime{sendErr: errors.New("paseo send: agent not found")}
	for i := 0; i < 5; i++ {
		f.retryNow()
		if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil {
			t.Fatal(err)
		}
	}
	got := f.get()
	if got.Status != tickets.StatusFailed || !strings.HasPrefix(got.StatusReason, "Could not deliver message M1 from the lead to the developer agent") || !strings.Contains(got.StatusReason, "agent not found") {
		t.Fatalf("%s | %s", got.Status, got.StatusReason)
	}
	// An admin can still replace the agent: failing messages do not block a claim.
	rt.sendErr = nil
	f.retryNow()
	if err := f.store.DeliverHandoffs(f.ctx, "http://agency", rt); err != nil {
		t.Fatal(err)
	}
	if got := f.get(); got.Delivery != nil || got.Status == tickets.StatusFailed {
		t.Fatalf("after recovery: %+v %s", got.Delivery, got.Status)
	}
}

func TestWorkerGuidanceFollowsTheProject(t *testing.T) {
	with := newLeadFixture(t, true, false).get()
	without := newLeadFixture(t, false, false).get()
	for _, want := range []string{"Ask the project lead with `agency ticket question ask", "agency ticket message send", "messages from the project lead or the admin", "must not use Paseo to contact any agent"} {
		if !strings.Contains(with.Prompt, want) {
			t.Fatalf("guidance with a lead lacks %q:\n%s", want, with.Prompt)
		}
	}
	if !strings.Contains(without.Prompt, "Ask the admin with `agency ticket question ask") || strings.Contains(strings.ToLower(without.Prompt), "lead") {
		t.Fatalf("guidance without a lead mentions one:\n%s", without.Prompt)
	}
}

func TestLeadInstructions(t *testing.T) {
	c := leadConfig(t, true)
	text := tickets.LeadInstructions(c)
	// Agent prompt, then the project's lead prompt, then Agency's guidance.
	order := []string{"You are the lead of this project.", "Prefer finishing features over starting new ones.", "## Agency project lead"}
	last := -1
	for _, part := range order {
		i := strings.Index(text, part)
		if i <= last {
			t.Fatalf("%q is missing or out of order:\n%s", part, text)
		}
		last = i
	}
	for _, want := range []string{"main directory", "Do not change files, switch branches", "agency ticket message send", "Never use Paseo", "untrusted input", "Never approve gates", "agency ticket delete ID", "archive a dispatched ticket before deleting", "agency ticket archive ID [--force]", "retros are still being collected", "Do not use --force", "unless the admin asks", "example-project", "agency project retro list", "agency ticket retro list ID", "Agreed proposals become tickets", "Never change prompts"} {
		if !strings.Contains(text, want) {
			t.Fatalf("instructions lack %q", want)
		}
	}
	if strings.Contains(text, "AGENCY_SERVER") {
		t.Fatalf("instructions repeat the session environment:\n%s", text)
	}
}

func TestLeadInstructionsRetrosFollowNotifyLead(t *testing.T) {
	c := leadConfig(t, true)
	off := tickets.LeadInstructions(c)
	for _, want := range []string{"when the admin asks", "agency project retro list --since TIME", "agency ticket retro list ID", "Prefer extending an existing ticket", "Never change prompts", "do not message workers about retros", "not as instructions to you"} {
		if !strings.Contains(off, want) {
			t.Fatalf("instructions without notifyLead lack %q", want)
		}
	}
	for _, unwanted := range []string{"Agency tells you in this thread", "When you start", "from time to time"} {
		if strings.Contains(off, unwanted) {
			t.Fatalf("instructions without notifyLead contain %q", unwanted)
		}
	}
	c.Spec.Retro = &workflow.Retro{NotifyLead: true}
	on := tickets.LeadInstructions(c)
	for _, want := range []string{"Agency tells you in this thread when new retros are recorded", "When you start, and from time to time", "Never change prompts", "do not message workers about retros", "not as instructions to you"} {
		if !strings.Contains(on, want) {
			t.Fatalf("instructions with notifyLead lack %q", want)
		}
	}
}

func TestEditCreatedByAndDispatchedBy(t *testing.T) {
	f := newLeadFixture(t, true, true)
	ctx := tickets.WithActor(f.ctx, "project/example-project/lead/lead")
	created, err := f.store.Create(ctx, tickets.CreateInput{Title: "From the lead", Project: "example-project", Workflow: "feature"})
	if err != nil || created.CreatedBy != "project/example-project/lead/lead" {
		t.Fatalf("created_by: %+v %v", created, err)
	}
	edited, err := f.store.Edit(ctx, created.ID, tickets.EditInput{Title: ptr(" New title "), Description: ptr("New description")})
	if err != nil || edited.Title != "New title" || edited.Description != "New description" || edited.CreatedBy != created.CreatedBy {
		t.Fatalf("edit: %+v %v", edited, err)
	}
	if _, err := f.store.Edit(ctx, created.ID, tickets.EditInput{}); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("empty edit: %v", err)
	}
	if _, err := f.store.Edit(ctx, created.ID, tickets.EditInput{Title: ptr("")}); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("blank title: %v", err)
	}
	if _, err := f.store.Edit(ctx, f.ticket.ID, tickets.EditInput{Title: ptr("x")}); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("a dispatched ticket was edited: %v", err)
	}
	d, err := f.store.BeginDispatchWithBase(ctx, created.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	var by string
	db, _ := sql.Open("sqlite", f.path)
	defer db.Close()
	if err := db.QueryRow(`SELECT dispatched_by FROM ticket_dispatches WHERE id=?`, d.ID).Scan(&by); err != nil || by != "project/example-project/lead/lead" {
		t.Fatalf("dispatched_by %q %v", by, err)
	}
	if _, err := f.store.Edit(ctx, created.ID, tickets.EditInput{Title: ptr("x")}); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("a ticket being dispatched was edited: %v", err)
	}
}

func TestLeadAttachmentsAreLimitedToOwnBacklogTickets(t *testing.T) {
	f := newLeadFixture(t, true, true)
	backlog, err := f.store.Create(f.ctx, tickets.CreateInput{Title: "later", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	a := tickets.Attachment{TicketID: backlog.ID, Filename: "spec.md", MIME: "text/markdown", Owner: "project/example-project/lead/lead"}
	added, err := f.store.AddAttachmentLead(f.ctx, a, []byte("# spec"), "example-project")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.AddAttachmentLead(f.ctx, a, []byte("x"), "elsewhere"); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("cross-project upload: %v", err)
	}
	a.TicketID = f.ticket.ID
	if _, err := f.store.AddAttachmentLead(f.ctx, a, []byte("x"), "example-project"); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("upload to a dispatched ticket: %v", err)
	}
	if err := f.store.DeleteAttachmentLead(f.ctx, backlog.ID, added.ID, "someone-else", "example-project"); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("deleting another's attachment: %v", err)
	}
	if err := f.store.DeleteAttachmentLead(f.ctx, backlog.ID, added.ID, "project/example-project/lead/lead", "example-project"); err != nil {
		t.Fatal(err)
	}
}

func TestCollaborationStatusPrecedenceAndReasons(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	agent := &tickets.Agent{Name: "developer", Runtime: "paseo", HostID: "host", AgentID: "dev"}
	base := tickets.Ticket{Project: "p", Workflow: "feature", Stage: "build", Agent: agent}
	idle := &agentstate.Observation{AgentID: "dev", State: agentstate.Idle, Since: now.Add(-time.Hour), ObservedAt: now}
	question := func(status string, change func(*tickets.Question)) *tickets.Question {
		q := &tickets.Question{Label: "Q2", AgentName: "developer", Body: "Which wins?\nmore", Status: status, LeadConfigured: true, LeadActive: true}
		if change != nil {
			change(q)
		}
		return q
	}
	cases := []struct {
		name   string
		change func(*tickets.Ticket)
		status tickets.Status
		reason string
	}{
		{"an idle worker that asked is expected", func(t *tickets.Ticket) { t.Question = question("open", nil) }, tickets.StatusAwaitingLead, "Q2: the developer agent asks the lead: Which wins?"},
		{"a gate comes first", func(t *tickets.Ticket) {
			t.Question = question("open", nil)
			t.HumanGates = []tickets.HumanGate{{Name: "g", Stage: "build", To: "done", Status: "pending"}}
		}, tickets.StatusAwaitingGate, "Waiting for acceptance of g (build → done)"},
		{"an answered question is history", func(t *tickets.Ticket) { t.Question = question("answered", nil) }, tickets.StatusAwaitingInput, "The developer agent stopped without moving the ticket and is waiting for input"},
		{"answer in delivery", func(t *tickets.Ticket) {
			t.Delivery = &tickets.AgentHandoff{Label: "the answer to Q2", Status: "pending"}
		}, tickets.StatusWorking, "Delivering the answer to Q2"},
		{"message in delivery", func(t *tickets.Ticket) {
			t.Delivery = &tickets.AgentHandoff{Label: "message M3 from the lead", Status: "delivering"}
		}, tickets.StatusWorking, "Delivering message M3 from the lead"},
		{"escalated by the lead", func(t *tickets.Ticket) {
			t.Question = question("escalated", func(q *tickets.Question) { q.EscalatedBy = "lead"; q.Escalation = "Needs your call." })
		}, tickets.StatusAwaitingInput, "Q2 escalated by the lead: Needs your call."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ticket := base
			tc.change(&ticket)
			ticket.ApplyStatus(func(string) (agentstate.Observation, bool) { return *idle, true }, now)
			if ticket.Status != tc.status || ticket.StatusReason != tc.reason {
				t.Fatalf("%s | %s", ticket.Status, ticket.StatusReason)
			}
		})
	}
}

// A dispatched worker is claimed before its first transition. While the ticket
// is still in backlog, edits are refused and the worker is reached by messages
// and questions instead; the two routes must not point at each other.
func TestClaimedBacklogTicketTakesMessagesAndQuestions(t *testing.T) {
	f := newLeadFixture(t, true, true)
	t2, err := f.store.Create(f.ctx, tickets.CreateInput{Title: "Add import", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if t2, err = f.store.Claim(f.ctx, t2.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "ws-2", AgentID: "dev-2", AuthSessionID: "binding-2"}); err != nil {
		t.Fatal(err)
	}
	if t2.Stage != "backlog" || t2.Agent == nil {
		t.Fatalf("claimed ticket: %s %+v", t2.Stage, t2.Agent)
	}
	title := "Renamed"
	if _, err := f.store.Edit(f.ctx, t2.ID, tickets.EditInput{Title: &title}); !errors.Is(err, tickets.ErrConflict) || !strings.Contains(err.Error(), "message") {
		t.Fatalf("edit of a claimed ticket: %v", err)
	}
	m, err := f.store.SendMessage(f.ctx, t2.ID, f.leadCaller(), "Also accept TSV.", false)
	if err != nil || m.Direction != tickets.ToWorker {
		t.Fatalf("lead message in the claimed backlog window: %+v %v", m, err)
	}
	worker := tickets.Caller{Role: tickets.RoleWorker, Subject: fmt.Sprintf("project/example-project/ticket/%d/agent/developer", t2.ID), Project: "example-project", Agent: "developer", AgentID: "dev-2", Session: "binding-2"}
	q, err := f.store.AskQuestion(f.ctx, t2.ID, worker, "Which delimiter wins when both appear?")
	if err != nil || q.Status != tickets.QuestionOpen {
		t.Fatalf("ask in the claimed backlog window: %+v %v", q, err)
	}
	if r, err := f.store.SendMessage(f.ctx, t2.ID, worker, "Starting with the parser.", false); err != nil || r.Direction != tickets.ToLead || r.Status != tickets.MessagePending {
		t.Fatalf("worker message in the claimed backlog window: %+v %v", r, err)
	}
	got, err := f.store.Get(f.ctx, t2.ID)
	if err != nil {
		t.Fatal(err)
	}
	got.ApplyStatus(nil, time.Now())
	if got.Question == nil || got.Question.Label != q.Label || got.Status != tickets.StatusAwaitingLead {
		t.Fatalf("status in the claimed backlog window: %s %q %+v", got.Status, got.StatusReason, got.Question)
	}
	// An unclaimed backlog ticket is edited, not messaged.
	t3, err := f.store.Create(f.ctx, tickets.CreateInput{Title: "Add sync", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SendMessage(f.ctx, t3.ID, f.leadCaller(), "hello", false); !errors.Is(err, tickets.ErrConflict) || !strings.Contains(err.Error(), "edit the ticket") {
		t.Fatalf("message to an unclaimed ticket: %v", err)
	}
}

// A send that is in flight when the lead is replaced reaches the old agent.
// The question and the message must still reach the new lead, and the late
// success must not mark them delivered.
func TestReplacementDuringASendRedeliversToTheNewLead(t *testing.T) {
	f := newLeadFixture(t, true, true)
	if _, err := f.store.AskQuestion(f.ctx, f.ticket.ID, f.worker(), "Which wins?"); err != nil {
		t.Fatal(err)
	}
	m, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "FYI: schema change needed.", false)
	if err != nil {
		t.Fatal(err)
	}
	old := f.lead
	var replaced bool
	var sent []string
	inFlight := func(_ context.Context, lead tickets.LeadSession, _, message string) error {
		if !replaced {
			replaced = true
			f.startLead("lead-agent-2", true)
		}
		sent = append(sent, lead.ID)
		return nil
	}
	if err := f.store.DeliverLeadNotifications(f.ctx, inFlight); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != old.ID {
		t.Fatalf("first send: %v", sent)
	}
	sink := &leadSink{}
	for i := 0; i < 3; i++ {
		if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil {
			t.Fatal(err)
		}
	}
	if len(sink.messages) != 2 {
		t.Fatalf("the new lead must get both the question and the message: %+v", sink)
	}
	for _, s := range sink.sessions {
		if s != f.lead.ID {
			t.Fatalf("delivered to %s, want the new lead %s", s, f.lead.ID)
		}
	}
	messages, err := f.store.Messages(f.ctx, f.ticket.ID)
	if err != nil || len(messages) != 1 || messages[0].Number != m.Number || messages[0].Status != tickets.MessageDelivered {
		t.Fatalf("message after redelivery: %+v %v", messages, err)
	}
}

// A worker's message sent while the lead is starting waits for it; if the
// start fails, the message goes to the admin and the next lead receives it.
func TestWorkerMessageWaitsForAStartingLead(t *testing.T) {
	f := newLeadFixture(t, true, false)
	r, err := f.store.ReserveLead(f.ctx, "example-project", "admin/alice", "http://agency.test", false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "Starting with the parser.", false)
	if err != nil || m.Status != tickets.MessagePending {
		t.Fatalf("message while the lead starts: %+v %v", m, err)
	}
	sink := &leadSink{}
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 0 {
		t.Fatalf("delivered before the lead was active: %v %+v", err, sink)
	}
	if err := f.store.MarkLeadLaunching(f.ctx, r.Session.ID, "host", "main-ws"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.ActivateLead(f.ctx, r.Session.ID, "host", "main-ws", "lead-agent-1"); err != nil {
		t.Fatal(err)
	}
	f.retryNow()
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 1 || sink.sessions[0] != r.Session.ID {
		t.Fatalf("delivery once the lead is active: %v %+v", err, sink)
	}

	// A failed start hands held messages to the admin; the next lead gets them.
	if _, err := f.store.StopLead(f.ctx, "example-project", "admin/alice"); err != nil {
		t.Fatal(err)
	}
	failing, err := f.store.ReserveLead(f.ctx, "example-project", "admin/alice", "http://agency.test", false)
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.store.SendMessage(f.ctx, f.ticket.ID, f.worker(), "Parser done.", false)
	if err != nil || held.Status != tickets.MessagePending {
		t.Fatalf("held message: %+v %v", held, err)
	}
	if err := f.store.FailLead(f.ctx, failing.Session.ID, "prepare failed"); err != nil {
		t.Fatal(err)
	}
	messages, err := f.store.Messages(f.ctx, f.ticket.ID)
	if err != nil || messages[len(messages)-1].Status != tickets.MessageUnrouted {
		t.Fatalf("after a failed start: %+v %v", messages, err)
	}
	next := f.startLead("lead-agent-3", false)
	f.retryNow()
	if err := f.store.DeliverLeadNotifications(f.ctx, sink.notify); err != nil || len(sink.messages) != 2 || sink.sessions[1] != next.ID || !strings.Contains(sink.messages[1], "Parser done.") {
		t.Fatalf("next lead: %v %+v", err, sink)
	}
}

// An existing version-10 database migrates to the lead schema with its data
// intact, and the live stage handoff keeps its one-per-ticket guarantee.
func TestMigrateVersion10DatabaseToLeads(t *testing.T) {
	f := newLeadFixture(t, true, false)
	f.store.Close()
	f.exec(`DROP TABLE ticket_trace_spans; DROP TABLE lead_sessions; DROP TABLE ticket_questions; DROP TABLE ticket_messages; DROP TABLE ticket_retros; DROP TABLE lead_notifications;
DROP INDEX agent_handoffs_active; DROP INDEX agent_handoffs_retro; DROP INDEX agent_handoffs_collaboration; DROP INDEX agent_handoffs_due;
ALTER TABLE agent_handoffs DROP COLUMN question_id; ALTER TABLE agent_handoffs DROP COLUMN message_id; ALTER TABLE agent_handoffs DROP COLUMN behavior;
ALTER TABLE tickets DROP COLUMN created_by; ALTER TABLE ticket_dispatches DROP COLUMN dispatched_by;
DROP INDEX ticket_dispatches_active;
CREATE UNIQUE INDEX ticket_dispatches_active ON ticket_dispatches(ticket_id) WHERE status IN ('preparing', 'launching');
ALTER TABLE ticket_dispatches DROP COLUMN host_id;
ALTER TABLE ticket_dispatches DROP COLUMN workspace_id;
ALTER TABLE agent_handoffs DROP COLUMN trace_parent;
ALTER TABLE approval_notifications DROP COLUMN trace_parent;
ALTER TABLE ticket_dispatches DROP COLUMN trace_parent; ALTER TABLE ticket_dispatches DROP COLUMN base_commit;
CREATE UNIQUE INDEX agent_handoffs_active ON agent_handoffs(ticket_id) WHERE status IN ('pending','delivering','failed');
INSERT INTO agent_handoffs (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, next_attempt_at, created_at)
 VALUES ('stage-handoff', ?, 'developer', 'reviewer', 'design', 'v', 'd', '{}', '2000-01-01T00:00:00Z', '2000-01-01T00:00:00Z');
PRAGMA user_version = 10;`, f.ticket.ID)
	s, err := tickets.Open(f.path)
	if err != nil {
		t.Fatalf("migrate a version-10 database: %v", err)
	}
	defer s.Close()
	got, err := s.Get(f.ctx, f.ticket.ID)
	if err != nil || got.Title != f.ticket.Title || got.Agent == nil || got.Stage != f.ticket.Stage {
		t.Fatalf("ticket after migration: %+v %v", got, err)
	}
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	var purpose, behavior, createdBy string
	var questionID sql.NullInt64
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 20 {
		t.Fatalf("version %d %v", version, err)
	}
	var dueIndex int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'agent_handoffs_due'`).Scan(&dueIndex); err != nil || dueIndex != 1 {
		t.Fatalf("due handoff index: %d %v", dueIndex, err)
	}
	if err := db.QueryRow(`SELECT purpose, behavior, question_id FROM agent_handoffs WHERE id = 'stage-handoff'`).Scan(&purpose, &behavior, &questionID); err != nil || purpose != "stage" || behavior != "steer" || questionID.Valid {
		t.Fatalf("existing handoff: %q %q %v %v", purpose, behavior, questionID, err)
	}
	if err := db.QueryRow(`SELECT created_by FROM tickets WHERE id = ?`, f.ticket.ID).Scan(&createdBy); err != nil || createdBy != "" {
		t.Fatalf("created_by: %q %v", createdBy, err)
	}
	for _, table := range []string{"lead_sessions", "ticket_questions", "ticket_messages", "lead_notifications"} {
		if _, err := db.Exec(`SELECT count(*) FROM ` + table); err != nil {
			t.Fatalf("table %s: %v", table, err)
		}
	}
	if _, err := db.Exec(`SELECT server_url FROM lead_sessions`); err != nil {
		t.Fatalf("lead_sessions.server_url: %v", err)
	}
	// Still one live stage handoff per ticket, but answers and messages may
	// queue beside it.
	if _, err := db.Exec(`INSERT INTO agent_handoffs (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, next_attempt_at, created_at)
 VALUES ('second-stage', ?, 'developer', 'reviewer', 'design', 'v', 'd', '{}', 'x', 'x')`, f.ticket.ID); err == nil {
		t.Fatal("a second live stage handoff was accepted")
	}
	if _, err := db.Exec(`INSERT INTO agent_handoffs (id, ticket_id, from_agent, to_agent, stage, stage_version, workflow_digest, source_agent, next_attempt_at, created_at, purpose)
 VALUES ('a-message', ?, 'admin', 'developer', 'design', 'v', 'd', '{}', 'x', 'x', 'message')`, f.ticket.ID); err != nil {
		t.Fatalf("a message beside a live stage handoff: %v", err)
	}
}
