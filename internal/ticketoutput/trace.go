package ticketoutput

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"awf/internal/tracing"
)

// TraceOptions selects what PrintTrace shows.
type TraceOptions struct {
	// Errors keeps only spans with status error and their ancestors.
	Errors bool
	// All prints every repetitive GitHub poll instead of folding them.
	All bool
	// Now is the time running spans are measured against.
	Now time.Time
}

type traceNode struct {
	span     tracing.Span
	children []*traceNode
	orphan   bool
}

func (s traceNodeSort) Len() int      { return len(s) }
func (s traceNodeSort) Swap(i, j int) { s[i], s[j] = s[j], s[i] }
func (s traceNodeSort) Less(i, j int) bool {
	a, b := s[i].span, s[j].span
	if a.StartTime != b.StartTime {
		return a.StartTime < b.StartTime
	}
	return a.TraceID+a.SpanID < b.TraceID+b.SpanID
}

type traceNodeSort []*traceNode

// BuildTraceTree links spans to their parents. A span whose parent is not in
// the list becomes a root, marked as an orphan when it has a parent.
func buildTraceTree(spans []tracing.Span) []*traceNode {
	nodes := make(map[string]*traceNode, len(spans))
	for _, s := range spans {
		nodes[s.SpanID] = &traceNode{span: s}
	}
	var roots []*traceNode
	for _, s := range spans {
		n := nodes[s.SpanID]
		if p, ok := nodes[s.ParentSpanID]; ok && s.ParentSpanID != "" && p != n {
			p.children = append(p.children, n)
			continue
		}
		n.orphan = s.ParentSpanID != ""
		roots = append(roots, n)
	}
	for _, n := range nodes {
		sort.Sort(traceNodeSort(n.children))
	}
	sort.Sort(traceNodeSort(roots))
	return roots
}

// traceKeys lists the attributes shown after a span's name, in order. Long IDs
// are shortened; JSON output has everything.
var traceKeys = []struct{ key, label string }{
	{"awf.operation", ""}, {"awf.actor", ""}, {"awf.actor.role", "()"}, {"http.response.status_code", ""},
	{"awf.project", "project"}, {"awf.workflow", "workflow"}, {"awf.stage", "stage"},
	{"awf.transition.from", "from"}, {"awf.transition.to", "to"}, {"awf.attempt.status", "status"},
	{"awf.check.name", "check"}, {"process.exit.code", "exit"}, {"awf.check.status", "status"},
	{"awf.agent.name", "agent"}, {"awf.paseo.host.id", "host"}, {"awf.paseo.workspace.id", "workspace"}, {"awf.paseo.agent.id", "paseo_agent"},
	{"awf.dispatch.id", "dispatch"}, {"awf.dispatch.status", "status"}, {"awf.dispatch.outcome", "outcome"},
	{"awf.handoff.purpose", "purpose"}, {"awf.handoff.to", "to"}, {"awf.delivery.attempt", "attempt"}, {"awf.delivery.outcome", "outcome"}, {"awf.delivery.backoff_ms", "backoff_ms"},
	{"awf.review.round", "round"}, {"awf.review.verdict", "verdict"}, {"awf.finding.number", "finding"},
	{"awf.question.number", "question"}, {"awf.message.number", "message"},
	{"awf.pull_request.repository", "repo"}, {"awf.pull_request.number", "pr"}, {"awf.pull_request.outcome", "outcome"}, {"awf.pull_request.poll_failures", "failures"},
	{"awf.agent.state", "state"}, {"awf.agent.previous_state", "was"},
}

var longIDKeys = map[string]bool{"awf.paseo.host.id": true, "awf.paseo.workspace.id": true, "awf.paseo.agent.id": true, "awf.dispatch.id": true, "awf.attempt.id": true, "awf.handoff.id": true}

func traceDetail(s tracing.Span) string {
	// An API request reads "operation · actor (role) · status"; other spans list
	// key=value pairs.
	var head, pairs []string
	for _, k := range traceKeys {
		a, ok := s.Attr(k.key)
		if !ok {
			continue
		}
		v := a.String()
		if v == "" {
			continue
		}
		if longIDKeys[k.key] && len(v) > 12 {
			v = v[:12]
		}
		switch k.label {
		case "":
			head = append(head, v)
		case "()":
			if len(head) > 0 {
				head[len(head)-1] += " (" + v + ")"
			}
		default:
			pairs = append(pairs, k.label+"="+v)
		}
	}
	out := strings.Join(head, " · ")
	if len(pairs) > 0 {
		if out != "" {
			out += " · "
		}
		out += strings.Join(pairs, " ")
	}
	return out
}

func traceDuration(s tracing.Span, now time.Time) (string, string) {
	if s.EndTime == nil {
		d := now.Sub(time.Unix(0, s.StartTime))
		if d < 0 {
			d = 0
		}
		return "▶ " + traceDur(d), "▶"
	}
	return traceDur(time.Duration(*s.EndTime - s.StartTime)), s.Status
}

