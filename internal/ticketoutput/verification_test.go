package ticketoutput_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"agency/internal/ticketoutput"
	"agency/internal/tickets"
	"agency/internal/verification"
	"agency/internal/workflow"
)

func cmdCheck(name, run, dir, timeout string) workflow.Check {
	return workflow.Check{Name: name, Kind: "command", Command: &workflow.Command{Run: run, WorkingDirectory: dir, Timeout: timeout}}
}

func result(name, status string, exit *int, ms int64) verification.CheckResult {
	return verification.CheckResult{Name: name, Kind: "command", Status: status, Command: "mise run " + name, Directory: ".", ExitCode: exit, DurationMS: ms}
}

func intp(i int) *int { return &i }

func TestCheckSummary(t *testing.T) {
	def := workflow.Verification{Checks: []workflow.Check{cmdCheck("check", "mise run check", "", ""), cmdCheck("test", "mise run test", "", ""), cmdCheck("integration", "mise run integration", "", "30m"), cmdCheck("docs", "mise run docs", "", "")}}
	for name, tc := range map[string]struct {
		v    tickets.VerificationResult
		want string
	}{
		"passed, failed with exit code, timed out and not run": {
			tickets.VerificationResult{Status: "failed", Definition: def, Checks: []verification.CheckResult{result("check", "passed", intp(0), 5920), result("test", "failed", intp(2), 3449), result("integration", "timed_out", nil, 1800000)}},
			"check passed 5.9s · test failed (exit 2) 3.4s · integration timed_out (30m0s) · docs not run",
		},
		"default timeout": {
			tickets.VerificationResult{Status: "failed", Definition: workflow.Verification{Checks: []workflow.Check{cmdCheck("slow", "x", "", "")}}, Checks: []verification.CheckResult{result("slow", "timed_out", nil, 600000)}},
			"slow timed_out (10m0s)",
		},
		"error and canceled": {
			tickets.VerificationResult{Status: "failed", Definition: workflow.Verification{Checks: []workflow.Check{cmdCheck("a", "x", "", ""), cmdCheck("b", "x", "", "")}}, Checks: []verification.CheckResult{result("a", "error", nil, 0), result("b", "canceled", nil, 0)}},
			"a error · b canceled",
		},
		"rounding above a minute": {
			tickets.VerificationResult{Status: "passed", Definition: workflow.Verification{Checks: []workflow.Check{cmdCheck("i", "x", "", "")}}, Checks: []verification.CheckResult{result("i", "passed", intp(0), 134400)}},
			"i passed 2m14s",
		},
		"result without definition": {
			tickets.VerificationResult{Status: "passed", Checks: []verification.CheckResult{result("old", "passed", intp(0), 1000)}},
			"old passed 1s",
		},
		"reused with attempt": {
			tickets.VerificationResult{Status: "passed", Commit: "abcdef0123456", ChecksFrom: "ATT3", Definition: def},
			"not rerun; check, test, integration, docs passed in attempt ATT3 on commit abcdef0, which the review approved.",
		},
		"reused without attempt": {
			tickets.VerificationResult{Status: "passed", Commit: "abcdef0123456", Definition: def},
			"not rerun; they passed on commit abcdef0 before the review approved it.",
		},
		"stopped before the checks": {
			tickets.VerificationResult{Status: "failed", Error: "workspace error", Definition: def},
			"",
		},
		"waiting for review": {
			tickets.VerificationResult{Status: "waiting_for_review", Definition: def},
			"",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ticketoutput.CheckSummary(tc.v); got != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func show(t *testing.T, action string, tk tickets.Ticket) string {
	t.Helper()
	var out bytes.Buffer
	if err := ticketoutput.PrintTicket(&out, "", action, "http://127.0.0.1:8080", tk); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestShowSummarizesLastAttemptWithoutOutput(t *testing.T) {
	def := workflow.Verification{Checks: []workflow.Check{cmdCheck("test", "mise run test", "", "")}}
	failed := result("test", "failed", intp(2), 3400)
	failed.Stdout, failed.Stderr = "SECRET-STDOUT", "SECRET-STDERR"
	tk := tickets.Ticket{ID: 20, Title: "t", Project: "p", Workflow: "w", Stage: "implement", Status: tickets.StatusWorking, Verification: &tickets.VerificationResult{ID: "ATT1", From: "implement", To: "testing", Status: "failed", Error: `check "test" failed: exit status 2`, Definition: def, Checks: []verification.CheckResult{failed}}}
	out := show(t, "show", tk)
	for _, want := range []string{"implement → testing: **failed** (attempt ATT1).", "Checks: test failed (exit 2) 3.4s", `check "test" failed: exit status 2`, "Read the output with `agency ticket verification list 20`."} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SECRET") {
		t.Fatalf("output leaked into ticket show:\n%s", out)
	}
	// An attempt that stopped before its checks has no Checks line and no pointer.
	tk.Verification = &tickets.VerificationResult{ID: "ATT2", From: "implement", To: "testing", Status: "failed", Error: "boom", Definition: def}
	if out := show(t, "show", tk); strings.Contains(out, "Checks:") || strings.Contains(out, "verification list") {
		t.Fatalf("unexpected checks:\n%s", out)
	}
}

func stageTicket() tickets.Ticket {
	return tickets.Ticket{ID: 20, Title: "t", Project: "p", Workflow: "w", Stage: "implement", Status: tickets.StatusWorking, NextStages: []string{"done"},
		StageVerification: &workflow.Verification{
			Checks: []workflow.Check{cmdCheck("check", "mise run check", "", ""), cmdCheck("test", "mise run test", "subdir", "30m"), cmdCheck("root", "make", ".", "20s")},
			Review: &workflow.Review{Reviewers: []workflow.Reviewer{{Name: "code-review", Agent: "reviewer"}}},
			Gates:  []workflow.Gate{{Name: "acceptance"}},
		}}
}

func TestStageVerificationSection(t *testing.T) {
	out := show(t, "instructions", stageTicket())
	for _, want := range []string{
		"## Verification when leaving implement",
		"When you run `agency ticket transition 20`, Agency runs these checks in your workspace, in order, and stops at the first failure:",
		"- check: `mise run check` (timeout 10m)",
		"- test: `mise run test` in `subdir` (timeout 30m)",
		"- root: `make` (timeout 20s)",
		"Then code-review (the reviewer agent) reviews your committed work, at most 3 rounds.",
		"Then a human must accept: acceptance.",
		"you do not need to repeat checks that already passed. Run whatever you need while working. Past attempts: `agency ticket verification list 20`.",
		"A transition may run server-side checks, listed under Verification when leaving the stage, and take several minutes.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "in `.`") {
		t.Fatalf("working directory . printed:\n%s", out)
	}
	if strings.Index(out, "## Verification when leaving") > strings.Index(out, "## Working with agency") {
		t.Fatalf("section after instructions:\n%s", out)
	}
}

func TestStageVerificationWithoutChecks(t *testing.T) {
	tk := stageTicket()
	tk.StageVerification.Checks = nil
	out := show(t, "show", tk)
	if !strings.Contains(out, "When you run `agency ticket transition 20`, code-review (the reviewer agent) reviews your committed work, at most 3 rounds.") || !strings.Contains(out, "Then a human must accept: acceptance.") || strings.Contains(out, "repeat checks") {
		t.Fatalf("review and gate sentences:\n%s", out)
	}
	tk.StageVerification.Review = nil
	if out := show(t, "show", tk); !strings.Contains(out, "When you run `agency ticket transition 20`, a human must accept: acceptance.") {
		t.Fatalf("gates only:\n%s", out)
	}
}

func TestStageVerificationOmitted(t *testing.T) {
	tk := stageTicket()
	yield := stageTicket()
	yield.NextAction = "yield"
	archived := stageTicket()
	now := time.Now()
	archived.ArchivedAt = &now
	terminal := stageTicket()
	terminal.Terminal = true
	absent := stageTicket()
	absent.StageVerification = nil
	for name, ticket := range map[string]tickets.Ticket{"yield": yield, "archived": archived, "terminal": terminal, "absent": absent} {
		if out := show(t, "show", ticket); strings.Contains(out, "Verification when leaving") {
			t.Errorf("%s printed the section:\n%s", name, out)
		}
	}
	// A caller that is not the ticket's agent is told to yield and sees no section.
	t.Setenv("PASEO_AGENT_ID", "someone-else")
	tk.Agent = &tickets.Agent{Name: "developer", AgentID: "the-worker"}
	if out := show(t, "show", tk); strings.Contains(out, "Verification when leaving") {
		t.Fatalf("other caller:\n%s", out)
	}
}

func TestStageVerificationForLead(t *testing.T) {
	t.Setenv("AGENCY_TOKEN", leadToken(t))
	out := show(t, "show", stageTicket())
	for _, want := range []string{"When the worker runs `agency ticket transition 20`, Agency runs these checks in the worker's workspace", "reviews the worker's committed work", "so the worker does not need to repeat checks that already passed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "you ") {
		t.Fatalf("lead text addresses the lead as the worker:\n%s", out)
	}
}

func list(t *testing.T, id int64, l []tickets.VerificationResult) string {
	t.Helper()
	var out bytes.Buffer
	if err := ticketoutput.PrintVerificationList(&out, id, l); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestVerificationListEmpty(t *testing.T) {
	out := list(t, 20, nil)
	for _, want := range []string{"kind: verification_list", "ticket_id: 20", "count: 0", "No transition has been verified yet."} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
}

func TestVerificationListAttempts(t *testing.T) {
	start := time.Date(2026, 11, 12, 18, 40, 0, 0, time.UTC)
	end := start.Add(4200 * time.Millisecond)
	def := workflow.Verification{Checks: []workflow.Check{cmdCheck("check", "mise run check", "", ""), cmdCheck("test", "mise run test", "subdir", ""), cmdCheck("integration", "mise run integration", "", "30m")}}
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, "line "+string(rune('a'+i%26)))
	}
	failedTest := result("test", "failed", intp(2), 3400)
	failedTest.Directory, failedTest.Error = "subdir", "exit status 2"
	failedTest.Stdout = strings.Join(lines, "\n") + "\n"
	failedTest.Stderr = "boom ``` fence"
	failedTest.StderrTruncated = true
	first := tickets.VerificationResult{ID: "ATT1", From: "implement", To: "testing", Status: "failed", Error: `check "test" failed: exit status 2`, Agent: &tickets.Agent{Name: "developer"}, Definition: def, StartedAt: start, FinishedAt: &end,
		Checks: []verification.CheckResult{result("check", "passed", intp(0), 5900), failedTest}}
	second := tickets.VerificationResult{ID: "ATT2", From: "implement", To: "testing", Status: "passed", Commit: "abcdef0123", Actor: "agency/pull-request", Definition: def, StartedAt: start.Add(time.Hour),
		Review: &tickets.ReviewSummary{Reviewer: "code-review", Status: "approved", Round: 2, MaxRounds: 3}, ChecksFrom: "ATT1",
		Gates: []tickets.HumanGate{{Name: "acceptance", Status: "accepted", ID: "G1"}}}
	out := list(t, 20, []tickets.VerificationResult{first, second})
	for _, want := range []string{
		"count: 2", "2 attempts, oldest first.",
		"## Attempt 1 · implement → testing · failed",
		"ID ATT1, started 2026-11-12T18:40:00Z, took 4.2s. The developer agent.",
		"- check: **passed** · exit 0 · 5.9s · `mise run check`",
		"- test: **failed** · exit 2 · 3.4s · `mise run test` in `subdir`",
		"  exit status 2",
		"- integration: not run",
		"### test stdout (last 20 of 30 lines)",
		"### test stderr (all 1 lines)",
		"Earlier output was dropped; the last 32 KiB are kept.",
		"````text\nboom ``` fence\n````",
		"## Attempt 2 · implement → testing · passed",
		"running. By agency/pull-request, commit abcdef0.",
		"Checks not rerun; they passed in attempt 1 (ATT1).",
		"Review code-review: approved, round 2 of 3.",
		"Gate acceptance: accepted (approval G1).",
		"Output is shortened. The full output of every check (up to 32 KiB per stream) is in `agency ticket verification list 20 -o json`.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if got := strings.Count(out, "line "); got != 20 {
		t.Fatalf("shows %d output lines, want the last 20", got)
	}
}

func TestVerificationListByteLimitAndPointer(t *testing.T) {
	def := workflow.Verification{Checks: []workflow.Check{cmdCheck("test", "mise run test", "", "")}}
	long := result("test", "failed", intp(1), 1000)
	long.Stdout = strings.Repeat("x", 100) + "\n" + strings.Repeat(strings.Repeat("y", 99)+"\n", 40)
	v := tickets.VerificationResult{ID: "A", From: "s", To: "t", Status: "failed", Definition: def, StartedAt: time.Now(), Checks: []verification.CheckResult{long}}
	out := list(t, 1, []tickets.VerificationResult{v})
	if !strings.Contains(out, "### test stdout (last 20 of 41 lines)") || !strings.Contains(out, "-o json") {
		t.Fatalf("expected the line limit to apply:\n%s", out)
	}
	// More than 2 KiB in 20 lines is cut by bytes.
	long.Stdout = strings.Repeat(strings.Repeat("z", 299)+"\n", 20)
	v.Checks = []verification.CheckResult{long}
	out = list(t, 1, []tickets.VerificationResult{v})
	if !strings.Contains(out, "last 6 of 20 lines") {
		t.Fatalf("expected the byte limit to apply:\n%s", out)
	}
	// Short output of a failing check and no output elsewhere: nothing shortened.
	long.Stdout = "one\ntwo\n"
	long.Stderr = ""
	v.Checks = []verification.CheckResult{long}
	out = list(t, 1, []tickets.VerificationResult{v})
	if !strings.Contains(out, "all 2 lines") || strings.Contains(out, "Output is shortened") {
		t.Fatalf("nothing should be shortened:\n%s", out)
	}
	// Output of a passed check is omitted and counts as shortened.
	passed := result("test", "passed", intp(0), 1000)
	passed.Stdout = "noisy\n"
	v.Status = "passed"
	v.Checks = []verification.CheckResult{passed}
	out = list(t, 1, []tickets.VerificationResult{v})
	if strings.Contains(out, "noisy") || !strings.Contains(out, "Output is shortened") {
		t.Fatalf("passed output:\n%s", out)
	}
}

// leadToken is an unsigned token with the project lead's claims; the renderer
// only peeks at the role.
func leadToken(t *testing.T) string {
	t.Helper()
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"agency","aud":"agency-api","sub":"project/p/lead/lead","role":"project_lead","scope":"tickets:read","iat":1,"exp":9999999999,"jti":"s"}`))
	return "e30." + payload + ".sig"
}

func TestStageVerificationListsAttachmentChecks(t *testing.T) {
	tk := stageTicket()
	tk.StageVerification.Checks = []workflow.Check{
		{Name: "qa-video", Kind: "attachment", Attachment: &workflow.AttachmentCheck{Types: []string{"video/webm", "video/mp4"}}},
		cmdCheck("test", "mise run test", "", ""),
	}
	out := show(t, "instructions", tk)
	for _, want := range []string{"- qa-video: an attachment of type video/webm or video/mp4 uploaded in this stage\n", "- test: `mise run test` (timeout 10m)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "- qa-video: ``") {
		t.Fatalf("attachment check printed as an empty command:\n%s", out)
	}
}
