package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"awf/internal/cli"
	"awf/internal/tickets"
	"awf/internal/workflow"
)

func humanFixture(t *testing.T) verificationFixture {
	t.Helper()
	f := newVerificationFixture(t, "printf 'tests passed\\n'", "5s")
	w := f.config.Spec.Workflows["feature"]
	for i := range w.Transitions {
		if w.Transitions[i].Verification != nil {
			checks := w.Transitions[i].Verification.Checks
			w.Transitions[i].Verification.Checks = []workflow.Check{checks[0], {Name: "human-acceptance", Kind: "human-approval"}, checks[1]}
		}
	}
	w.Transitions = append(w.Transitions, workflow.Transition{From: "done", To: "implement"}, workflow.Transition{From: "implement", To: "design"})
	f.config.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(context.Background(), f.config); err != nil {
		t.Fatal(err)
	}
	return f
}

func awaitHumanGate(t *testing.T, f verificationFixture) tickets.HumanGate {
	t.Helper()
	output, err := f.transition("markdown")
	var failure *tickets.VerificationFailure
	if !errors.As(err, &failure) || failure.Result.Status != "waiting_for_human" {
		t.Fatalf("human gate did not block: %s %v", output, err)
	}
	for _, want := range []string{"waiting for human approval", "End your turn and wait", "Do not approve the gate yourself"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing guidance %q in %s", want, output)
		}
	}
	ticket, err := f.store.Get(context.Background(), f.id)
	if err != nil || ticket.Stage != "implement" || len(ticket.HumanGates) != 1 || ticket.HumanGates[0].Status != "pending" {
		t.Fatalf("pending state: %+v %v", ticket, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "second-ran")); !os.IsNotExist(err) {
		t.Fatal("command after human gate ran before acceptance")
	}
	return ticket.HumanGates[0]
}