func traceDur(d time.Duration) string {
	switch {
	case d < time.Microsecond:
		return "0s"
	case d < time.Millisecond:
		return fmt.Sprintf("%dµs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
	}
	return roundDuration(d).String()
}

func statusLabel(s tracing.Span) string {
	if s.EndTime == nil {
		return "▶"
	}
	switch s.Status {
	case "error":
		return "err"
	case "ok":
		return "ok"
	}
	return "-"
}

// PrintTrace writes a ticket's spans as a tree, one line per span.
func PrintTrace(out io.Writer, id int64, spans []tracing.Span, opts TraceOptions) error {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	roots := buildTraceTree(spans)
	if opts.Errors {
		roots = keepErrors(roots)
	}
	running, errs, shown := 0, 0, 0
	var count func(ns []*traceNode)
	count = func(ns []*traceNode) {
		for _, n := range ns {
			shown++
			if n.span.EndTime == nil {
				running++
			}
			if n.span.Status == "error" {
				errs++
			}
			count(n.children)
		}
	}
	count(roots)
	meta := map[string]any{"kind": "ticket_trace", "ticket_id": id, "spans": shown, "running": running, "errors": errs}
	var b strings.Builder
	fmt.Fprintf(&b, "# Ticket %d: trace\n\n", id)
	if shown == 0 {
		b.WriteString("No spans recorded.\n")
		return printMarkdown(out, meta, b.String())
	}
	b.WriteString("```text\n")
	day := ""
	for i := 0; i < len(roots); i++ {
		n := roots[i]
		if d := time.Unix(0, n.span.StartTime).UTC().Format("2006-01-02"); d != day {
			day = d
			fmt.Fprintf(&b, "## %s\n", d)
		}
		if !opts.All {
			if j := foldablePolls(roots, i); j > i+1 {
				first, last := roots[i].span, roots[j-1].span
				at := time.Unix(0, first.StartTime).UTC()
				detail := traceDetail(first)
				fmt.Fprintf(&b, "%s %9s  ok   %s · %s (%s–%s, %d polls)\n", at.Format("15:04:05.000"), "×"+strconv.Itoa(j-i), first.Name, detail, at.Format("15:04"), time.Unix(0, last.StartTime).UTC().Format("15:04"), j-i)
				i = j - 1
				continue
			}
		}
		writeTraceNode(&b, n, "", "", opts.Now)
	}
	b.WriteString("```\n")
	return printMarkdown(out, meta, b.String())
}

// foldablePolls returns the end of the run of consecutive root polls of one PR
// starting at i that are ok, have the same outcome and no children.
func foldablePolls(roots []*traceNode, i int) int {
	same := func(a, b *traceNode) bool {
		return b.span.Name == "pull_request.poll" && b.span.Status == "ok" && b.span.EndTime != nil && len(b.children) == 0 && !b.orphan &&
			traceDetail(a.span) == traceDetail(b.span)
	}
	if !same(roots[i], roots[i]) {
		return i
	}
	j := i + 1
	for j < len(roots) && same(roots[i], roots[j]) {
		j++
	}
	return j
}

func writeTraceNode(b *strings.Builder, n *traceNode, indent, branch string, now time.Time) {
	s := n.span
	dur, _ := traceDuration(s, now)
	at := time.Unix(0, s.StartTime).UTC().Format("15:04:05.000")
	line := branch + s.Name
	if d := traceDetail(s); d != "" {
		line += " · " + d
	}
	if n.orphan {
		line += " (parent outside the selection)"
	}
	if s.EndTime == nil {
		line += " · running for " + strings.TrimPrefix(dur, "▶ ")
		dur = strings.TrimPrefix(dur, "▶ ")
	}
	fmt.Fprintf(b, "%s %9s  %-3s  %s%s\n", at, dur, statusLabel(s), indent, line)
	if s.Status == "error" && s.StatusMessage != "" {
		fmt.Fprintf(b, "%s %9s  %-3s  %s  ✗ %s\n", strings.Repeat(" ", len(at)), "", "", indent, s.StatusMessage)
	}
	for _, l := range s.Links {
		reason := ""
		for _, a := range l.Attributes {
			if a.Key == "awf.link.reason" {
				reason = a.String()
			}
		}
		fmt.Fprintf(b, "%s %9s  %-3s  %s  ↪ link %s (%s)\n", strings.Repeat(" ", len(at)), "", "", indent, l.SpanID, reason)
	}
	for i, c := range n.children {
		last := i == len(n.children)-1
		childBranch, next := "├─ ", "│  "
		if last {
			childBranch, next = "└─ ", "   "
		}
		writeTraceNode(b, c, indent+childPrefix(branch, next), childBranch, now)
	}
}

// childPrefix keeps the vertical bar of the parent's branch under its children.
func childPrefix(branch, next string) string {
	if branch == "" {
		return ""
	}
	if strings.HasPrefix(branch, "└") {
		return "   "
	}
	return "│  "
}

func keepErrors(nodes []*traceNode) []*traceNode {
	var out []*traceNode
	for _, n := range nodes {
		n.children = keepErrors(n.children)
		if n.span.Status == "error" || len(n.children) > 0 {
			out = append(out, n)
		}
	}
	return out
}
