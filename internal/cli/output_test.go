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

	"awf/internal/cli"
	"awf/internal/server"
	"awf/internal/tickets"
	"awf/internal/workflow"
	"go.yaml.in/yaml/v3"
)

func TestMarkdownOutputAndNextCommands(t *testing.T) {
	store, err := tickets.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	srv := httptest.NewServer(server.New(store))
	defer srv.Close()
	t.Setenv("AWF_SERVER", srv.URL)
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := cli.Run(context.Background(), args, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if text := run("apply", "-f", "../../examples/awf-workflow.yaml"); !strings.HasPrefix(text, "---\n") || !strings.Contains(text, "Project example-project applied.") {
		t.Fatal(text)
	}
	if text := run("apply", "-f", "../../examples/awf-workflow.yaml"); !strings.Contains(text, "changed: false") || !strings.Contains(text, "Project example-project unchanged.") {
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
	if !found || metadata.ID != 1 || metadata.Action != "create" || metadata.Title != title || metadata.Stage != "design" || strings.Join(metadata.NextStages, ",") != "implement" || !strings.HasPrefix(body, "\n# Ticket 1\n") {
		t.Fatalf("invalid frontmatter/body separation: %+v\n%s", metadata, created)
	}
	if explicit := run("ticket", "show", "1", "-o", "markdown"); explicit != run("ticket", "show", "1", "-o", "text") {
		t.Fatal("text alias differs from markdown output")
	}
	command := "awf ticket transition --to implement --server '" + srv.URL + "' 1"
	for _, want := range []string{"Ticket 1 successfully created in stage design.", "## Stage instructions\n\n", "## Next steps\n\n", "```sh\n", "Write the design and acceptance criteria.", command} {
		if !strings.Contains(created, want) {
			t.Fatalf("create missing %q:\n%s", want, created)
		}
	}
	transitioned := run("ticket", "transition", "1", "--to", "implement")
	for _, want := range []string{"Ticket 1 successfully transitioned from design to implement.", "Implement the design and tests.\nRun the tests", "awf ticket transition --to done --server '" + srv.URL + "' 1"} {
		if !strings.Contains(transitioned, want) {
			t.Fatalf("transition missing %q:\n%s", want, transitioned)
		}
	}
	shown := run("ticket", "show", "1")
	if !strings.Contains(shown, "stage: implement") || !strings.Contains(shown, "--to done") {
		t.Fatal(shown)
	}
	if repeated := run("ticket", "transition", "--to", "implement", "1"); !strings.Contains(repeated, "already in stage implement") || strings.Contains(repeated, "successfully transitioned") {
		t.Fatal(repeated)
	}
	var structured tickets.Ticket
	if err := json.Unmarshal([]byte(run("ticket", "show", "1", "-o", "json")), &structured); err != nil {
		t.Fatal(err)
	}
	if structured.Stage != "implement" || len(structured.NextStages) != 1 || structured.NextStages[0] != "done" {
		t.Fatalf("JSON guidance: %+v", structured)
	}
	if err := json.Unmarshal([]byte(run("ticket", "transition", "1", "--to", "done", "--output=json")), &structured); err != nil {
		t.Fatal(err)
	}
	if structured.PreviousStage != "implement" || structured.Stage != "done" || !structured.Terminal {
		t.Fatalf("JSON transition: %+v", structured)
	}
	if terminal := run("ticket", "show", "1"); !strings.Contains(terminal, "No next transition is required") || strings.Contains(terminal, "awf ticket transition") {
		t.Fatal(terminal)
	}
	unassigned := run("ticket", "create", "--title", "Unassigned")
	if !strings.Contains(unassigned, "Ticket 2 successfully created.") || !strings.Contains(unassigned, "no project workflow") || strings.Contains(unassigned, "awf ticket transition") {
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
}
