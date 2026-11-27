package ticketoutput

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"agency/internal/tracing"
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
	{"agency.operation", ""}, {"agency.actor", ""}, {"agency.actor.role", "()"}, {"http.response.status_code", ""},
	{"agency.project", "project"}, {"agency.workflow", "workflow"}, {"agency.stage", "stage"},
	{"agency.stage.end_reason", "end"},
	{"agency.transition.from", "from"}, {"agency.transition.to", "to"}, {"agency.attempt.status", "status"},
	{"agency.check.name", "check"}, {"process.exit.code", "exit"}, {"agency.check.status", "status"},
	{"agency.agent.name", "agent"}, {"agency.paseo.host.id", "host"}, {"agency.paseo.workspace.id", "workspace"}, {"agency.paseo.agent.id", "paseo_agent"},
	{"agency.turn.start_reason", "start"}, {"agency.turn.wake_reason", "reason"}, {"agency.turn.end_reason", "end"},
	{"agency.wait.for", "waiting_for"}, {"agency.wait.pull_request", "pr"}, {"agency.wait.gates", "gates"}, {"agency.wait.review_id", "review"}, {"agency.wait.end_reason", "end"},
	{"agency.dispatch.id", "dispatch"}, {"agency.dispatch.status", "status"}, {"agency.dispatch.outcome", "outcome"},
	{"agency.handoff.purpose", "purpose"}, {"agency.handoff.to", "to"}, {"agency.delivery.attempt", "attempt"}, {"agency.delivery.outcome", "outcome"}, {"agency.delivery.backoff_ms", "backoff_ms"},
	{"agency.review.round", "round"}, {"agency.review.verdict", "verdict"}, {"agency.finding.number", "finding"},
	{"agency.question.number", "question"}, {"agency.message.number", "message"},
	{"agency.pull_request.repository", "repo"}, {"agency.pull_request.number", "pr"}, {"agency.pull_request.outcome", "outcome"}, {"agency.pull_request.poll_failures", "failures"},
	{"agency.agent.state", "state"}, {"agency.agent.previous_state", "was"},
}

var longIDKeys = map[string]bool{"agency.paseo.host.id": true, "agency.paseo.workspace.id": true, "agency.paseo.agent.id": true, "agency.dispatch.id": true, "agency.attempt.id": true, "agency.handoff.id": true}

