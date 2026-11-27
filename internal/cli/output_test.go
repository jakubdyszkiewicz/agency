package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agency/internal/cli"
	"agency/internal/tickets"
	"agency/internal/workflow"
	"go.yaml.in/yaml/v3"
)

func TestMarkdownOutputAndNextCommands(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	srv := httptest.NewServer(authenticatedTestHandler(t, store, ""))
	defer srv.Close()
	t.Setenv("AGENCY_SERVER", srv.URL)
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := cli.Run(context.Background(), args, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if text := run("apply", "-f", "../workflow/testdata/guidance.yaml"); !strings.HasPrefix(text, "---\n") || !strings.Contains(text, "Project example-project applied.") {
		t.Fatal(text)
	}
	if text := run("apply", "-f", "../workflow/testdata/guidance.yaml"); !strings.Contains(text, "changed: false") || !strings.Contains(text, "Project example-project unchanged.") {
		t.Fatal(text)
	}
	projectOutput := run("project", "show", "example-project")
	_, definition, found := strings.Cut(projectOutput, "```yaml\n")
	definition, _, closed := strings.Cut(definition, "\n```\n")
	if !found || !closed {
		t.Fatal(projectOutput)
	}
	if _, err := workflow.Parse(strings.NewReader(definition)); err != nil {
		t.Fatalf("project workflow code block: %v", err)
	}
	title := "Task: \"quoted\"\n---\nnext_stages: wrong"
	created := run("ticket", "create", "--title", title, "--project", "example-project", "--workflow", "feature")
	if !strings.HasPrefix(created, "---\n") {
		t.Fatal(created)
	}
	frontmatter, body, found := strings.Cut(strings.TrimPrefix(created, "---\n"), "\n---\n")
	var metadata struct {
		ID         int64    `yaml:"id"`
		Action     string   `yaml:"action"`
		Title      string   `yaml:"title"`
		Stage      string   `yaml:"stage"`
		NextStages []string `yaml:"next_stages"`
	}
	if err := yaml.Unmarshal([]byte(frontmatter), &metadata); err != nil {
		t.Fatal(err)
	}
	if !found || metadata.ID != 1 || metadata.Action != "create" || metadata.Title != title || metadata.Stage != "backlog" || strings.Join(metadata.NextStages, ",") != "design" || !strings.HasPrefix(body, "\n# Ticket 1\n") {
		t.Fatalf("invalid frontmatter/body separation: %+v\n%s", metadata, created)
	}
	if explicit := run("ticket", "show", "1", "-o", "markdown"); explicit != run("ticket", "show", "1", "-o", "text") {
		t.Fatal("text alias differs from markdown output")
	}
	beforeDispatch := run("ticket", "show", "1", "-o", "json")
	dispatched := run("ticket", "instructions", "1")
	for _, want := range []string{"action: instructions", "You have been assigned ticket 1.", "## Working with agency", "Read the transition response", "## Stage instructions", "Agency assigns the agent during dispatch; agents should not claim the ticket themselves.", "transition to design", "agency ticket show 1", "agency ticket transition 1"} {
		if !strings.Contains(dispatched, want) {
			t.Fatalf("dispatch missing %q:\n%s", want, dispatched)
		}
	}
	// AGENCY_SERVER already names the server, so commands do not repeat it; an
	// explicit --server elsewhere is kept.
	if strings.Contains(dispatched, "--server") {
		t.Fatalf("dispatch repeats AGENCY_SERVER:\n%s", dispatched)
	}
	t.Setenv("AGENCY_SERVER", "http://127.0.0.1:1")
	if explicit := run("ticket", "instructions", "--server", srv.URL, "1"); !strings.Contains(explicit, "agency ticket show --server '"+srv.URL+"' 1") {
		t.Fatalf("explicit server missing:\n%s", explicit)
	}
	t.Setenv("AGENCY_SERVER", srv.URL)
	var handoff struct {
		Ticket       tickets.Ticket `json:"ticket"`
		Instructions string         `json:"instructions"`
	}
	if err := json.Unmarshal([]byte(run("ticket", "instructions", "1", "-o", "json")), &handoff); err != nil {
		t.Fatal(err)
	}
	if handoff.Ticket.ID != 1 || handoff.Ticket.Stage != "backlog" || !strings.Contains(handoff.Instructions, "You have been assigned ticket 1.") || !strings.Contains(handoff.Instructions, "agency ticket transition") {
		t.Fatalf("JSON handoff: %+v", handoff)
	}
	if after := run("ticket", "show", "1", "-o", "json"); after != beforeDispatch {
		t.Fatalf("dispatch changed ticket:\nbefore: %s\nafter: %s", beforeDispatch, after)
	}
	for _, want := range []string{"Ticket 1 successfully created in stage backlog.", "## Stage instructions\n\n", "## Next steps\n\n", "```sh\n", "transition to design", "agency ticket dispatch 1"} {
		if !strings.Contains(created, want) {
			t.Fatalf("create missing %q:\n%s", want, created)
		}
	}
	run("ticket", "transition", "1")
	transitioned := run("ticket", "transition", "1")
	for _, want := range []string{"Ticket 1 successfully transitioned from design to implement.", "Implement the approved design and add tests.\nAddress findings", "agency ticket transition 1"} {
		if !strings.Contains(transitioned, want) {
			t.Fatalf("transition missing %q:\n%s", want, transitioned)
		}
	}
	shown := run("ticket", "show", "1")
	if !strings.Contains(shown, "stage: implement") || !strings.Contains(shown, "agency ticket transition") {
		t.Fatal(shown)
	}
	if resumed := run("ticket", "instructions", "1"); !strings.Contains(resumed, "Implement the approved design and add tests.") || !strings.Contains(resumed, "agency ticket transition") {
		t.Fatal(resumed)
	}

	var structured tickets.Ticket
	if err := json.Unmarshal([]byte(run("ticket", "show", "1", "-o", "json")), &structured); err != nil {
		t.Fatal(err)
	}
	if structured.Stage != "implement" || len(structured.NextStages) != 1 || structured.NextStages[0] != "done" {
		t.Fatalf("JSON guidance: %+v", structured)
	}
	if err := json.Unmarshal([]byte(run("ticket", "transition", "1", "--output=json")), &structured); err != nil {
		t.Fatal(err)
	}
	if structured.PreviousStage != "implement" || structured.Stage != "done" || !structured.Terminal {
		t.Fatalf("JSON transition: %+v", structured)
	}
	if terminal := run("ticket", "show", "1"); !strings.Contains(terminal, "No next transition is required") || strings.Contains(terminal, "agency ticket transition") {
		t.Fatal(terminal)
	}
	if terminal := run("ticket", "instructions", "1"); !strings.Contains(terminal, "No next transition is required") || strings.Contains(terminal, "agency ticket transition") {
		t.Fatal(terminal)
	}
	unassigned := run("ticket", "create", "--title", "Unassigned")
	if !strings.Contains(unassigned, "Ticket 2 successfully created.") || !strings.Contains(unassigned, "no project workflow") || strings.Contains(unassigned, "agency ticket transition") {
		t.Fatal(unassigned)
	}
	if unassigned := run("ticket", "instructions", "2"); !strings.Contains(unassigned, "Report this to the requester") || strings.Contains(unassigned, "agency ticket transition") {
		t.Fatal(unassigned)
	}
	var deleted struct {
		ID      int64 `json:"id"`
		Deleted bool  `json:"deleted"`
	}
	if err := json.Unmarshal([]byte(run("ticket", "delete", "2", "-o=json")), &deleted); err != nil || deleted.ID != 2 || !deleted.Deleted {
		t.Fatalf("JSON delete: %+v %v", deleted, err)
	}
	// No success or guidance output on a rejected command.
	var out bytes.Buffer
	if err := cli.Run(context.Background(), []string{"ticket", "transition", "1", "--to", "missing"}, &out, io.Discard); err == nil || out.Len() != 0 {
		t.Fatalf("failed transition: %q %v", out.String(), err)
	}
	if err := cli.Run(context.Background(), []string{"ticket", "instructions", "2"}, &out, io.Discard); err == nil || !strings.Contains(err.Error(), "404") || out.Len() != 0 {
		t.Fatalf("missing dispatch: %q %v", out.String(), err)
	}
}