func TestHumanGateCLIAndDurableWakeup(t *testing.T) {
	f := humanFixture(t)
	gate := awaitHumanGate(t, f)
	ctx := context.Background()
	// Repeated transition requests reuse the same pending gate.
	_, _ = f.transition("json")
	current, _ := f.store.Get(ctx, f.id)
	if len(current.HumanGates) != 1 || current.HumanGates[0].ID != gate.ID {
		t.Fatal("retry created a second approval gate")
	}
	board, err := f.store.Board(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Tickets[0].HumanGates) != 1 {
		t.Fatal("board omitted the pending human gate")
	}
	var out bytes.Buffer
	if err := cli.Run(ctx, []string{"ticket", "accept", strconv.FormatInt(f.id, 10), "-o", "json"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var acceptance tickets.Acceptance
	if err := json.Unmarshal(out.Bytes(), &acceptance); err != nil {
		t.Fatal(err)
	}
	if !acceptance.Changed || acceptance.Approval.Status != "accepted" || acceptance.Approval.AcceptedAt == nil || acceptance.Approval.Wakeup.Status != "pending" {
		t.Fatalf("receipt: %s", out.String())
	}
	still, _ := f.store.Get(ctx, f.id)
	if still.Stage != "implement" {
		t.Fatal("acceptance moved the ticket")
	}
	var acceptedMarkdown bytes.Buffer
	if err := cli.Run(ctx, []string{"ticket", "accept", strconv.FormatInt(f.id, 10)}, &acceptedMarkdown, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(acceptedMarkdown.String(), "accepted_at:") {
		t.Fatalf("missing acceptance timestamp: %s", acceptedMarkdown.String())
	}

	// The callback must observe an already committed acceptance and no held DB lock.
	calls := 0
	err = f.store.DeliverApprovalNotifications(ctx, func(ctx context.Context, agent tickets.Agent, message string) error {
		calls++
		ticket, err := f.store.Get(ctx, f.id)
		if err != nil || ticket.HumanGates[0].Status != "accepted" {
			t.Fatalf("sent before recording approval: %+v %v", ticket, err)
		}
		if agent.AgentID != "worker-agent" || !strings.Contains(message, gate.ID) || !strings.Contains(message, "awf ticket transition --to done "+strconv.FormatInt(f.id, 10)) {
			t.Fatalf("wrong wake-up: %+v %s", agent, message)
		}
		return errors.New("Paseo temporarily unavailable")
	})
	if err != nil || calls != 1 {
		t.Fatalf("delivery: %v calls=%d", err, calls)
	}
	failed, _ := f.store.Get(ctx, f.id)
	if failed.HumanGates[0].Status != "accepted" || failed.HumanGates[0].Wakeup.Status != "failed" {
		t.Fatal("notification failure lost the saved acceptance")
	}
	retried, err := f.store.Accept(ctx, f.id, gate.ID)
	if err != nil || retried.Changed || retried.Approval.Wakeup.Status != "pending" {
		t.Fatalf("idempotent delivery retry: %+v %v", retried, err)
	}
	f.store.Close()
	reopened, err := tickets.Open(f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.DeliverApprovalNotifications(ctx, func(ctx context.Context, agent tickets.Agent, message string) error { calls++; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := reopened.DeliverApprovalNotifications(ctx, func(ctx context.Context, agent tickets.Agent, message string) error {
		t.Fatal("sent a delivered notification twice")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("delivery calls=%d", calls)
	}
	accepted, _ := reopened.Get(ctx, f.id)
	if accepted.HumanGates[0].Wakeup.Status != "sent" || accepted.HumanGates[0].Wakeup.Attempts != 2 {
		t.Fatalf("lost delivery receipt: %+v", accepted.HumanGates)
	}
	passed, err := reopened.Transition(ctx, f.id, "done")
	if err != nil || passed.Stage != "done" || passed.Verification.Status != "passed" || len(passed.Verification.Checks) != 3 {
		t.Fatalf("retry after acceptance: %+v %v", passed, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "second-ran")); err != nil {
		t.Fatal("post-gate command did not run")
	}
	if _, err := reopened.Transition(ctx, f.id, "implement"); err != nil {
		t.Fatal(err)
	}
	_, err = reopened.Transition(ctx, f.id, "done")
	var blocked *tickets.VerificationFailure
	if !errors.As(err, &blocked) || blocked.Result.Status != "waiting_for_human" {
		t.Fatal("an old acceptance authorized a new stage visit")
	}
	newVisit, _ := reopened.Get(ctx, f.id)
	if len(newVisit.HumanGates) != 1 || newVisit.HumanGates[0].ID == gate.ID {
		t.Fatal("stage re-entry reused old gate")
	}
}

func TestStaleHumanAcceptanceAndWrongTicketAreRejected(t *testing.T) {
	for _, change := range []string{"workflow", "handoff", "stage"} {
		t.Run(change, func(t *testing.T) {
			f := humanFixture(t)
			gate := awaitHumanGate(t, f)
			ctx := context.Background()
			other, err := f.store.Create(ctx, tickets.CreateInput{Title: "Other", Project: "example-project", Workflow: "feature"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.Accept(ctx, other.ID, gate.ID); !errors.Is(err, tickets.ErrNotFound) {
				t.Fatalf("cross-ticket acceptance: %v", err)
			}
			switch change {
			case "workflow":
				w := f.config.Spec.Workflows["feature"]
				w.Stages["design"] = workflow.Stage{Prompt: "Changed"}
				f.config.Spec.Workflows["feature"] = w
				if _, err := f.store.Apply(ctx, f.config); err != nil {
					t.Fatal(err)
				}
			case "handoff":
				if _, err := f.store.Claim(ctx, f.id, tickets.ClaimInput{Runtime: "paseo", HostID: "local-host", WorkspaceID: "other", AgentID: "other", Handoff: true}); err != nil {
					t.Fatal(err)
				}
			case "stage":
				if _, err := f.store.Transition(ctx, f.id, "design"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.store.Accept(ctx, f.id, gate.ID); !errors.Is(err, tickets.ErrConflict) {
				t.Fatalf("accepted stale gate after %s: %v", change, err)
			}
			current, _ := f.store.Get(ctx, f.id)
			if len(current.HumanGates) != 0 {
				t.Fatal("stale gate remained on the board")
			}
		})
	}
}

func TestQueuedWakeupIsCanceledAfterReassignment(t *testing.T) {
	f := humanFixture(t)
	gate := awaitHumanGate(t, f)
	ctx := context.Background()
	if _, err := f.store.Accept(ctx, f.id, gate.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Claim(ctx, f.id, tickets.ClaimInput{Runtime: "paseo", HostID: "local-host", AgentID: "replacement", Handoff: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeliverApprovalNotifications(ctx, func(ctx context.Context, agent tickets.Agent, message string) error {
		t.Fatal("woke the replaced agent")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var status string
	if err := db.QueryRow(`SELECT status FROM approval_notifications WHERE approval_id = ?`, gate.ID).Scan(&status); err != nil || status != "canceled" {
		t.Fatalf("stale delivery=%s %v", status, err)
	}
}

func TestHumanOnlyGateWithoutWorkerDoesNotNeedWorkspace(t *testing.T) {
	f := humanFixture(t)
	ctx := context.Background()
	w := f.config.Spec.Workflows["feature"]
	for i := range w.Transitions {
		if w.Transitions[i].Verification != nil {
			w.Transitions[i].Verification = &workflow.Verification{Checks: []workflow.Check{{Name: "owner", Kind: "human-approval"}, {Name: "reviewer", Kind: "human-approval"}}}
		}
	}
	f.config.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(ctx, f.config); err != nil {
		t.Fatal(err)
	}
	ticket, err := f.store.Create(ctx, tickets.CreateInput{Title: "Manual work", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"design", "implement"} {
		if _, err := f.store.Transition(ctx, ticket.ID, stage); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		_, err := f.store.Transition(ctx, ticket.ID, "done")
		var blocked *tickets.VerificationFailure
		if !errors.As(err, &blocked) || blocked.Result.Status != "waiting_for_human" {
			t.Fatalf("gate %d: %v", i, err)
		}
		saved, _ := f.store.Get(ctx, ticket.ID)
		var pending string
		for _, g := range saved.HumanGates {
			if g.Status == "pending" {
				pending = g.ID
			}
		}
		accepted, err := f.store.Accept(ctx, ticket.ID, pending)
		if err != nil || accepted.Approval.Wakeup.Status != "not_applicable" {
			t.Fatalf("manual acceptance: %+v %v", accepted, err)
		}
	}
	finished, err := f.store.Transition(ctx, ticket.ID, "done")
	if err != nil || finished.Stage != "done" {
		t.Fatalf("human-only transition: %+v %v", finished, err)
	}
}
