package tracing

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func open(t *testing.T) (*Recorder, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trace.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(context.Background()) })
	return r, path
}

func read(t *testing.T, r *Recorder, id int64, q Query) []Span {
	t.Helper()
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	page, err := r.Spans(context.Background(), id, q)
	if err != nil {
		t.Fatal(err)
	}
	return page.Spans
}

func TestRunningThenEnded(t *testing.T) {
	r, _ := open(t)
	ctx, span := r.Root(context.Background(), 7, "op")
	_, child := Start(ctx, "child")
	spans := read(t, r, 7, Query{})
	if len(spans) != 2 || spans[0].EndTime != nil || spans[0].Status != "unset" {
		t.Fatalf("running: %+v", spans)
	}
	child.AddEvent("ev", trace.WithAttributes(attribute.Int("n", 1)))
	child.SetAttributes(attribute.Float64("f", 1.5), attribute.StringSlice("a", []string{"x", "y"}), attribute.Int("i", 3), attribute.Bool("b", true))
	End(child, errors.New("boom"))
	End(span, nil)
	spans = read(t, r, 7, Query{})
	if len(spans) != 2 {
		t.Fatal(spans)
	}
	var c Span
	for _, s := range spans {
		if s.Name == "child" {
			c = s
		}
	}
	if c.EndTime == nil || *c.EndTime < c.StartTime || c.Status != "error" || c.StatusMessage != "boom" || c.ParentSpanID != spans[0].SpanID {
		t.Fatalf("child %+v", c)
	}
	if a, _ := c.Attr("error.type"); a.Value != "_OTHER" {
		t.Fatal(c.Attributes)
	}
	if a, _ := c.Attr("i"); a.Value != int64(3) || a.Type != "int" {
		t.Fatal(a)
	}
	if a, _ := c.Attr("f"); a.Type != "double" {
		t.Fatal(a)
	}
	if len(c.Events) != 1 || c.Events[0].Name != "ev" {
		t.Fatal(c.Events)
	}
	if len(c.TraceID) != 32 || len(c.SpanID) != 16 {
		t.Fatal(c.TraceID, c.SpanID)
	}
}

func TestTicketPropagation(t *testing.T) {
	r, _ := open(t)
	ctx, span := r.Root(context.Background(), 1, "a")
	_, child := Start(ctx, "b")
	End(child, nil)
	End(span, nil)
	// Without a ticket until SetTicket.
	ctx2, s2 := r.Root(context.Background(), 0, "create")
	_, c2 := Start(ctx2, "early")
	End(c2, nil)
	SetTicket(ctx2, 2)
	_, c3 := Start(ctx2, "late")
	End(c3, nil)
	End(s2, nil)
	// Never gets one.
	ctx4, s4 := r.Root(context.Background(), 0, "orphan")
	_, c4 := Start(ctx4, "orphan child")
	End(c4, nil)
	End(s4, nil)
	if n := len(read(t, r, 1, Query{})); n != 2 {
		t.Fatal(n)
	}
	got := read(t, r, 2, Query{})
	names := map[string]bool{}
	for _, s := range got {
		names[s.Name] = true
	}
	if !names["create"] || !names["late"] || names["early"] {
		t.Fatal(names)
	}
	if _, err := r.Spans(context.Background(), 3, Query{}); err != nil {
		t.Fatal(err)
	}
}

func TestContinue(t *testing.T) {
	r, _ := open(t)
	ctx, span := r.Root(context.Background(), 1, "producer")
	tp := Traceparent(ctx)
	End(span, nil)
	_, c := r.Continue(context.Background(), 1, tp, "consumer")
	End(c, nil)
	_, root := r.Continue(context.Background(), 1, "", "fresh")
	End(root, nil)
	_, bad := r.Continue(context.Background(), 1, "garbage", "fresh2")
	End(bad, nil)
	spans := read(t, r, 1, Query{})
	byName := map[string]Span{}
	for _, s := range spans {
		byName[s.Name] = s
	}
	if byName["consumer"].TraceID != byName["producer"].TraceID || byName["consumer"].ParentSpanID != byName["producer"].SpanID {
		t.Fatalf("%+v", byName)
	}
	if byName["fresh"].ParentSpanID != "" || byName["fresh"].TraceID == byName["producer"].TraceID || byName["fresh2"].ParentSpanID != "" {
		t.Fatal("expected roots")
	}
	if _, ok := ParseTraceparent("00-short"); ok {
		t.Fatal("parsed garbage")
	}
}

