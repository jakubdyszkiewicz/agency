package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"agency/internal/agentstate"
	"agency/internal/tickets"
	"agency/internal/tracing"
	"agency/internal/verification"
	"agency/internal/workflow"
)

// traceFixture is a recorder in the test's temp directory.
func traceRecorder(t *testing.T) (*tracing.Recorder, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trace.db")
	rec, err := tracing.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rec.Close(context.Background()) })
	return rec, path
}

func traceSpans(t *testing.T, rec *tracing.Recorder, id int64) []tracing.Span {
	t.Helper()
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	page, err := rec.Spans(context.Background(), id, tracing.Query{Limit: 5000})
	if err != nil {
		t.Fatal(err)
	}
	return page.Spans
}

func byName(spans []tracing.Span, name string) []tracing.Span {
	var out []tracing.Span
	for _, s := range spans {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func attrString(s tracing.Span, key string) string {
	a, _ := s.Attr(key)
	return a.String()
}

func TestTraceCreateEditArchiveDelete(t *testing.T) {
	rec, _ := traceRecorder(t)
	s, err := tickets.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetTrace(rec)
	ctx, root := rec.Root(context.Background(), 0, "POST /api/v1/tickets")
	tk, err := s.Create(ctx, tickets.CreateInput{Title: "Plain"})
	if err != nil {
		t.Fatal(err)
	}
	tracing.SetTicket(ctx, tk.ID)
	tracing.End(root, nil)
	ectx, edit := rec.Root(context.Background(), tk.ID, "PATCH")
	title := "Renamed"
	if _, err := s.Edit(ectx, tk.ID, tickets.EditInput{Title: &title}); err != nil {
		t.Fatal(err)
	}
	tracing.End(edit, nil)
	actx, arch := rec.Root(context.Background(), tk.ID, "POST archive")
	if _, err := s.Archive(actx, tk.ID, false); err != nil {
		t.Fatal(err)
	}
	tracing.End(arch, nil)
	spans := traceSpans(t, rec, tk.ID)
	for _, name := range []string{"ticket.create", "ticket.edit", "ticket.archive"} {
		if len(byName(spans, name)) != 1 {
			t.Fatalf("%s missing: %d spans", name, len(spans))
		}
	}
	create := byName(spans, "ticket.create")[0]
	if create.ParentSpanID == "" || create.Status != "ok" {
		t.Fatalf("create: %+v", create)
	}
	// An archived ticket keeps its trace; the store reads it for the API.
	page, err := s.Trace(context.Background(), tk.ID, tracing.Query{})
	if err != nil || len(page.Spans) < 4 {
		t.Fatalf("archived trace: %d %v", len(page.Spans), err)
	}
	dctx, del := rec.Root(context.Background(), tk.ID, "DELETE")
	if err := s.Delete(dctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	tracing.End(del, nil)
	if n := len(traceSpans(t, rec, tk.ID)); n != 0 {
		t.Fatalf("deleted ticket kept %d spans", n)
	}
	if _, err := s.Trace(context.Background(), tk.ID, tracing.Query{}); !errors.Is(err, tickets.ErrNotFound) {
		t.Fatalf("trace of a deleted ticket: %v", err)
	}
}

func TestTraceHandoffDeliveryRetries(t *testing.T) {
	f := newHandoffFixture(t, false)
	rec, _ := traceRecorder(t)
	f.store.SetTrace(rec)
	ctx, root := rec.Root(context.Background(), f.ticket.ID, "POST /transitions")
	if _, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session"); err != nil {
		t.Fatal(err)
	}
	tracing.End(root, nil)
	r := &handoffRuntime{sendErr: errors.New("Paseo is unavailable")}
	if err := f.store.DeliverHandoffs(context.Background(), "http://agency", r); err != nil {
		t.Fatal(err)
	}
	retryNow(t, f.path)
	r.sendErr = nil
	if err := f.store.DeliverHandoffs(context.Background(), "http://agency", r); err != nil {
		t.Fatal(err)
	}
	spans := traceSpans(t, rec, f.ticket.ID)
	queue := byName(spans, "handoff.queue")
	deliver := byName(spans, "handoff.deliver")
	if len(queue) != 1 || len(deliver) != 2 {
		t.Fatalf("queue %d deliver %d", len(queue), len(deliver))
	}
	first, second := deliver[0], deliver[1]
	if first.StartTime > second.StartTime {
		first, second = second, first
	}
	if first.ParentSpanID != queue[0].SpanID || first.TraceID != queue[0].TraceID || second.ParentSpanID != queue[0].SpanID {
		t.Fatalf("deliveries are not children of the queue span: %+v", deliver)
	}
	if first.Status != "error" || first.StatusMessage != "Paseo is unavailable" || attrString(first, tracing.KeyDeliveryOutcome) != "retry" || attrString(first, tracing.KeyDeliveryBackoff) == "" {
		t.Fatalf("failed delivery: %+v", first)
	}
	if second.Status != "ok" || attrString(second, tracing.KeyDeliveryOutcome) != "sent" || attrString(second, tracing.KeyDeliveryAttempt) != "2" {
		t.Fatalf("second delivery: %+v", second)
	}
	// The handoff queue span is a child of the transition.
	if tr := byName(spans, "ticket.transition"); len(tr) != 1 || queue[0].ParentSpanID == "" {
		t.Fatalf("transition spans: %+v", tr)
	}
}

func TestTraceFailedAttempt(t *testing.T) {
	c := prDefinition(t, 2)
	w := c.Spec.Workflows["feature"]
	w.Stages[0].Verification = workflow.Verification{Execution: "worker-workspace", Checks: []workflow.Check{{Name: "test", Kind: "command", Command: &workflow.Command{Run: "make test"}}}}
	c.Spec.Workflows["feature"] = w
	fail := false
	f := newPRFixtureWith(t, c.Normalized(), func(ctx context.Context, host, ws, agent string, checks []workflow.Check) (string, []verification.CheckResult, error) {
		if fail {
			return "/work", nil, errors.New(`check "test" failed: exit code 1`)
		}
		return "/work", []verification.CheckResult{{Name: "test", Status: "passed"}}, nil
	})
	rec, _ := traceRecorder(t)
	f.store.SetTrace(rec)
	// The ticket is already in pull-request; a second ticket exercises the failing check.
	second, err := f.store.Create(f.ctx, tickets.CreateInput{Title: "Second", Project: f.config.Metadata.Project, Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.store.BeginDispatchWithBase(f.ctx, second.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.UpdateDispatch(f.ctx, second.ID, d.ID, "launching", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Claim(f.ctx, second.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "host", WorkspaceID: "workspace", AgentID: "second-session", AuthSessionID: "second-binding", DispatchID: d.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.TransitionAs(f.ctx, second.ID, "implement", "second-session"); err != nil {
		t.Fatal(err)
	}
	ctx, root := rec.Root(context.Background(), second.ID, "POST /transitions")
	fail = true
	_, err = f.store.TransitionAs(ctx, second.ID, "pull-request", "second-session")
	if err == nil {
		t.Fatal("expected the failing check to refuse the transition")
	}
	tracing.End(root, err)
	spans := traceSpans(t, rec, second.ID)
	attempts := byName(spans, "transition.attempt")
	transitions := byName(spans, "ticket.transition")
	if len(attempts) != 1 || len(transitions) != 1 {
		t.Fatalf("spans: %d attempts, %d transitions", len(attempts), len(transitions))
	}
	a := attempts[0]
	if a.Status != "error" || a.StatusMessage == "" || a.ParentSpanID != transitions[0].SpanID || attrString(a, "agency.attempt.status") != "failed" {
		t.Fatalf("attempt: %+v", a)
	}
	if transitions[0].Status != "error" {
		t.Fatalf("transition: %+v", transitions[0])
	}
}

func TestTracePullRequestPollFailure(t *testing.T) {
	f := newPRFixture(t, 3)
	rec, _ := traceRecorder(t)
	f.store.SetTrace(rec)
	f.open()
	f.start()
	f.host.errs[7] = errors.New("gh: example/project#7: pull request not found or not readable with AGENCY_SERVER_GITHUB_TOKEN")
	f.poll()
	spans := traceSpans(t, rec, f.id)
	polls := byName(spans, "pull_request.poll")
	if len(polls) != 1 {
		t.Fatalf("polls: %d", len(polls))
	}
	p := polls[0]
	if p.Status != "error" || p.StatusMessage == "" || attrString(p, "agency.pull_request.poll_failures") != "1" || attrString(p, "agency.pull_request.next_poll_at") == "" || attrString(p, "error.type") != "not_found" {
		t.Fatalf("failed poll: %+v", p)
	}
	delete(f.host.errs, 7)
	f.poll() // not due yet: no new span
	if n := len(byName(traceSpans(t, rec, f.id), "pull_request.poll")); n != 1 {
		t.Fatalf("backoff should skip the poll, got %d spans", n)
	}
}

func TestTraceRecordAgentStates(t *testing.T) {
	f := newHandoffFixture(t, false)
	rec, _ := traceRecorder(t)
	f.store.SetTrace(rec)
	f.store.RecordAgentStates(context.Background(), []agentstate.Change{
		{HostID: "host", Observation: agentstate.Observation{AgentID: "developer-session", State: agentstate.Running}},
		{HostID: "host", Previous: &agentstate.Observation{AgentID: "developer-session", State: agentstate.Running}, Observation: agentstate.Observation{AgentID: "developer-session", State: agentstate.Idle}},
		{HostID: "host", Observation: agentstate.Observation{AgentID: "a-lead-session", State: agentstate.Idle}},
	})
	spans := byName(traceSpans(t, rec, f.ticket.ID), "agent.state")
	if len(spans) != 2 {
		t.Fatalf("agent.state spans: %d", len(spans))
	}
	var idle tracing.Span
	for _, s := range spans {
		if attrString(s, "agency.agent.state") == "idle" {
			idle = s
		}
	}
	if attrString(idle, "agency.agent.previous_state") != "running" || attrString(idle, tracing.KeyPaseoAgent) != "developer-session" || attrString(idle, tracing.KeyPaseoHost) != "host" || idle.EndTime == nil || *idle.EndTime != idle.StartTime {
		t.Fatalf("idle span: %+v", idle)
	}
}

// A broken trace database never fails or rolls back ticket operations.
func TestTraceStorageFailureDoesNotFailOperations(t *testing.T) {
	f := newHandoffFixture(t, false)
	rec, path := traceRecorder(t)
	f.store.SetTrace(rec)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER broken BEFORE INSERT ON spans BEGIN SELECT RAISE(ABORT, 'broken'); END`); err != nil {
		t.Fatal(err)
	}
	ctx, root := rec.Root(context.Background(), f.ticket.ID, "POST /transitions")
	if _, err := f.store.TransitionAs(ctx, f.ticket.ID, "testing", "developer-session"); err != nil {
		t.Fatalf("transition failed because of tracing: %v", err)
	}
	tracing.End(root, nil)
	if err := f.store.DeliverHandoffs(context.Background(), "http://agency", &handoffRuntime{}); err != nil {
		t.Fatalf("delivery failed because of tracing: %v", err)
	}
	if _, err := f.store.Create(ctx, tickets.CreateInput{Title: "Still works"}); err != nil {
		t.Fatalf("create failed because of tracing: %v", err)
	}
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(traceSpans(t, rec, f.ticket.ID)); n != 0 {
		t.Fatalf("broken storage stored %d spans", n)
	}
}

func TestTraceDisabledStoreStillWorks(t *testing.T) {
	f := newHandoffFixture(t, false)
	f.store.SetTrace(tracing.Disabled(errors.New("no trace")))
	if _, err := f.store.TransitionAs(context.Background(), f.ticket.ID, "testing", "developer-session"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Trace(context.Background(), f.ticket.ID, tracing.Query{}); !errors.Is(err, tracing.ErrUnavailable) {
		t.Fatalf("disabled trace read: %v", err)
	}
}

func TestTraceAttachments(t *testing.T) {
	rec, _ := traceRecorder(t)
	s, err := tickets.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetTrace(rec)
	tk, err := s.Create(context.Background(), tickets.CreateInput{Title: "Files"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, root := rec.Root(context.Background(), tk.ID, "POST attachments")
	a, err := s.AddAttachment(ctx, tickets.Attachment{TicketID: tk.ID, Filename: "a.txt", MIME: "text/plain"}, []byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAttachment(ctx, tk.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	tracing.End(root, nil)
	spans := traceSpans(t, rec, tk.ID)
	up, del := byName(spans, "attachment.upload"), byName(spans, "attachment.delete")
	if len(up) != 1 || len(del) != 1 || attrString(up[0], "agency.attachment.size") != "5" || attrString(up[0], "agency.attachment.mime") != "text/plain" || attrString(del[0], "agency.attachment.id") == "" {
		t.Fatalf("attachment spans: %+v %+v", up, del)
	}
}
