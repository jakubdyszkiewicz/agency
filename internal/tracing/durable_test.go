package tracing

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

func spanNamed(t *testing.T, spans []Span, name string) Span {
	t.Helper()
	for _, s := range spans {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no span %q in %+v", name, spans)
	return Span{}
}

func TestDurablePublishRunningThenEnded(t *testing.T) {
	r, path := open(t)
	root := NewTicketTrace(5, "ticket", time.Now(), attribute.String("agency.ticket.title", "T"))
	r.Publish(root)
	r.AddEvent(5, root.TraceID, root.SpanID, Event{Name: "turn.wake", Time: time.Now().UnixNano()})
	spans := read(t, r, 5, Query{})
	if len(spans) != 1 || spans[0].EndTime != nil || len(spans[0].Events) != 1 {
		t.Fatalf("running: %+v", spans)
	}
	var durable int
	db, _ := sql.Open("sqlite", path)
	defer db.Close()
	if err := db.QueryRow(`SELECT durable FROM spans WHERE span_id = ?`, root.SpanID).Scan(&durable); err != nil || durable != 1 {
		t.Fatalf("durable=%d err=%v", durable, err)
	}
	ended := root.Ended(time.Now(), attribute.String("agency.ticket.end_reason", "done"))
	r.Publish(ended, ended) // twice is harmless
	spans = read(t, r, 5, Query{})
	if len(spans) != 1 || spans[0].EndTime == nil || spans[0].Status != "ok" || len(spans[0].Events) != 1 {
		t.Fatalf("ended: %+v", spans)
	}
	if a, ok := spans[0].Attr("agency.ticket.end_reason"); !ok || a.String() != "done" {
		t.Fatalf("attrs: %+v", spans[0].Attributes)
	}
	if _, ok := spans[0].Attr("agency.ticket.title"); !ok {
		t.Fatalf("start attributes lost: %+v", spans[0].Attributes)
	}
}

func TestDurableEndWithoutStart(t *testing.T) {
	r, _ := open(t)
	d := NewTicketTrace(6, "ticket.stage", time.Now()).Ended(time.Now())
	r.Publish(d)
	spans := read(t, r, 6, Query{})
	if len(spans) != 1 || spans[0].EndTime == nil || spans[0].Name != "ticket.stage" {
		t.Fatalf("%+v", spans)
	}
}

func TestDurableEvents(t *testing.T) {
	r, _ := open(t)
	d := NewTicketTrace(7, "agent.turn", time.Now())
	r.Publish(d)
	before := time.Now()
	r.AddEvent(7, d.TraceID, d.SpanID, Event{Name: "a", Time: before.UnixNano()})
	r.AddEvent(7, d.TraceID, d.SpanID, Event{Name: "b", Time: before.UnixNano() + 1})
	end := before.Add(time.Millisecond)
	r.Publish(d.Ended(end))
	// Queued after the end record but timed before the end: kept.
	r.AddEvent(7, d.TraceID, d.SpanID, Event{Name: "late-kept", Time: end.UnixNano() - 1})
	// Timed after the end: refused.
	r.AddEvent(7, d.TraceID, d.SpanID, Event{Name: "refused", Time: end.UnixNano() + 10})
	got := read(t, r, 7, Query{})[0]
	var names []string
	for _, e := range got.Events {
		names = append(names, e.Name)
	}
	if len(names) != 3 || names[0] != "a" || names[1] != "b" || names[2] != "late-kept" {
		t.Fatalf("events %v", names)
	}
}

func TestDurableEventLimitAndDeletedTicket(t *testing.T) {
	r, _ := open(t)
	d := NewTicketTrace(8, "agent.turn", time.Now())
	r.Publish(d)
	for i := 0; i < maxEvents+5; i++ {
		r.AddEvent(8, d.TraceID, d.SpanID, Event{Name: "e", Time: time.Now().UnixNano()})
	}
	if n := len(read(t, r, 8, Query{})[0].Events); n != maxEvents {
		t.Fatalf("events = %d", n)
	}
	r.DeleteTicket(8)
	r.Publish(d)
	r.AddEvent(8, d.TraceID, d.SpanID, Event{Name: "e", Time: time.Now().UnixNano()})
	if got := read(t, r, 8, Query{}); len(got) != 0 {
		t.Fatalf("deleted ticket kept %+v", got)
	}
}

func TestRestartKeepsDurableInterruptsOrdinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	root := NewTicketTrace(9, "ticket", time.Now())
	r.Publish(root)
	ctx, op := r.Continue(context.Background(), 9, root.Traceparent(), "op")
	_ = ctx
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = op // never ended: the process "stops"
	r.Close(context.Background())

	r, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	spans := read(t, r, 9, Query{})
	if s := spanNamed(t, spans, "ticket"); s.EndTime != nil || s.Status != "unset" {
		t.Fatalf("durable span was closed: %+v", s)
	}
	if s := spanNamed(t, spans, "op"); s.EndTime == nil || s.Status != "error" || s.ParentSpanID != root.SpanID {
		t.Fatalf("ordinary span not interrupted: %+v", s)
	}
	running, err := r.RunningDurable(context.Background())
	if err != nil || len(running) != 1 || running[0].SpanID != root.SpanID || running[0].TicketID != 9 {
		t.Fatalf("running durable %+v err %v", running, err)
	}
	r.Interrupt(running...)
	s := spanNamed(t, read(t, r, 9, Query{}), "ticket")
	if s.EndTime == nil || s.Status != "error" {
		t.Fatalf("not interrupted: %+v", s)
	}
	if a, ok := s.Attr(KeyInterrupted); !ok || a.Value != true {
		t.Fatalf("attrs %+v", s.Attributes)
	}
}

