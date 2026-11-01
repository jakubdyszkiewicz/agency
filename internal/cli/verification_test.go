package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"awf/internal/cli"
	"awf/internal/server"
	"awf/internal/tickets"
	"awf/internal/workflow"
)

type verificationFixture struct {
	store                   *tickets.Store
	root, directory, dbPath string
	id                      int64
	config                  workflow.Config
}

func newVerificationFixture(t *testing.T, command, timeout string) verificationFixture {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "worker")
	tools := filepath.Join(dir, "tools")
	for _, path := range []string{filepath.Join(root, "subdir"), tools} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile("../../examples/awf-workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w := config.Spec.Workflows["feature"]
	for i := range w.Transitions {
		if w.Transitions[i].From == "implement" && w.Transitions[i].To == "done" {
			w.Transitions[i].Verification = workflow.Verification{Execution: "worker-workspace", Checks: []workflow.Check{{Name: "unit-tests", Kind: "command", Command: &workflow.Command{Run: command, WorkingDirectory: "subdir", Timeout: timeout}}, {Name: "second", Kind: "command", Command: &workflow.Command{Run: "touch second-ran", WorkingDirectory: "."}}}}
		}
	}
	config.Spec.Workflows["feature"] = w
	dbPath := filepath.Join(dir, "awf.db")
	store, err := tickets.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err := store.Apply(context.Background(), config); err != nil {
		t.Fatal(err)
	}
	ticket, err := store.Create(context.Background(), tickets.CreateInput{Title: "Verified transition", Project: "example-project", Workflow: "feature"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim(context.Background(), ticket.ID, tickets.ClaimInput{Runtime: "paseo", HostID: "local-host", WorkspaceID: "workspace", AgentID: "worker-agent"}); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"design", "implement"} {
		if _, err := store.Transition(context.Background(), ticket.ID, stage); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]any{"status": map[string]string{"serverId": "local-host"}, "workspaces": []map[string]string{{"workspaceId": "workspace", "cwd": root}}, "agent": map[string]string{"Id": "worker-agent", "Cwd": root}} {
		data, _ := json.Marshal(value)
		if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
case "$1/$2" in
status/--json) cat "$CHECK_FIXTURE/status.json" ;;
workspace/ls) cat "$CHECK_FIXTURE/workspaces.json" ;;
inspect/*) cat "$CHECK_FIXTURE/agent.json" ;;
*) exit 9 ;;
esac
`
	if err := os.WriteFile(filepath.Join(tools, "paseo"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHECK_FIXTURE", dir)
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	srv := httptest.NewServer(server.New(store))
	t.Cleanup(srv.Close)
	t.Setenv("AWF_SERVER", srv.URL)
	return verificationFixture{store, root, dir, dbPath, ticket.ID, config}
}

func (f verificationFixture) transition(format string) (string, error) {
	var out bytes.Buffer
	err := cli.Run(context.Background(), []string{"ticket", "transition", strconv.FormatInt(f.id, 10), "--to", "done", "-o", format}, &out, io.Discard)
	return out.String(), err
}

func TestServerCommandChecksFailWithLogsThenPassOnRetry(t *testing.T) {
	f := newVerificationFixture(t, "printf 'checking worker directory\\n'; pwd; if ! test -f ready.txt; then printf 'missing ready.txt\\n' >&2; exit 7; fi; printf 'ready\\n'", "5s")
	before, _ := f.store.Get(context.Background(), f.id)
	output, err := f.transition("markdown")
	var failure *tickets.VerificationFailure
	if !errors.As(err, &failure) {
		t.Fatalf("expected failed verification: %s %v", output, err)
	}
	for _, want := range []string{"transition blocked", "stage: implement", "requested_stage: done", "#### stdout", "#### stderr", "missing ready.txt", "Exit code: 7", filepath.Join(f.root, "subdir")} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %s", want, output)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "second-ran")); !os.IsNotExist(err) {
		t.Fatal("checks did not stop at the first failure")
	}
	saved, _ := f.store.Get(context.Background(), f.id)
	if saved.Stage != "implement" || !saved.UpdatedAt.Equal(before.UpdatedAt) || saved.Verification == nil || saved.Verification.Status != "failed" || len(saved.Verification.Checks) != 1 {
		t.Fatalf("failed attempt changed stage or lost evidence: %+v", saved)
	}
	jsonOutput, err := f.transition("json")
	if err == nil {
		t.Fatal("failed command returned success")
	}
	var envelope struct {
		Verification tickets.VerificationResult `json:"verification"`
	}
	if err := json.Unmarshal([]byte(jsonOutput), &envelope); err != nil || len(envelope.Verification.Checks) != 1 || *envelope.Verification.Checks[0].ExitCode != 7 || envelope.Verification.Checks[0].Stderr != "missing ready.txt\n" {
		t.Fatalf("structured failure: %s %v", jsonOutput, err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "subdir", "ready.txt"), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	passedOutput, err := f.transition("json")
	if err != nil {
		t.Fatalf("retry: %s %v", passedOutput, err)
	}
	var passed tickets.Ticket
	if err := json.Unmarshal([]byte(passedOutput), &passed); err != nil {
		t.Fatal(err)
	}
	if passed.Stage != "done" || passed.Verification == nil || passed.Verification.Status != "passed" || len(passed.Verification.Checks) != 2 {
		t.Fatalf("passing checks: %+v", passed)
	}
	db, err := sql.Open("sqlite", f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var attempts, moves int
	if err := db.QueryRow(`SELECT count(*) FROM transition_attempts WHERE ticket_id = ?`, f.id).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM ticket_transitions WHERE ticket_id = ? AND to_stage = 'done'`, f.id).Scan(&moves); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || moves != 1 {
		t.Fatalf("attempts=%d, stage moves=%d", attempts, moves)
	}
}

func awaitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("command did not start")
}

func TestVerificationDoesNotHoldDatabaseAndRejectsConflictingWrites(t *testing.T) {
	f := newVerificationFixture(t, "touch started; while test ! -f continue; do sleep 0.02; done", "5s")
	result := make(chan error, 1)
	go func() { _, err := f.store.Transition(context.Background(), f.id, "done"); result <- err }()
	awaitFile(t, filepath.Join(f.root, "subdir", "started"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	saved, err := f.store.Get(ctx, f.id)
	if err != nil || saved.Stage != "implement" || saved.Verification == nil || saved.Verification.Status != "running" {
		t.Fatalf("reads blocked during verification: %+v %v", saved, err)
	}
	if _, err := f.store.Transition(ctx, f.id, "done"); !errors.Is(err, tickets.ErrVerificationBusy) {
		t.Fatalf("duplicate transition: %v", err)
	}
	if err := f.store.Delete(ctx, f.id); !errors.Is(err, tickets.ErrVerificationBusy) {
		t.Fatalf("delete: %v", err)
	}
	if _, err := f.store.Claim(ctx, f.id, tickets.ClaimInput{Runtime: "paseo", HostID: "local-host", AgentID: "other", Handoff: true}); !errors.Is(err, tickets.ErrVerificationBusy) {
		t.Fatalf("handoff: %v", err)
	}
	w := f.config.Spec.Workflows["feature"]
	w.StartStage = "implement"
	f.config.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(ctx, f.config); !errors.Is(err, tickets.ErrConflict) {
		t.Fatalf("workflow change: %v", err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "subdir", "continue"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestVerificationTimesOutAndCannotUseAnotherHostOrSkipRoutes(t *testing.T) {
	f := newVerificationFixture(t, "printf 'before timeout\\n'; sleep 10", "100ms")
	start := time.Now()
	output, err := f.transition("json")
	if err == nil || !strings.Contains(output, "timed_out") || !strings.Contains(output, "before timeout") || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout: %s %v", output, err)
	}
	if err := os.WriteFile(filepath.Join(f.directory, "status.json"), []byte(`{"serverId":"another-host"}`), 0600); err != nil {
		t.Fatal(err)
	}
	output, err = f.transition("json")
	if err == nil || !strings.Contains(output, "another Paseo host") {
		t.Fatalf("remote workspace: %s %v", output, err)
	}
	if _, err := f.store.Transition(context.Background(), f.id, "design"); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("undeclared route bypassed checks: %v", err)
	}
	saved, _ := f.store.Get(context.Background(), f.id)
	if saved.Stage != "implement" {
		t.Fatal("failed checks advanced the stage")
	}
}

func TestCanceledVerificationIsSavedWithoutAdvancing(t *testing.T) {
	f := newVerificationFixture(t, "touch started; sleep 10", "5s")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.store.Transition(ctx, f.id, "done"); done <- err }()
	awaitFile(t, filepath.Join(f.root, "subdir", "started"))
	cancel()
	var failure *tickets.VerificationFailure
	if err := <-done; !errors.As(err, &failure) {
		t.Fatalf("canceled verification returned %v", err)
	}
	f.store.Close()
	reopened, err := tickets.Open(f.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	saved, err := reopened.Get(context.Background(), f.id)
	if err != nil || saved.Stage != "implement" || saved.Verification == nil || saved.Verification.Status != "failed" || saved.Verification.Checks[0].Status != "canceled" {
		t.Fatalf("lost canceled attempt: %+v %v", saved, err)
	}
}

func TestAgentSwitchResponseYieldsWithoutDestinationPrompt(t *testing.T) {
	f := newVerificationFixture(t, "true", "5s")
	c := f.config
	c.Spec.Agents = append(c.Spec.Agents, workflow.AgentDefinition{Name: "tester", Provider: workflow.Provider{Kind: "codex", Codex: &workflow.ProviderSettings{}}})
	w := c.Spec.Workflows["feature"]
	for i := range w.Stages {
		if w.Stages[i].Name == "done" {
			w.Stages[i].Terminal = false
			w.Stages[i].Agent = "tester"
			w.Stages[i].Prompt = "SECRET-DESTINATION-WORK"
		}
	}
	c.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PASEO_AGENT_ID", "worker-agent")
	output, err := f.transition("markdown")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "next_action: yield") || !strings.Contains(output, "End your turn now") || strings.Contains(output, "SECRET-DESTINATION-WORK") || strings.Contains(output, "## Next steps") {
		t.Fatalf("incorrect outgoing instructions: %s", output)
	}
	current, err := f.store.Get(context.Background(), f.id)
	if err != nil || current.Handoff == nil || current.Handoff.Status != "pending" {
		t.Fatalf("handoff not recorded: %+v %v", current, err)
	}
	t.Setenv("PASEO_AGENT_ID", "unrelated-session")
	if _, err := f.transition("json"); err == nil {
		t.Fatal("unrelated session could transition the ticket")
	}
}
