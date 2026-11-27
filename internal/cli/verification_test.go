package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agency/internal/cli"
	"agency/internal/tickets"
	"agency/internal/workflow"

	"github.com/jakubdyszkiewicz/paseo-go-sdk/paseotest"
)

type verificationFixture struct {
	store                   *tickets.Store
	root, directory, dbPath string
	id                      int64
	config                  workflow.Config
	paseo                   *fakePaseo
}

func newVerificationFixture(t *testing.T, command, timeout string) verificationFixture {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "worker")
	for _, path := range []string{filepath.Join(root, "subdir")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile("../../examples/agency-workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := workflow.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w := config.Spec.Workflows["feature"]
	for i := range w.Stages {
		if w.Stages[i].Name == "implement" {
			w.Stages[i].Verification = workflow.Verification{Execution: "worker-workspace", Checks: []workflow.Check{{Name: "unit-tests", Kind: "command", Command: &workflow.Command{Run: command, WorkingDirectory: "subdir", Timeout: timeout}}, {Name: "second", Kind: "command", Command: &workflow.Command{Run: "touch second-ran", WorkingDirectory: "."}}}}
		}
	}
	config.Spec.Workflows["feature"] = w
	dbPath := filepath.Join(dir, "agency.db")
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
	daemon := newFakePaseo(t, root)
	srv := httptest.NewServer(authenticatedTestHandler(t, store, ""))
	t.Cleanup(srv.Close)
	t.Setenv("AGENCY_SERVER", srv.URL)
	return verificationFixture{store, root, dir, dbPath, ticket.ID, config, daemon}
}

// fakePaseo is the daemon of a worker whose workspace is root on host
// local-host. It has no terminals, so command checks cannot run.
type fakePaseo struct {
	local, other *paseotest.Server
}

func newFakePaseo(t *testing.T, root string) *fakePaseo {
	t.Helper()
	f := &fakePaseo{local: paseotest.New(t), other: paseotest.New(t)}
	f.local.ServerID, f.other.ServerID = "local-host", "another-host"
	f.local.Handle("fetch_workspaces_request", paseotest.Reply("fetch_workspaces_response", map[string]any{
		"entries": []any{map[string]any{"id": "workspace", "workspaceDirectory": root, "workspaceKind": "worktree"}}, "pageInfo": map[string]any{"hasMore": false},
	}))
	f.local.Handle("fetch_agent_request", paseotest.Reply("fetch_agent_response", map[string]any{
		"agent": map[string]any{"id": "worker-agent", "cwd": root, "provider": "mock", "status": "idle"}, "error": nil,
	}))
	t.Setenv("AGENCY_SERVER_PASEO_HOST", f.local.Endpoint())
	t.Setenv("AGENCY_SERVER_PASEO_PASSWORD", "")
	return f
}

// use points Agency at the worker's daemon (""), an unreachable one
// ("unavailable") or one on another host ("wrong-host").
func (f *fakePaseo) use(mode string) {
	endpoint := f.local.Endpoint()
	switch mode {
	case "unavailable":
		endpoint = "127.0.0.1:1"
	case "wrong-host":
		endpoint = f.other.Endpoint()
	}
	os.Setenv("AGENCY_SERVER_PASEO_HOST", endpoint)
}

func (f verificationFixture) transition(format string) (string, error) {
	var out bytes.Buffer
	err := cli.Run(context.Background(), []string{"ticket", "transition", strconv.FormatInt(f.id, 10), "-o", format}, &out, io.Discard)
	return out.String(), err
}

func TestCommandVerificationFailsClosedWhenTerminalUnavailable(t *testing.T) {
	f := newVerificationFixture(t, "touch should-not-run", "5s")
	w := f.config.Spec.Workflows["feature"]
	for i := range w.Stages {
		if w.Stages[i].Name == "implement" {
			w.Stages[i].Verification.Gates = []workflow.Gate{{Name: "human"}}
		}
	}
	f.config.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(context.Background(), f.config); err != nil {
		t.Fatal(err)
	}
	before, err := f.store.Get(context.Background(), f.id)
	if err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"markdown", "json"} {
		output, err := f.transition(format)
		var failure *tickets.VerificationFailure
		if !errors.As(err, &failure) || !strings.Contains(failure.Result.Error, "check \"unit-tests\" error") {
			t.Fatalf("expected unavailable verification: %s %v", output, err)
		}
		saved, err := f.store.Get(context.Background(), f.id)
		if err != nil || saved.Stage != "implement" || !saved.UpdatedAt.Equal(before.UpdatedAt) || saved.Verification == nil || saved.Verification.Status != "failed" || len(saved.Verification.Checks) != 1 {
			t.Fatalf("verification changed ticket or lost result: %+v %v", saved, err)
		}
		if len(saved.HumanGates) != 0 {
			t.Fatal("failed checks allowed human gate to open")
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "subdir", "should-not-run")); !os.IsNotExist(err) {
		t.Fatal("command unexpectedly ran")
	}
	if _, err := f.store.Transition(context.Background(), f.id, "design"); !errors.Is(err, tickets.ErrInvalid) {
		t.Fatalf("undeclared route: %v", err)
	}
}

func TestAgentSwitchResponseYieldsWithoutDestinationPrompt(t *testing.T) {
	f := newVerificationFixture(t, "true", "5s")
	c := f.config
	c.Spec.Agents = append(c.Spec.Agents, workflow.AgentDefinition{Name: "tester", Provider: workflow.Provider{Kind: "codex", Codex: &workflow.ProviderSettings{}}})
	w := c.Spec.Workflows["feature"]
	for i := range w.Stages {
		if w.Stages[i].Name == "implement" {
			w.Stages[i].Verification = workflow.Verification{}
		}
	}
	w.Stages = append(w.Stages, workflow.Stage{Name: "testing", Agent: "tester", Prompt: "SECRET-DESTINATION-WORK"})
	c.Spec.Workflows["feature"] = w
	if _, err := f.store.Apply(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PASEO_AGENT_ID", "worker-agent")
	var out bytes.Buffer
	err := cli.Run(context.Background(), []string{"ticket", "transition", strconv.FormatInt(f.id, 10)}, &out, io.Discard)
	output := out.String()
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
