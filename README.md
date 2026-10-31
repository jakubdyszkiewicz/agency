# awf

A Go server and CLI for an agentic workflow board. Define project workflows in
YAML, create tickets, and move them between stages. The server owns SQLite;
every CLI operation goes through HTTP.

## Run

```sh
go build -o bin/awf ./cmd/awf
./bin/awf serve --db awf.db
```

In another terminal:

```sh
./bin/awf ticket create --title "Build the first workflow" --description "Start small."
# {"id":1,"title":"Build the first workflow","description":"Start small.",...}
./bin/awf ticket delete 1
# Deleted ticket 1
```

The server defaults to `127.0.0.1:8080`. To connect to another server:

```sh
export AWF_SERVER=http://server-host:8080
./bin/awf ticket create --title "A remote ticket"
./bin/awf ticket delete 1
# Or override the environment for one command:
./bin/awf ticket delete --server http://server-host:8080 2
```

Flags go before positional arguments. Use `awf --help` or append `--help` to a
command for its options. Errors go to stderr and produce a nonzero exit code;
creation prints JSON to stdout, including the assigned ID.

## Project workflows

Apply the runnable [example configuration](examples/awf-workflow.yaml) while the
server is running:

```sh
./bin/awf apply -f examples/awf-workflow.yaml
./bin/awf project show example-project
./bin/awf ticket create --project example-project --workflow feature --title "Add dark mode"
# The returned ticket starts in the feature workflow's design stage.
./bin/awf ticket transition --to implement 2
./bin/awf ticket show 2
./bin/awf ticket transition --to done 2
```

Use the ID returned by create in place of `2`. All commands accept `--server URL`
or use `AWF_SERVER`. A minimal definition looks like:

```yaml
apiVersion: awf/v1alpha1
kind: ProjectWorkflows
metadata:
  project: my-project
spec:
  workflows:
    feature:
      initialStage: design
      stages:
        design:
          prompt: Write the design and acceptance criteria.
        implement:
          prompt: Implement the design and tests.
        done:
          terminal: true
      transitions:
        - from: design
          to: implement
        - from: implement
          to: done
```

Each project may define multiple named workflows with independent stage maps.
Project, workflow, and stage names contain letters, digits, underscores, or
hyphens and start with a letter or digit. `initialStage` must name a declared
stage. Stage `prompt` and `terminal` fields and the `transitions` list are optional.
Prompts and declared transitions can be inspected through `project show`.

Define instructions under each stage's `prompt` (use YAML `|` for multiline text).
After a transition, the API and CLI return the destination stage's instructions
in the ticket JSON's `prompt` field, alongside its ID, stage, and other context:

```json
{"id":2,"title":"Add dark mode","project":"example-project","workflow":"feature","stage":"implement","prompt":"Implement the design and tests.\nRun the tests and record the results before moving to done.\n","description":"","created_at":"2026-10-31T09:00:00Z","updated_at":"2026-10-31T10:00:00Z"}
```

An agent invoking the CLI receives these instructions in the command's output.
Creation also returns the initial stage's prompt, and `ticket show` returns the
current stage's prompt when resuming work. Prompts come from the latest applied
workflow; edit the YAML and reapply it to update guidance. They are returned as
literal text, with JSON escaping preserving newlines. A stage without a prompt
omits the field. Setting the current stage again returns its current guidance
without recording another transition. Failed transitions return only an error.

Transitions are immediate: any stage declared in the ticket's workflow is a
valid destination, including backwards moves and moves out of terminal stages.
Declared edges, terminal markers, artifacts, checks, and approvals do not gate
transitions yet. Setting the current stage again is a no-op. Successful stage
changes update `updated_at` and record the previous stage, destination, and time
in SQLite atomically. Deleting a ticket also deletes its transition records.

Apply validates the whole definition and replaces the project's complete
configuration atomically, without restarting the server. Reapplying an unchanged
definition is a no-op, including changes only to YAML formatting or comments.
Existing tickets use the latest configuration but retain their current stage;
changing `initialStage` affects only new tickets. Removing a workflow or stage
occupied by tickets is rejected with `409`, leaving the configuration unchanged.
Unoccupied stages and workflows may be removed.

Supply both `--project` and `--workflow` to create a workflow ticket. Creation
without either flag remains supported for unassigned tickets; those cannot
transition. Existing databases migrate automatically on startup, preserving
their tickets as unassigned. Assigning existing tickets or switching their
workflow is not implemented yet.

This version supports the stage definitions shown above. Unknown YAML fields
are rejected, including the future artifact, verification, and acceptance-action
fields in the archived research sketch. The runnable example is in `examples/`;
`docs/research/examples/` remains illustrative research.

Use `awf serve --addr 0.0.0.0:8080` to listen on all interfaces. This initial API
has no authentication or TLS; use it on a trusted network. Ctrl-C or SIGTERM
gracefully stops the server. The database file is created automatically in an
existing directory and persists across restarts.

## HTTP API

| Method | Path | Request | Success |
| --- | --- | --- | --- |
| POST | `/api/tickets` | `{"title":"Required","description":"Optional"}` | `201`, ticket JSON |
| DELETE | `/api/tickets/{id}` | No body | `204`, no body |
| GET | `/api/tickets/{id}` | No body | `200`, ticket JSON |
| POST | `/api/tickets/{id}/transitions` | `{"to":"implement"}` | `200`, updated ticket JSON |
| POST | `/api/projects/apply` | Project workflow definition as JSON | `200`, `{"project":"my-project","changed":true}` |
| GET | `/api/projects/{project}` | No body | `200`, applied workflow definition |

Tickets have a positive integer ID, title, description, and UTC `created_at` and
`updated_at` timestamps. Workflow tickets also have `project`, `workflow`, and
`stage` fields; creation accepts `project` and `workflow` together. Deleted IDs
are never reused. Titles are trimmed and
must contain non-whitespace characters. Creation accepts at most 1 MiB of JSON.
Invalid input returns `400`; unknown tickets or projects return `404`. API errors
use `{"error":"message"}`. Deletion permanently removes the row.

## Development

Requires Go 1.26 or later. SQLite uses the pure Go `modernc.org/sqlite` driver,
so no C compiler or standalone SQLite installation is needed.

```sh
go test -race ./...
go vet ./...
```

Tests exercise CLI requests against an HTTP server with a real temporary SQLite
database, including persistence across restarts, migration from the original
schema, workflow replacement, transitions, deletion, and failure cases.

The original design notes and illustrative examples are in [docs/research](docs/research).
Transition rules, artifacts and checks, worker ownership, full history APIs, and
a web board are future increments.