func TestReadsPagingSinceTrace(t *testing.T) {
	r, _ := open(t)
	base := time.Now().Add(-time.Hour)
	var traces []string
	for i := 0; i < 5; i++ {
		ctx, s := r.Root(context.Background(), 9, "n", trace.WithTimestamp(base.Add(time.Duration(i/2)*time.Second))) // ties on start
		traces = append(traces, SpanContext(ctx).TraceID().String())
		End(s, nil, trace.WithTimestamp(base.Add(time.Duration(i)*time.Second+time.Millisecond)))
	}
	_, running := r.Root(context.Background(), 9, "running", trace.WithTimestamp(base))
	_ = running
	all := read(t, r, 9, Query{})
	if len(all) != 6 {
		t.Fatal(len(all))
	}
	for i := 1; i < len(all); i++ {
		a, b := all[i-1], all[i]
		if a.StartTime > b.StartTime || (a.StartTime == b.StartTime && a.TraceID+a.SpanID > b.TraceID+b.SpanID) {
			t.Fatal("order")
		}
	}
	seen := map[string]int{}
	token := ""
	for {
		p, err := r.Spans(context.Background(), 9, Query{Limit: 2, PageToken: token})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range p.Spans {
			seen[s.SpanID]++
		}
		if p.NextPageToken == "" {
			break
		}
		token = p.NextPageToken
	}
	if len(seen) != 6 {
		t.Fatal(seen)
	}
	for _, n := range seen {
		if n != 1 {
			t.Fatal("duplicate")
		}
	}
	since := read(t, r, 9, Query{Since: base.Add(3*time.Second + 2*time.Millisecond).UnixNano()})
	if len(since) != 2 { // the span ending at 4s and the running one
		t.Fatalf("since: %d", len(since))
	}
	if got := read(t, r, 9, Query{TraceID: traces[0]}); len(got) != 1 {
		t.Fatal(len(got))
	}
	if _, err := r.Spans(context.Background(), 9, Query{PageToken: "!!"}); !errors.Is(err, ErrBadPageToken) {
		t.Fatal(err)
	}
}

func TestFlushImmediateWhenIdle(t *testing.T) {
	r, _ := open(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteTicket(t *testing.T) {
	r, _ := open(t)
	_, s := r.Root(context.Background(), 4, "x")
	End(s, nil)
	read(t, r, 4, Query{})
	r.DeleteTicket(4)
	_, s2 := r.Root(context.Background(), 4, "after")
	End(s2, nil)
	if n := len(read(t, r, 4, Query{})); n != 0 {
		t.Fatal(n)
	}
	_, s3 := r.Root(context.Background(), 5, "orphan")
	End(s3, nil)
	read(t, r, 5, Query{})
	if err := r.KeepTickets(context.Background(), func(ids []int64) (map[int64]bool, error) { return map[int64]bool{}, nil }); err != nil {
		t.Fatal(err)
	}
	if n := len(read(t, r, 5, Query{})); n != 0 {
		t.Fatal(n)
	}
}

func TestRestartInterruptsRunning(t *testing.T) {
	r, path := open(t)
	_, s := r.Root(context.Background(), 3, "long")
	_, done := r.Root(context.Background(), 3, "done")
	End(done, nil)
	_ = s
	r.Flush(context.Background())
	r.Close(context.Background())
	r2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	for _, sp := range read(t, r2, 3, Query{}) {
		if sp.EndTime == nil {
			t.Fatal("still running")
		}
		if sp.Name == "long" {
			if sp.Status != "error" || sp.StatusMessage != InterruptedMessage {
				t.Fatalf("%+v", sp)
			}
			if a, _ := sp.Attr(KeyInterrupted); a.Value != true {
				t.Fatal(sp.Attributes)
			}
		} else if sp.Status != "ok" {
			t.Fatal(sp.Status)
		}
	}
}

func TestStalledWriterNeverBlocks(t *testing.T) {
	r, path := open(t)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	tx, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM spans`); err != nil { // holds the write lock
		t.Fatal(err)
	}
	start := time.Now()
	for i := 0; i < 3000; i++ {
		_, s := r.Root(context.Background(), 1, "x")
		End(s, nil)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("recording blocked on a stalled writer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := r.Flush(ctx); err == nil {
		t.Fatal("flush should wait for queued records")
	}
	tx.Rollback()
}

func TestStorageErrorsAreSwallowed(t *testing.T) {
	r, path := open(t)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TRIGGER fail BEFORE INSERT ON spans BEGIN SELECT RAISE(ABORT, 'broken'); END`); err != nil {
		t.Fatal(err)
	}
	_, s := r.Root(context.Background(), 1, "x")
	End(s, nil) // must not panic or fail
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`DROP TRIGGER fail`); err != nil {
		t.Fatal(err)
	}
	_, s = r.Root(context.Background(), 1, "y")
	End(s, nil)
	if n := len(read(t, r, 1, Query{})); n == 0 {
		t.Fatal("later batches should be written")
	}
}

func TestDisabled(t *testing.T) {
	r := Disabled(errors.New("nope"))
	_, s := r.Root(context.Background(), 1, "x")
	End(s, nil)
	if _, err := r.Spans(context.Background(), 1, Query{}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.DeleteTicket(1)
	var nilR *Recorder
	_, s = nilR.Root(context.Background(), 1, "x")
	End(s, nil)
	_, s = Start(context.Background(), "x")
	End(s, nil)
	if Traceparent(context.Background()) != "" {
		t.Fatal("traceparent")
	}
}

func TestConcurrency(t *testing.T) {
	r, _ := open(t)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				ctx, s := r.Root(context.Background(), 11, "r")
				_, c := Start(ctx, "c")
				End(c, nil)
				End(s, nil)
			}
		}()
	}
	wg.Wait()
	if n := len(read(t, r, 11, Query{Limit: 5000})); n != 1600 {
		t.Fatal(n)
	}
}
