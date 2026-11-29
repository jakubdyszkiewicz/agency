package ticketoutput

import (
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"agency/internal/tickets"
	"agency/internal/verification"
	"agency/internal/workflow"
)

const (
	// historyTailLines and historyTailBytes bound the output the history shows for
	// each stream of a check that did not pass.
	historyTailLines = 20
	historyTailBytes = 2048
)

// roundDuration rounds to 0.1 s below one minute and to whole seconds above.
func roundDuration(d time.Duration) time.Duration {
	if d < time.Minute {
		return d.Round(100 * time.Millisecond)
	}
	return d.Round(time.Second)
}

// shortDuration prints a timeout the way a project writes it: 10m, not 10m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func shortCommit(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}

// checkTimeout is the effective timeout of a check in a definition.
func checkTimeout(c workflow.Check) time.Duration {
	if c.Command != nil {
		if d, err := c.Command.Duration(); err == nil {
			return d
		}
	}
	return 10 * time.Minute
}

// checkEntries pairs every check of the attempt's definition, in order, with its
// result. A result with no matching definition entry is appended in result order.
type checkEntry struct {
	name    string
	timeout time.Duration
	// dir is the configured working directory; the result only has the resolved one.
	dir        string
	attachment *workflow.AttachmentCheck
	result     *verification.CheckResult
}

func checkEntries(v tickets.VerificationResult) []checkEntry {
	var entries []checkEntry
	used := make([]bool, len(v.Checks))
	for _, def := range v.Definition.Checks {
		e := checkEntry{name: def.Name, timeout: checkTimeout(def)}
		if def.Command != nil {
			e.dir = def.Command.WorkingDirectory
		}
		e.attachment = def.Attachment
		for i := range v.Checks {
			if !used[i] && v.Checks[i].Name == def.Name {
				e.result, used[i] = &v.Checks[i], true
				break
			}
		}
		entries = append(entries, e)
	}
	for i := range v.Checks {
		if !used[i] {
			entries = append(entries, checkEntry{name: v.Checks[i].Name, timeout: 10 * time.Minute, result: &v.Checks[i]})
		}
	}
	return entries
}

func (e checkEntry) summary() string {
	r := e.result
	if r == nil {
		return e.name + " not run"
	}
	d := roundDuration(time.Duration(r.DurationMS) * time.Millisecond)
	switch r.Status {
	case "passed":
		return fmt.Sprintf("%s passed %s", e.name, d)
	case "failed":
		if r.ExitCode != nil {
			return fmt.Sprintf("%s failed (exit %d) %s", e.name, *r.ExitCode, d)
		}
		return fmt.Sprintf("%s failed %s", e.name, d)
	case "timed_out":
		return fmt.Sprintf("%s timed_out (%s)", e.name, e.timeout)
	}
	return e.name + " " + r.Status
}

func checkNames(v tickets.VerificationResult) string {
	names := make([]string, len(v.Definition.Checks))
	for i, c := range v.Definition.Checks {
		names[i] = c.Name
	}
	return strings.Join(names, ", ")
}

// CheckSummary is the one-line summary of an attempt's checks, for example
// "check passed 5.9s · test failed (exit 2) 3.4s · integration not run". It is
// empty when the attempt neither ran checks nor skipped them.
func CheckSummary(v tickets.VerificationResult) string {
	if len(v.Checks) > 0 {
		var parts []string
		for _, e := range checkEntries(v) {
			parts = append(parts, e.summary())
		}
		return strings.Join(parts, " · ")
	}
	if len(v.Definition.Checks) == 0 || v.Status != "passed" {
		return ""
	}
	if v.ChecksFrom != "" {
		return fmt.Sprintf("not rerun; %s passed in attempt %s on commit %s, which the review approved.", checkNames(v), v.ChecksFrom, shortCommit(v.Commit))
	}
	return fmt.Sprintf("not rerun; they passed on commit %s before the review approved it.", shortCommit(v.Commit))
}