func traceDetail(s tracing.Span) string {
	if s.Name == "ticket" {
		title, _ := s.Attr("agency.ticket.title")
		return strings.TrimSpace("#" + strconv.FormatInt(s.TicketID, 10) + " " + title.String())
	}
	// An API request reads "operation · actor (role) · status"; other spans list
	// key=value pairs.
	var head, pairs []string
	for _, k := range traceKeys {
		// A turn names its agent and what started and ended it; the stage is its
		// parent and the Paseo IDs are in the JSON output.
		if (s.Name == "agent.turn" || s.Name == "ticket.wait") && (k.key == "agency.stage" || strings.HasPrefix(k.key, "agency.paseo.")) {
			continue
		}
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
	// The API does not repeat the ticket on every span.
	spans = append([]tracing.Span(nil), spans...)
	for i := range spans {
		if spans[i].TicketID == 0 {
			spans[i].TicketID = id
		}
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
			if isErrorLine(n.span) {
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
	writeTraceSiblings(&b, roots, "", opts, true)
	b.WriteString("```\n")
	return printMarkdown(out, meta, b.String())
}

// pollFoldKey identifies sibling GitHub polls that fold into one line: the
// same pull request, status, outcome or error message, and no children.
func pollFoldKey(n *traceNode) (string, bool) {
	sp := n.span
	if sp.Name != "pull_request.poll" || sp.EndTime == nil || len(n.children) > 0 || n.orphan {
		return "", false
	}
	repo, _ := sp.Attr("agency.pull_request.repository")
	num, _ := sp.Attr("agency.pull_request.number")
	outcome, _ := sp.Attr("agency.pull_request.outcome")
	return strings.Join([]string{repo.String(), num.String(), sp.Status, outcome.String(), sp.StatusMessage}, "\x00"), true
}

// writeTraceSiblings writes sibling nodes in order. indent is the prefix the
// parent's branch leaves for its children. Consecutive repetitive GitHub polls
// fold into one line unless opts.All is set. Roots (top) are grouped under a
// date line when the UTC day changes.
func writeTraceSiblings(b *strings.Builder, nodes []*traceNode, indent string, opts TraceOptions, top bool) {
	day := ""
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		if top {
			if d := time.Unix(0, n.span.StartTime).UTC().Format("2006-01-02"); d != day {
				day = d
				fmt.Fprintf(b, "## %s\n", d)
			}
		}
		j := i + 1
		if !opts.All {
			if key, ok := pollFoldKey(n); ok {
				for j < len(nodes) {
					k, ok := pollFoldKey(nodes[j])
					if !ok || k != key {
						break
					}
					j++
				}
			}
		}
		branch, next := "", ""
		if !top {
			branch, next = "├─ ", "│  "
			if j == len(nodes) {
				branch, next = "└─ ", "   "
			}
		}
		if j > i+1 {
			first, end := nodes[i].span, nodes[j-1].span
			at := time.Unix(0, first.StartTime).UTC()
			fmt.Fprintf(b, "%s %9s  %-3s  %s%s%s · %s (%s–%s, %d polls)\n", at.Format("15:04:05.000"), "×"+strconv.Itoa(j-i), statusLabel(first), indent, branch+first.Name, "", traceDetail(first),
				at.Format("15:04"), time.Unix(0, end.StartTime).UTC().Format("15:04"), j-i)
			if first.Status == "error" && first.StatusMessage != "" {
				fmt.Fprintf(b, "%s %9s  %-3s  %s  ✗ %s\n", strings.Repeat(" ", len("15:04:05.000")), "", "", indent, first.StatusMessage)
			}
			i = j - 1
			continue
		}
		writeTraceNode(b, n, indent, branch, next, opts)
	}
}

func writeTraceNode(b *strings.Builder, n *traceNode, indent, branch, next string, opts TraceOptions) {
	s := n.span
	now := opts.Now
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
	blank := strings.Repeat(" ", len(at))
	fmt.Fprintf(b, "%s %9s  %-3s  %s%s\n", at, dur, statusLabel(s), indent, line)
	if s.Status == "error" && s.StatusMessage != "" {
		fmt.Fprintf(b, "%s %9s  %-3s  %s  ✗ %s\n", blank, "", "", indent, s.StatusMessage)
	}
	if states := turnStates(s, now); states != "" {
		fmt.Fprintf(b, "%s %9s  %-3s  %s  %s\n", blank, "", "", indent, states)
	}
	for _, l := range s.Links {
		reason := ""
		for _, a := range l.Attributes {
			if a.Key == "agency.link.reason" {
				reason = a.String()
			}
		}
		fmt.Fprintf(b, "%s %9s  %-3s  %s  ↪ link %s (%s)\n", blank, "", "", indent, l.SpanID, reason)
	}
	writeTraceSiblings(b, n.children, indent+next, opts, false)
}

// turnStates summarizes the agent states and wake-ups recorded as events on a
// turn: each state with how long it lasted until the next event or the turn's
// end (▶ for the current state of a running turn).
func turnStates(s tracing.Span, now time.Time) string {
	if s.Name != "agent.turn" {
		return ""
	}
	var states []tracing.Event
	var woken []string
	for _, e := range s.Events {
		switch e.Name {
		case "agent.state":
			states = append(states, e)
		case "turn.wake":
			purpose := "approval"
			for _, a := range e.Attributes {
				if a.Key == "agency.handoff.purpose" {
					purpose = a.String()
				}
			}
			woken = append(woken, purpose)
		}
	}
	sort.SliceStable(states, func(i, j int) bool { return states[i].Time < states[j].Time })
	var parts []string
	for i, e := range states {
		name := ""
		for _, a := range e.Attributes {
			if a.Key == "agency.agent.state" {
				name = a.String()
			}
		}
		end := now.UnixNano()
		if i+1 < len(states) {
			end = states[i+1].Time
		} else if s.EndTime != nil {
			end = *s.EndTime
		}
		d := traceDur(time.Duration(max(end-e.Time, 0)))
		if i+1 == len(states) && s.EndTime == nil {
			d = "▶ " + d
		}
		parts = append(parts, name+" "+d)
	}
	var out []string
	if len(parts) > 0 {
		out = append(out, "states: "+strings.Join(parts, " · "))
	}
	if len(woken) > 0 {
		out = append(out, "woken: "+strings.Join(woken, ", "))
	}
	return strings.Join(out, " · ")
}

// isErrorLine is a span with status error, or a turn whose agent was observed
// in state error or missing.
func isErrorLine(s tracing.Span) bool {
	if s.Status == "error" {
		return true
	}
	if s.Name != "agent.turn" {
		return false
	}
	for _, e := range s.Events {
		if e.Name != "agent.state" {
			continue
		}
		for _, a := range e.Attributes {
			if a.Key == "agency.agent.state" && (a.String() == "error" || a.String() == "missing") {
				return true
			}
		}
	}
	return false
}

func keepErrors(nodes []*traceNode) []*traceNode {
	var out []*traceNode
	for _, n := range nodes {
		n.children = keepErrors(n.children)
		if isErrorLine(n.span) || len(n.children) > 0 {
			out = append(out, n)
		}
	}
	return out
}