func TestDeferredSpans(t *testing.T) {
	r, _ := open(t)
	root := NewTicketTrace(10, "ticket", time.Now())
	r.Publish(root)
	ctx, kept := r.StartDeferred(context.Background(), 10, root.Traceparent(), "poll")
	_, child := Start(ctx, "child")
	read(t, r, 10, Query{}) // flush
	spans := read(t, r, 10, Query{})
	if len(spans) != 2 || spans[1].Name != "child" {
		t.Fatalf("a running deferred span must not be stored: %+v", spans)
	}
	End(child, nil)
	End(kept, nil)
	_, dropped := r.StartDeferred(context.Background(), 10, root.Traceparent(), "routine")
	Discard(dropped)
	End(dropped, nil)
	spans = read(t, r, 10, Query{})
	poll := spanNamed(t, spans, "poll")
	if poll.EndTime == nil || poll.ParentSpanID != root.SpanID || spanNamed(t, spans, "child").ParentSpanID != poll.SpanID {
		t.Fatalf("recorded deferred span: %+v", spans)
	}
	for _, s := range spans {
		if s.Name == "routine" {
			t.Fatalf("discarded span stored")
		}
		for _, a := range s.Attributes {
			if a.Key == KeyDeferred || a.Key == KeyDiscard {
				t.Fatalf("internal attribute stored on %s", s.Name)
			}
		}
	}
}

func TestMigrateVersion1AddsDurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.db")
	db, _ := sql.Open("sqlite", path)
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE spans (trace_id TEXT NOT NULL, span_id TEXT NOT NULL, parent_span_id TEXT NOT NULL DEFAULT '', ticket_id INTEGER NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, start_time INTEGER NOT NULL, end_time INTEGER, status TEXT NOT NULL DEFAULT 'unset', status_message TEXT NOT NULL DEFAULT '', attributes TEXT NOT NULL DEFAULT '[]', events TEXT NOT NULL DEFAULT '[]', links TEXT NOT NULL DEFAULT '[]', PRIMARY KEY (trace_id, span_id));
INSERT INTO spans (trace_id, span_id, ticket_id, name, kind, start_time) VALUES ('t','s',1,'old','internal',1);
PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var durable, version int
	if err := r.db.QueryRow(`SELECT durable FROM spans`).Scan(&durable); err != nil || durable != 0 {
		t.Fatalf("durable=%d err=%v", durable, err)
	}
	if err := r.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("version %d", version)
	}
	r.Close(context.Background())

	db, _ = sql.Open("sqlite", path)
	if _, err := db.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Open(path); err == nil {
		t.Fatal("version 3 must be refused")
	}
}

func TestDurableConcurrency(t *testing.T) {
	r, _ := open(t)
	root := NewTicketTrace(11, "ticket", time.Now())
	r.Publish(root)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				c := root.Child("agent.turn", time.Now())
				r.Publish(c)
				r.AddEvent(11, c.TraceID, c.SpanID, Event{Name: "e", Time: time.Now().UnixNano()})
				_, s := r.Continue(context.Background(), 11, c.Traceparent(), "op")
				End(s, nil)
				r.Publish(c.Ended(time.Now()))
			}
		}()
	}
	wg.Wait()
	spans := read(t, r, 11, Query{Limit: 5000})
	if len(spans) != 1+8*20*2 {
		t.Fatalf("%d spans", len(spans))
	}
}