// writeStageVerification describes what leaving the current stage verifies.
func writeStageVerification(text *strings.Builder, t tickets.Ticket, lead bool) {
	v := t.StageVerification
	if v == nil || t.ArchivedAt != nil || t.Terminal || t.NextAction == "yield" {
		return
	}
	you, your, workspace := "you", "your", "your workspace"
	if lead {
		you, your, workspace = "the worker", "the worker's", "the worker's workspace"
	}
	run := fmt.Sprintf("When %s %s `agency ticket transition %d`", you, map[bool]string{true: "runs", false: "run"}[lead], t.ID)
	fmt.Fprintf(text, "\n## Verification when leaving %s\n\n", t.Stage)
	var then []string
	if r := v.Review; r != nil {
		names := make([]string, len(r.Reviewers))
		for i, x := range r.Reviewers {
			names[i] = fmt.Sprintf("%s (the %s agent)", x.Name, x.Agent)
		}
		then = append(then, fmt.Sprintf("%s reviews %s committed work, at most %d rounds", strings.Join(names, ", "), your, r.Rounds()))
	}
	if len(v.Gates) > 0 {
		names := make([]string, len(v.Gates))
		for i, g := range v.Gates {
			names[i] = g.Name
		}
		then = append(then, "a human must accept: "+strings.Join(names, ", "))
	}
	if len(v.Checks) > 0 {
		fmt.Fprintf(text, "%s, Agency runs these checks in %s, in order, and stops at the first failure:\n\n", run, workspace)
		for _, c := range v.Checks {
			if c.Attachment != nil {
				fmt.Fprintf(text, "- %s: %s\n", c.Name, c.Attachment.Description())
				continue
			}
			command := ""
			where := ""
			if c.Command != nil {
				command = c.Command.Run
				if d := c.Command.WorkingDirectory; d != "" && d != "." {
					where = fmt.Sprintf(" in `%s`", d)
				}
			}
			fmt.Fprintf(text, "- %s: `%s`%s (timeout %s)\n", c.Name, command, where, shortDuration(checkTimeout(c)))
		}
		for _, s := range then {
			fmt.Fprintf(text, "\nThen %s.\n", s)
		}
		if lead {
			fmt.Fprintf(text, "\nAgency reports each check's result and output, so the worker does not need to repeat checks that already passed. Past attempts: `agency ticket verification list %d`.\n", t.ID)
		} else {
			fmt.Fprintf(text, "\nAgency reports each check's result and output, so you do not need to run these checks yourself just before transitioning, and you do not need to repeat checks that already passed. Run whatever you need while working. Past attempts: `agency ticket verification list %d`.\n", t.ID)
		}
		return
	}
	for i, s := range then {
		if i == 0 {
			fmt.Fprintf(text, "%s, %s.\n", run, s)
		} else {
			fmt.Fprintf(text, "Then %s.\n", s)
		}
	}
}

// writeVerificationSummary prints the checks of an attempt briefly: one line
// with a result per check, the attempt's error and its gates. The output of the
// checks is in the history.
func writeVerificationSummary(text *strings.Builder, t tickets.Ticket, result tickets.VerificationResult) {
	if s := CheckSummary(result); s != "" {
		fmt.Fprintf(text, "\nChecks: %s\n", s)
	}
	if result.Error != "" {
		fmt.Fprintf(text, "\n%s\n", result.Error)
	}
	for _, gate := range result.Gates {
		fmt.Fprintf(text, "\n### Gate %s: %s\n\nApproval: %s\n", gate.Name, gate.Status, gate.ID)
		if gate.Status == "pending" {
			text.WriteString("\nWaiting for human approval.\n")
		}
	}
	if len(result.Checks) > 0 {
		fmt.Fprintf(text, "\nRead the output with `agency ticket verification list %d`.\n", t.ID)
	}
}

// PrintVerificationList renders the verification history of a ticket, oldest first.
func PrintVerificationList(out io.Writer, id int64, list []tickets.VerificationResult) error {
	meta := map[string]any{"kind": "verification_list", "ticket_id": id, "count": len(list)}
	var b strings.Builder
	fmt.Fprintf(&b, "# Ticket %d: verification attempts\n\n", id)
	if len(list) == 0 {
		b.WriteString("No transition has been verified yet.\n")
		return printMarkdown(out, meta, b.String())
	}
	noun := "attempts"
	if len(list) == 1 {
		noun = "attempt"
	}
	fmt.Fprintf(&b, "%d %s, oldest first.\n", len(list), noun)
	numbers := map[string]int{}
	for i, v := range list {
		numbers[v.ID] = i + 1
	}
	shortened := false
	for i, v := range list {
		if writeAttempt(&b, i+1, v, numbers) {
			shortened = true
		}
	}
	if shortened {
		fmt.Fprintf(&b, "\nOutput is shortened. The full output of every check (up to 32 KiB per stream) is in `agency ticket verification list %d -o json`.\n", id)
	}
	return printMarkdown(out, meta, b.String())
}

