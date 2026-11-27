package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"agency/internal/agentstate"
	"agency/internal/github"
	"agency/internal/tickets"
	"agency/internal/workflow"
)

// retroFixture is the two-agent handoff fixture with retro collection on,
// moved to done: developer (design, implement, rework) and tester (testing).
func newRetroFixture(t *testing.T, enabled bool) handoffFixture {
	t.Helper()
	f := newHandoffFixture(t, false)
	c := f.config
	c.Spec.Retro = &workflow.Retro{Enabled: enabled, Prompt: "Say whether the design template fit."}
	if _, err := f.store.Apply(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	f.config = c
	return f
}

// finish moves the ticket developer → tester → developer → done, delivering
// the handoffs, so both agents have had a session.
func (f *handoffFixture) finish(t *testing.T) *handoffRuntime {
	t.Helper()
	ctx := context.Background()
	r := &handoffRuntime{}
	if _, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.TransitionAs(ctx, f.ticket.ID, "rework", "tester-session"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
		t.Fatal(err)
	}
	r.jobs, r.messages = nil, nil
	return r
}

func (f *handoffFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *handoffFixture) done(t *testing.T) tickets.Ticket {
	t.Helper()
	moved, err := f.store.TransitionAs(context.Background(), f.ticket.ID, "done", "developer-session")
	if err != nil || moved.Stage != "done" {
		t.Fatalf("done: %+v %v", moved, err)
	}
	return f.get(t)
}

func (f *handoffFixture) get(t *testing.T) tickets.Ticket {
	t.Helper()
	got, err := f.store.Get(context.Background(), f.ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	got.ApplyStatus(nil, time.Now())
	return got
}

func requestAgents(rs []tickets.RetroRequest) []string {
	var names []string
	for _, r := range rs {
		names = append(names, r.AgentName+":"+r.AgentID+":"+r.Status)
	}
	return names
}

func TestRetroRequestsGoToEachDistinctStageAgentSessionButNeverReviewers(t *testing.T) {
	f := newRetroFixture(t, true)
	f.finish(t)
	// Sessions that must not be asked: a reviewer, an unnamed row and another runtime.
	f.exec(t, `INSERT INTO ticket_agents (ticket_id, runtime, host_id, workspace_id, agent_id, claimed_at, name, auth_session_id, released_at) VALUES
 (?, 'paseo', 'host', 'workspace', 'reviewer-session', '2000-01-01T00:00:00Z', 'reviewer', 'rb', '2000-01-01T00:00:00Z'),
 (?, 'paseo', 'host', 'workspace', 'unnamed-session', '2000-01-01T00:00:00Z', '', 'ub', '2000-01-01T00:00:00Z'),
 (?, 'other', 'host', 'workspace', 'other-runtime', '2000-01-01T00:00:00Z', 'developer', 'ob', '2000-01-01T00:00:00Z'),
 (?, 'paseo', 'host', 'workspace', 'developer-second', '2000-01-01T00:00:00Z', 'developer', 'd2', '2000-01-01T00:00:00Z')`, f.ticket.ID, f.ticket.ID, f.ticket.ID, f.ticket.ID)
	got := f.done(t)
	want := []string{"developer:developer-session:pending", "tester:tester-session:pending", "developer:developer-second:pending"}
	if len(got.RetroRequests) != 3 {
		t.Fatalf("requests: %v", requestAgents(got.RetroRequests))
	}
	have := map[string]bool{}
	for _, name := range requestAgents(got.RetroRequests) {
		have[name] = true
	}
	for _, name := range want {
		if !have[name] {
			t.Fatalf("missing %s in %v", name, requestAgents(got.RetroRequests))
		}
	}
	if got.Stage != "done" || got.Status != tickets.StatusDone || got.StatusReason != "Asking 3 agents for a retro" {
		t.Fatalf("status: %s %q", got.Status, got.StatusReason)
	}
	// The requests are not stage handoffs: nothing yields and the handoff is the earlier one.
	if got.NextAction == "yield" || got.Handoff == nil || got.Handoff.Purpose == "retro" {
		t.Fatalf("a retro request looks like a stage handoff: %+v %q", got.Handoff, got.NextAction)
	}
	// Asking again, by the admin, adds nobody and returns the same requests.
	again, err := f.store.RequestRetros(context.Background(), f.ticket.ID)
	if err != nil || len(again) != 3 {
		t.Fatalf("ask again: %v %v", requestAgents(again), err)
	}
	var rows int
	f.countRetroRows(t, &rows)
	if rows != 3 {
		t.Fatalf("rows: %d", rows)
	}
}

func (f *handoffFixture) countRetroRows(t *testing.T, n *int) {
	t.Helper()
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT count(*) FROM agent_handoffs WHERE purpose = 'retro'`).Scan(n); err != nil {
		t.Fatal(err)
	}
}

func TestRetroRequestsAreNotQueuedWhenDisabledOrAbsent(t *testing.T) {
	for name, retro := range map[string]*workflow.Retro{"disabled": {Enabled: false, Prompt: "x"}, "absent": nil} {
		t.Run(name, func(t *testing.T) {
			f := newHandoffFixture(t, false)
			c := f.config
			c.Spec.Retro = retro
			if _, err := f.store.Apply(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			f.finish(t)
			got := f.done(t)
			var rows int
			f.countRetroRows(t, &rows)
			if rows != 0 || len(got.RetroRequests) != 0 || got.StatusReason != "" {
				t.Fatalf("rows=%d %+v %q", rows, got.RetroRequests, got.StatusReason)
			}
			// An explicit admin request still works.
			asked, err := f.store.RequestRetros(context.Background(), f.ticket.ID)
			if err != nil || len(asked) != 2 {
				t.Fatalf("admin request: %v %v", requestAgents(asked), err)
			}
		})
	}
}

func TestRetroRequestsAreDeliveredOnceToTheirOwnSessionsWithoutChangingTheTicket(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	before := f.done(t)
	r := &handoffRuntime{}
	sent := map[string]string{}
	r.onSend = func(a tickets.Agent) { sent[a.AgentID] = a.Name }
	for i := 0; i < 4; i++ {
		if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.messages) != 2 || r.creates != 0 || sent["developer-session"] != "developer" || sent["tester-session"] != "tester" {
		t.Fatalf("messages=%d creates=%d sent=%v", len(r.messages), r.creates, sent)
	}
	after := f.get(t)
	if after.Stage != "done" || after.Agent.AgentID != before.Agent.AgentID || len(after.Agents) != len(before.Agents) || after.StatusReason != "" {
		t.Fatalf("ticket changed: %+v", after)
	}
	for _, r := range after.RetroRequests {
		if r.Status != "sent" || r.Attempts != 1 {
			t.Fatalf("request: %+v", r)
		}
	}
	for _, m := range r.messages {
		for _, want := range []string{"Agency retro request ", `"Two agents" is done`, "Say whether the design template fit.", "Project instructions for this retro:",
			"Write an honest retrospective", "itself (its CLI, workflow, messages and guidance)", "Facts Agency recorded for this ticket:", "Stages: design", "implement", "testing 0s (tester)", "Not recorded by Agency: tool permission prompts and idle time.",
			"agency ticket retro submit", "end your turn without further work"} {
			if !strings.Contains(m, want) {
				t.Fatalf("message lacks %q:\n%s", want, m)
			}
		}
		if strings.Contains(m, "agency ticket show") {
			t.Fatalf("the message sends a released session to ticket show:\n%s", m)
		}
	}
	if !strings.Contains(r.messages[0], "the developer agent (stages design, implement and rework)") && !strings.Contains(r.messages[1], "the developer agent (stages design, implement and rework)") {
		t.Fatalf("recipient stages missing:\n%s", r.messages[0])
	}
}

func TestRetroRequestRedeliveryAfterAnExpiredLeaseKeepsTheRequestID(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	r := &handoffRuntime{sendErr: errors.New("connection lost")}
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
		t.Fatal(err)
	}
	retryNow(t, f.path)
	r.sendErr = nil
	for i := 0; i < 3; i++ {
		if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]int{}
	for _, j := range r.jobs {
		ids[j.ID]++
	}
	if len(ids) != 2 || len(r.jobs) != 3 {
		t.Fatalf("one request was sent twice with the same ID and the other once: %v", ids)
	}
}

func TestFailedRetroRequestsLeaveTheTicketInDoneAndAdminsCanAskAgain(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	r := &handoffRuntime{sendErr: errors.New("paseo: agent not found")}
	for i := 0; i < 3; i++ {
		retryNow(t, f.path)
		for j := 0; j < 2; j++ {
			if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := f.get(t)
	if got.Stage != "done" || got.Status != tickets.StatusDone || !strings.HasPrefix(got.StatusReason, "Retro request to the ") || !strings.Contains(got.StatusReason, "paseo: agent not found") || !strings.Contains(got.StatusReason, "and 1 more") {
		t.Fatalf("status: %s %q", got.Status, got.StatusReason)
	}
	for _, rq := range got.RetroRequests {
		if rq.Status != "failed" || rq.Attempts != 3 || rq.Error == "" {
			t.Fatalf("request: %+v", rq)
		}
	}
	r.sendErr = nil
	failedSends := len(r.messages)
	asked, err := f.store.RequestRetros(ctx, f.ticket.ID)
	if err != nil || len(asked) != 2 || asked[0].Status != "pending" || asked[0].Attempts != 0 {
		t.Fatalf("ask again: %+v %v", asked, err)
	}
	for i := 0; i < 2; i++ {
		if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
			t.Fatal(err)
		}
	}
	got = f.get(t)
	if got.StatusReason != "" || len(r.messages) != failedSends+2 {
		t.Fatalf("after retry: %q %d", got.StatusReason, len(r.messages))
	}
	// Requests that were sent are not asked a third time.
	if _, err := f.store.RequestRetros(ctx, f.ticket.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil || len(r.messages) != failedSends+2 {
		t.Fatalf("asked twice: %d %v", len(r.messages), err)
	}
}

func TestArchivingCancelsRetroRequestsAndStopsAsking(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	if _, err := f.store.Archive(ctx, f.ticket.ID, true); err != nil {
		t.Fatal(err)
	}
	r := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil || len(r.messages) != 0 {
		t.Fatalf("archived ticket was asked: %v %v", r.messages, err)
	}
	if _, err := f.store.RequestRetros(ctx, f.ticket.ID); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("request on archived: %v", err)
	}
	if _, err := f.store.AuthRetroAgent(ctx, f.ticket.ID, f.config.Metadata.Project, "tester", f.sessionBinding(t, "tester")); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("an archived ticket still accepts the asked session: %v", err)
	}
}

func TestRetroRequestsNeedADoneTicket(t *testing.T) {
	f := newRetroFixture(t, true)
	if _, err := f.store.RequestRetros(context.Background(), f.ticket.ID); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("ticket in implement: %v", err)
	}
	if _, err := f.store.RequestRetros(context.Background(), 9999); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("unknown ticket: %v", err)
	}
}

func (f *handoffFixture) sessionBinding(t *testing.T, name string) string {
	t.Helper()
	db, err := sql.Open("sqlite", f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var binding string
	if err := db.QueryRow(`SELECT auth_session_id FROM ticket_agents WHERE ticket_id = ? AND name = ? ORDER BY id DESC LIMIT 1`, f.ticket.ID, name).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	return binding
}

func TestAskedReleasedSessionMaySubmitARetroAndNothingElse(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	project := f.config.Metadata.Project
	tester := tickets.Caller{Role: tickets.RoleWorker, Subject: "project/" + project + "/ticket/1/agent/tester", Project: project, Agent: "tester", AgentID: "tester-session", Session: f.sessionBinding(t, "tester")}
	if _, err := f.store.AuthAgent(ctx, f.ticket.ID, project, "tester", tester.Session); err == nil {
		t.Fatal("the released session still owns the ticket")
	}
	if id, err := f.store.AuthRetroAgent(ctx, f.ticket.ID, project, "tester", tester.Session); err != nil || id != "tester-session" {
		t.Fatalf("auth: %s %v", id, err)
	}
	r, err := f.store.SubmitRetro(ctx, f.ticket.ID, tester, "The tester prompt omitted the test command.")
	if err != nil || r.Stage != "done" || r.AgentName != "tester" || r.AgentID != "tester-session" {
		t.Fatalf("submit: %+v %v", r, err)
	}
	got := f.get(t)
	for _, rq := range got.RetroRequests {
		if rq.AgentName == "tester" && (len(rq.Retros) != 1 || rq.Retros[0] != "R1") {
			t.Fatalf("answered request: %+v", rq)
		}
		if rq.AgentName == "developer" && len(rq.Retros) != 0 {
			t.Fatalf("developer did not answer: %+v", rq)
		}
	}
	// Not asked, not a stage agent, wrong session or wrong ID: no.
	for name, c := range map[string]tickets.Caller{
		"reviewer":      {Role: tickets.RoleWorker, Project: project, Agent: "reviewer", AgentID: "reviewer-session", Session: "rb"},
		"wrong session": {Role: tickets.RoleWorker, Project: project, Agent: "tester", AgentID: "tester-session", Session: "forged"},
		"wrong runtime": {Role: tickets.RoleWorker, Project: project, Agent: "tester", AgentID: "developer-session", Session: tester.Session},
		"other project": {Role: tickets.RoleWorker, Project: "other", Agent: "tester", AgentID: "tester-session", Session: tester.Session},
	} {
		if _, err := f.store.SubmitRetro(ctx, f.ticket.ID, c, "x"); !errors.Is(err, tickets.ErrAgentConflict) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// Workers never see the requests; the status reason still tells the story.
	view, err := f.store.Get(tickets.WithWorkerView(ctx), f.ticket.ID)
	if err != nil || view.RetroRequests != nil || view.RetroCount != nil {
		t.Fatalf("worker view: %+v %v", view.RetroRequests, err)
	}
	// The asked session gains no other access.
	if _, err := f.store.TransitionAsBound(ctx, f.ticket.ID, "rework", "tester-session", project, "tester", tester.Session); err == nil {
		t.Fatal("the asked session transitioned the ticket")
	}
}

func TestReleasedSessionWithoutARequestCannotSubmit(t *testing.T) {
	f := newRetroFixture(t, false)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	project := f.config.Metadata.Project
	c := tickets.Caller{Role: tickets.RoleWorker, Project: project, Agent: "tester", AgentID: "tester-session", Session: f.sessionBinding(t, "tester")}
	if _, err := f.store.SubmitRetro(ctx, f.ticket.ID, c, "x"); !errors.Is(err, tickets.ErrAgentConflict) {
		t.Fatalf("not asked: %v", err)
	}
}

func TestObservedAgentsIncludeRecipientsOfOutstandingRetroRequests(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	observed := func() map[string]bool {
		targets, err := f.store.ObservedAgents(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, target := range targets {
			out[target.AgentID] = true
		}
		return out
	}
	if got := observed(); !got["tester-session"] || !got["developer-session"] {
		t.Fatalf("outstanding requests are not observed: %v", got)
	}
	r := &handoffRuntime{}
	for i := 0; i < 2; i++ {
		if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
			t.Fatal(err)
		}
	}
	if got := observed(); got["tester-session"] || got["developer-session"] {
		t.Fatalf("delivered requests are still observed: %v", got)
	}
}

func TestQueuedRetroRequestWaitsWhileItsRecipientIsRunning(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	f.store.SetAgentObserver(func(id string) (agentstate.Observation, bool) {
		return agentstate.Observation{AgentID: id, State: agentstate.Running}, id == "developer-session"
	})
	r := &handoffRuntime{}
	for i := 0; i < 4; i++ {
		if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.messages) != 1 || r.jobs[0].ToAgent != "tester" {
		t.Fatalf("only the idle tester is asked while the developer runs: %d", len(r.messages))
	}
	f.store.SetAgentObserver(nil)
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil || len(r.messages) != 2 {
		t.Fatalf("developer after its turn: %d %v", len(r.messages), err)
	}
}

// A pull request merged into done sends the stage agent one message: the merge
// notice and the retro request. Without retros the merge notice is unchanged.
func TestMergeIntoDoneSendsOneCombinedMessageWhenRetrosAreEnabled(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		f := newPRFixture(t, 5)
		c := f.config
		w := c.Spec.Workflows["feature"]
		w.Stages = w.Stages[:2]
		c.Spec.Workflows["feature"] = w
		c.Spec.Retro = &workflow.Retro{Enabled: enabled}
		if _, err := f.store.Apply(f.ctx, c.Normalized()); err != nil {
			t.Fatal(err)
		}
		f.open()
		f.start()
		f.edit(func(o *github.Observation) { o.State, o.Merged, o.MergedBy = "MERGED", true, "alice" })
		f.poll()
		if f.ticket().Stage != "done" {
			t.Fatalf("stage: %s", f.ticket().Stage)
		}
		f.deliver()
		f.deliver()
		if len(f.rt.messages) != 1 {
			t.Fatalf("enabled=%v messages: %d", enabled, len(f.rt.messages))
		}
		m := f.rt.messages[0]
		if !strings.Contains(m, "was MERGED. Stop working on it") {
			t.Fatalf("merge notice missing:\n%s", m)
		}
		if enabled {
			if !strings.Contains(m, "Agency retro request ") || !strings.HasPrefix(m, "PR #7") {
				t.Fatalf("combined message:\n%s", m)
			}
			if strings.Contains(m, "The ticket is done; no further work is required") {
				t.Fatalf("the separate merge notification was sent too:\n%s", m)
			}
			if rs := f.ticket().RetroRequests; len(rs) != 1 || rs[0].Status != "sent" {
				t.Fatalf("requests: %+v", rs)
			}
		} else if strings.Contains(m, "retro") || len(f.ticket().RetroRequests) != 0 {
			t.Fatalf("retros disabled but asked:\n%s", m)
		}
	}
}

func TestRetroFactsSummarizeWhatAgencyRecorded(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	id := f.ticket.ID
	f.exec(t, `INSERT INTO transition_attempts (id, ticket_id, status, result, created_at) VALUES
 ('a1', ?, 'failed', '{"from":"implement","to":"testing","checks":[{"name":"go-test","status":"failed"},{"name":"lint","status":"passed"}]}', '2000-01-01T00:00:01Z'),
 ('a2', ?, 'failed', '{"from":"implement","to":"testing","checks":[{"name":"go-test","status":"failed"}]}', '2000-01-01T00:00:02Z');
INSERT INTO reviews (id, ticket_id, stage, stage_version, workflow_digest, stage_agent, status, round, max_rounds, base_commit, created_at) VALUES ('r1', ?, 'design', 'v', 'd', 'developer', 'approved', 2, 3, 'c', '2000-01-01T00:00:00Z');
INSERT INTO review_findings (review_id, number, reviewer, round_opened, severity, status, title, body) VALUES ('r1', 1, 'reviewer', 1, 'major', 'fixed', 't', 'b'), ('r1', 2, 'reviewer', 1, 'minor', 'dismissed', 't', 'b'), ('r1', 3, 'reviewer', 2, 'minor', 'fixed', 't', 'b');
INSERT INTO human_approvals (id, ticket_id, stage, stage_version, target, check_name, workflow_digest, agent, attempt_id, created_at, accepted_at) VALUES ('h1', ?, 'design', 'v', 'implement', 'design-approval', 'd', 'developer', 'a', '2000-01-01T00:00:00Z', '2000-01-01T02:05:00Z');
INSERT INTO ticket_questions (ticket_id, number, stage, stage_version, agent_name, ticket_agent_id, body, status, escalated_by, created_at, finished_at) VALUES
 (?, 1, 'design', 'v', 'developer', 1, 'q', 'answered', '', '2000-01-01T00:00:00Z', '2000-01-01T00:04:00Z'),
 (?, 2, 'implement', 'v', 'developer', 1, 'q', 'answered', 'lead', '2000-01-01T00:00:00Z', '2000-01-01T01:10:00Z');
INSERT INTO ticket_messages (ticket_id, number, stage, sender, direction, body, status, created_at) VALUES (?, 1, 'implement', 'admin/alice', 'to_worker', 'm', 'delivered', '2000-01-01T00:00:00Z'), (?, 2, 'implement', 'agent', 'from_worker', 'm', 'delivered', '2000-01-01T00:00:00Z')`,
		id, id, id, id, id, id, id, id)
	f.done(t)
	r := &handoffRuntime{}
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
		t.Fatal(err)
	}
	m := r.messages[0]
	for _, want := range []string{
		"Failed transition attempts: implement → testing 2 (check go-test failed 2 times).",
		"Review of design: 2 rounds of 3; 3 findings: 1 dismissed, 2 fixed.",
		"Human gates: design-approval waited 2h5m.",
		"Questions: Q1 in design, answered after 4m; Q2 in implement, escalated to an admin, answered after 1h10m.",
		"Messages: 1 to the agent from the lead or an admin, 1 from agents.",
	} {
		if !strings.Contains(m, want) {
			t.Fatalf("facts lack %q:\n%s", want, m)
		}
	}
	if strings.Count(m, "\n- ") > 45 {
		t.Fatalf("summary is not short:\n%s", m)
	}
}

func TestBoardStatusReasonMatchesGetForOutstandingRetroRequests(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	board, err := f.store.Board(ctx)
	if err != nil || len(board.Tickets) != 1 {
		t.Fatalf("board: %v %v", board.Tickets, err)
	}
	board.Tickets[0].ApplyStatus(nil, time.Now())
	if got := board.Tickets[0]; got.Status != tickets.StatusDone || got.StatusReason != "Asking 2 agents for a retro" || got.RetroRequests != nil {
		t.Fatalf("board ticket: %s %q %v", got.Status, got.StatusReason, got.RetroRequests)
	}
}

func TestArchivingADoneTicketWaitsForOutstandingRetrosUnlessForced(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	r := f.finish(t)
	f.done(t)
	if p := f.get(t).RetroPending; p == nil || *p != 2 {
		t.Fatalf("pending before delivery: %v", p)
	}
	_, err := f.store.Archive(ctx, f.ticket.ID, false)
	if !errors.Is(err, tickets.ErrRetrosPending) || !strings.Contains(err.Error(), "2 outstanding retro requests") || !strings.Contains(err.Error(), "tester") || !strings.Contains(err.Error(), "developer") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("archive with queued requests: %v", err)
	}
	if got := f.get(t); got.ArchivedAt != nil {
		t.Fatal("refused archive changed the ticket")
	}
	// Sent requests still block until the session answers.
	if err := f.store.DeliverHandoffs(ctx, "http://agency", r); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Archive(ctx, f.ticket.ID, false); !errors.Is(err, tickets.ErrRetrosPending) {
		t.Fatalf("archive after send: %v", err)
	}
	project := f.config.Metadata.Project
	for _, name := range []string{"tester", "developer"} {
		c := tickets.Caller{Role: tickets.RoleWorker, Project: project, Agent: name, AgentID: name + "-session", Session: f.sessionBinding(t, name)}
		if _, err := f.store.SubmitRetro(ctx, f.ticket.ID, c, "A retro."); err != nil {
			t.Fatal(err)
		}
		if name == "tester" {
			_, err := f.store.Archive(ctx, f.ticket.ID, false)
			if !errors.Is(err, tickets.ErrRetrosPending) || !strings.Contains(err.Error(), "1 outstanding retro request ") {
				t.Fatalf("one answered: %v", err)
			}
		}
	}
	if p := f.get(t).RetroPending; p != nil {
		t.Fatalf("pending after answers: %d", *p)
	}
	if result, err := f.store.Archive(ctx, f.ticket.ID, false); err != nil || result.Ticket.ArchivedAt == nil {
		t.Fatalf("archive after retros: %+v %v", result, err)
	}
}

func TestForceArchivesWithOutstandingRetros(t *testing.T) {
	f := newRetroFixture(t, true)
	f.finish(t)
	f.done(t)
	if result, err := f.store.Archive(context.Background(), f.ticket.ID, true); err != nil || !result.Changed {
		t.Fatalf("forced archive: %+v %v", result, err)
	}
}

func TestFailedAndExpiredRetroRequestsDoNotBlockArchiving(t *testing.T) {
	f := newRetroFixture(t, true)
	ctx := context.Background()
	f.finish(t)
	f.done(t)
	f.exec(t, `UPDATE agent_handoffs SET status = 'failed', last_error = 'no session' WHERE purpose = 'retro' AND to_agent = 'tester'`)
	if _, err := f.store.Archive(ctx, f.ticket.ID, false); !errors.Is(err, tickets.ErrRetrosPending) {
		t.Fatalf("the developer request still blocks: %v", err)
	}
	f.store.SetRetroArchiveTimeout(time.Minute)
	f.exec(t, `UPDATE agent_handoffs SET created_at = ? WHERE purpose = 'retro'`, time.Now().Add(-2*time.Minute).UTC().Format(time.RFC3339Nano))
	if p := f.get(t).RetroPending; p != nil {
		t.Fatalf("expired request is pending: %d", *p)
	}
	if _, err := f.store.Archive(ctx, f.ticket.ID, false); err != nil {
		t.Fatalf("archive after the timeout: %v", err)
	}
}

func TestArchivingWithoutRetroRequestsIsUnchanged(t *testing.T) {
	f := newRetroFixture(t, false)
	f.finish(t)
	f.done(t)
	if p := f.get(t).RetroPending; p != nil {
		t.Fatalf("pending without requests: %d", *p)
	}
	if _, err := f.store.Archive(context.Background(), f.ticket.ID, false); err != nil {
		t.Fatal(err)
	}
}