func writeAttempt(b *strings.Builder, n int, v tickets.VerificationResult, numbers map[string]int) bool {
	var shortened bool
	fmt.Fprintf(b, "\n## Attempt %d · %s → %s · %s\n\n", n, v.From, v.To, v.Status)
	took := "running"
	if v.FinishedAt != nil {
		took = "took " + roundDuration(v.FinishedAt.Sub(v.StartedAt)).String()
	}
	fmt.Fprintf(b, "ID %s, started %s, %s.", v.ID, v.StartedAt.UTC().Format(time.RFC3339), took)
	switch {
	case v.Agent != nil && v.Agent.Name != "":
		fmt.Fprintf(b, " The %s agent", v.Agent.Name)
		if v.Commit != "" {
			fmt.Fprintf(b, ", commit %s", shortCommit(v.Commit))
		}
		b.WriteString(".")
	case v.Actor != "":
		fmt.Fprintf(b, " By %s", v.Actor)
		if v.Commit != "" {
			fmt.Fprintf(b, ", commit %s", shortCommit(v.Commit))
		}
		b.WriteString(".")
	case v.Commit != "":
		fmt.Fprintf(b, " Commit %s.", shortCommit(v.Commit))
	}
	b.WriteString("\n")
	if v.Error != "" {
		fmt.Fprintf(b, "\n%s\n", v.Error)
	}
	entries := checkEntries(v)
	switch {
	case len(v.Checks) == 0 && v.ChecksFrom != "":
		if num, ok := numbers[v.ChecksFrom]; ok {
			fmt.Fprintf(b, "\nChecks not rerun; they passed in attempt %d (%s).\n", num, v.ChecksFrom)
		} else {
			fmt.Fprintf(b, "\nChecks not rerun; they passed in attempt %s.\n", v.ChecksFrom)
		}
	case len(v.Checks) == 0 && v.Status == "passed" && len(entries) > 0:
		b.WriteString("\nChecks not rerun; they passed before the review approved the commit.\n")
	case len(entries) > 0 && v.Status != "running":
		b.WriteString("\n")
		for _, e := range entries {
			if e.result == nil {
				fmt.Fprintf(b, "- %s: not run\n", e.name)
				continue
			}
			r := e.result
			fmt.Fprintf(b, "- %s: **%s**", e.name, r.Status)
			if r.ExitCode != nil {
				fmt.Fprintf(b, " · exit %d", *r.ExitCode)
			}
			if e.attachment != nil {
				fmt.Fprintf(b, " · %s", e.attachment.Description())
			} else {
				fmt.Fprintf(b, " · %s · `%s`", roundDuration(time.Duration(r.DurationMS)*time.Millisecond), r.Command)
			}
			if e.dir != "" && e.dir != "." {
				fmt.Fprintf(b, " in `%s`", e.dir)
			}
			if r.Status == "timed_out" {
				fmt.Fprintf(b, " (timeout %s)", shortDuration(e.timeout))
			}
			b.WriteString("\n")
			if r.Error != "" {
				fmt.Fprintf(b, "  %s\n", r.Error)
			}
		}
		for _, e := range entries {
			if e.result == nil {
				continue
			}
			if e.result.Status == "passed" {
				if e.result.Stdout != "" || e.result.Stderr != "" {
					shortened = true
				}
				continue
			}
			for _, s := range []struct {
				name, content string
				truncated     bool
			}{{"stdout", e.result.Stdout, e.result.StdoutTruncated}, {"stderr", e.result.Stderr, e.result.StderrTruncated}} {
				if s.content == "" {
					continue
				}
				if writeTail(b, e.name, s.name, s.content, s.truncated) {
					shortened = true
				}
			}
		}
	}
	if r := v.Review; r != nil {
		fmt.Fprintf(b, "\nReview %s: %s, round %d of %d.\n", r.Reviewer, strings.ReplaceAll(r.Status, "_", " "), r.Round, r.MaxRounds)
	}
	for _, g := range v.Gates {
		fmt.Fprintf(b, "Gate %s: %s (approval %s).\n", g.Name, g.Status, g.ID)
	}
	return shortened
}

// writeTail prints the end of one stream of a failed check and reports whether
// anything was cut.
func writeTail(b *strings.Builder, check, stream, content string, truncated bool) bool {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	total := len(lines)
	cut := false
	if total > historyTailLines {
		lines, cut = lines[total-historyTailLines:], true
	}
	text := strings.Join(lines, "\n")
	if len(text) > historyTailBytes {
		text = text[len(text)-historyTailBytes:]
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
		for !utf8.ValidString(text) && text != "" {
			text = text[1:]
		}
		cut = true
	}
	shown := strings.Count(text, "\n") + 1
	if text == "" {
		shown = 0
	}
	heading := fmt.Sprintf("all %d lines", total)
	if cut {
		heading = fmt.Sprintf("last %d of %d lines", shown, total)
	}
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	fmt.Fprintf(b, "\n### %s %s (%s)\n\n%stext\n%s\n%s\n", check, stream, heading, fence, text, fence)
	if truncated {
		b.WriteString("\nEarlier output was dropped; the last 32 KiB are kept.\n")
	}
	return cut || truncated
}
