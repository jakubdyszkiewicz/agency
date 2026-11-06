# awf

A Go server and CLI for an agentic workflow board. Define project workflows in
YAML, create tickets, and move them between stages. The server owns SQLite;
every CLI operation goes through HTTP.

See the generated [CLI reference](docs/cli.md) for command syntax, flags, and defaults.

For a containerized local play environment with the Paseo UI and board, see
[local Compose development](dev/README.md).

## Run

```sh
mise install
mise run build
./bin/awf serve --db awf.db
```

In another terminal:

```sh
./bin/awf ticket create --title "Build the first workflow" --description "Start small."
# Ticket 1 successfully created.
./bin/awf ticket delete 1
# Deleted ticket 1
```

When dispatched agents cannot reach the same URL as the CLI, start the server
with `AWF_AGENT_SERVER_URL` set to the HTTP URL those agents can reach. The
server uses it for dispatch instructions, handoffs, and approval notifications;
without it, existing local defaults apply. The value must be an HTTP or HTTPS URL
without a query or fragment.

The server defaults to `127.0.0.1:8080`. To connect to another server:

```sh
export AWF_SERVER=http://server-host:8080
./bin/awf ticket create --title "A remote ticket"
./bin/awf ticket delete 1
# Or override the environment for one command:
./bin/awf ticket delete --server http://server-host:8080 2
```

Output defaults to Markdown with YAML frontmatter. Use `awf --help` or append
`--help` to a command for its options. Flags may appear before or after positional arguments.
Errors go to stderr and produce a nonzero exit code; successful output goes to
stdout. All data commands support `-o json` (or `--output json`) for scripts:

```sh
./bin/awf ticket create --title "Scripted ticket" -o json
./bin/awf ticket show 1 -o json
./bin/awf ticket dispatch 1 -o json
./bin/awf ticket transition --to implement 1 -o json
./bin/awf ticket delete 1 -o json
./bin/awf apply -f examples/awf-workflow.yaml -o json
./bin/awf project show example-project -o json
```

`-o markdown` explicitly selects the default (`-o text` is a compatibility alias).
Unsupported output formats are rejected before making any server request.
Every successful data command uses frontmatter
for metadata and a Markdown body. `project show` includes the workflow definition
in a fenced YAML block; apply and delete include a short confirmation.

## Dispatch a ticket

New workflow tickets always start in **backlog**. Dispatch launches an independent
agent in a new worktree; the agent claims the ticket and transitions it to the
workflow's `startStage` before doing that stage's work.

Configure the Paseo project in the applied workflow. Find its `projectKey` in
the local Paseo project registry (`$PASEO_HOME/projects/projects.json`, usually
`~/.paseo/projects/projects.json`), then replace the example key in
[examples/awf-workflow.yaml](examples/awf-workflow.yaml):

```yaml
spec:
  agentRuntime:
    type: paseo
    paseo:
      projectKey: remote:github.com/example/project
  agents:
    - name: developer
      provider:
        kind: codex
        codex:
          thinking: medium
          mode: auto-review
      prompt: Follow project conventions.
  workflows:
    feature:
      initialStage: backlog
      startStage: design
      stages:
        - name: design
          agent: developer
          prompt: Write the design and acceptance criteria.
        - name: done
          terminal: true
```

```sh
./bin/awf apply -f examples/awf-workflow.yaml
./bin/awf ticket create --project example-project --workflow feature --title "A new task"
./bin/awf ticket dispatch 8 --agent-runtime=paseo --paseo-provider=codex --paseo-thinking=medium --base=main
```

Use the ID returned by creation instead of `8`. Runtime settings default to the
start stage’s named agent configuration. Optional overrides are `--agent-runtime`,
`--paseo-provider`, `--paseo-model`, `--paseo-thinking`, and `--paseo-mode`.
`--base` defaults to `main`. The Paseo project, repository directory, workspace,
and branch are derived or generated automatically. This first adapter uses the
local Paseo daemon on the AWF server host and requires the `paseo` CLI on its PATH. It copies the server’s AWF
executable into a dispatch-specific cache directory for the agent, so the target
repository does not need to contain AWF source or a preinstalled AWF binary.

Codex workers default to Paseo's **Auto-review** mode (`auto-review`), so eligible
execution approvals are handled automatically. Set `provider.codex.mode` on the named agent
in the applied workflow or use `--paseo-mode` to override it. Board dispatch uses
the same default.

Dispatch returns after launch and association, without waiting for completion.
The Markdown receipt (or `-o json`) identifies the ticket, runtime, generated
workspace, branch, and agent. The AWF server performs the runtime launch and remains authoritative for ticket data.
The board's agent-thread link is available as soon as the association is stored.
The launcher leaves the stage in backlog; the agent makes the first transition.

An unclaimed backlog ticket is required. A server-side reservation prevents
concurrent or repeated launches. Preparation failures release that reservation.
If the launch outcome cannot be confirmed, the reservation remains and the error
identifies the dispatch and workspace to inspect in Paseo. Do not automatically
retry an unconfirmed launch. Preparation can leave a worktree for inspection.
A launched agent whose association cannot be confirmed is interrupted and its
identity is included in the error. Recovery of unconfirmed launches is manual in
this increment. There is no `--wait`, `--dry-run`, or workspace-selection option.

To generate a handoff without launching anything:

```sh
./bin/awf ticket instructions 8
./bin/awf ticket instructions 8 -o json
```

Instructions include the ticket, current stage prompt, claim command, refresh
command, and next-transition commands. The launcher sends this same Markdown
handoff to the agent. JSON instruction output has `ticket` and `instructions`.

The launcher registers the agent automatically. The handoff's `awf ticket claim`
is an idempotent verification using its Paseo environment. For manually started
agents, `claim` defaults to `PASEO_AGENT_ID`, discovers the host via
`paseo status --json`, and accepts `AWF_PASEO_HOST_ID` and
`AWF_PASEO_WORKSPACE_ID`. Explicit IDs are also supported:

```sh
awf ticket claim 8 --host-id srv_example --workspace-id wks_example --agent-id AGENT_ID
awf ticket claim 8 --host-id srv_example --agent-id NEW_AGENT_ID --handoff
```

One current association is stored per ticket. Repeating the same claim is a
no-op; replacing another association requires explicit `--handoff`. Claim and
release timestamps are retained in SQLite. Links survive completion and server
restarts; deleting a ticket removes its association history. The reserved
`AWF_DISPATCH_ID` environment value connects launch-time claims to their dispatch.
Claim conflict checks apply to associations, not authentication of ticket writes.

## Paseo board plugin

The [AWF Board plugin](plugins/paseo-awf-board) displays live tickets in Paseo.
It uses HTTP to read snapshots and create tickets on the selected AWF server;
it does not access SQLite. Agent dispatch reuses the AWF CLI on the Paseo host.

With AWF running and Paseo plugins enabled, install the local plugin:

```sh
mise run board:install
mise run board:check
mise run board:test
paseo plugin install "$PWD/plugins/paseo-awf-board"
```

Open **AWF Board** in Paseo's sidebar, or use **Open AWF Board** in the workspace
Command Center to open it in a tab. Enter the server URL and press **Connect**
to switch servers. The URL defaults to `http://127.0.0.1:8080` and is saved in
Paseo's host-scoped plugin settings, shared between connected clients and board
surfaces. Addresses are resolved from the Paseo daemon machine.

Tickets are grouped by project, workflow, and stage, including empty stages and
unassigned tickets. Use project/workflow filters and ticket search; click a card
to read its description and current stage prompt. The board refreshes every five
seconds, with a manual **Refresh** button and explicit connection errors. Changing
servers clears the selected ticket and filters.

Use **New ticket** to choose a project and workflow, enter the title and
description, and create a ticket in backlog. The current project/workflow
filters preselect the form. The new ticket opens immediately with its stage
instructions.

Unclaimed backlog tickets have a **Dispatch agent** button on their cards and
in their details. It launches an independent Paseo agent in a new worktree,
using the runtime settings from the applied workflow, and refreshes the board.
Once linked, the button becomes **Open agent thread**. Dispatch returns after
launch; provider execution approvals still happen in the agent thread.

In **Dispatch settings**, set the base branch (default `main`). The AWF server
needs `paseo` on its PATH and access to the local Paseo daemon and workspace.
Neither creation nor dispatch automatically retries; connection or launch errors
are shown with recovery guidance, and the server reservation protects against
duplicate launches.
Deletion and manual transitions remain CLI operations.

Completed cards and ticket details have **Archive ticket**. This hides the ticket
from the default board and archives its linked Paseo workspace. **Show archived**
includes archived records with their archive timestamp; they retain their history.

Linked tickets have **Open agent thread** actions on their cards and in their
details. The plugin resolves the saved agent on its exact Paseo host before
opening the conversation, including after completion. Unknown or offline hosts
show an unavailable action; missing agent threads show a readable error. Ticket
IDs on different AWF servers do not determine the target thread: each card uses
the association returned by its selected AWF server.

After editing the plugin:

```sh
mise run board:check
mise run board:test
paseo plugin reload awf-board
```

The plugin's browser integration tests run against Paseo 0.14.0.
Rebuild and restart an older AWF server to
enable `/api/v1/board`; otherwise the plugin shows an update message.

## Project workflows

Apply the runnable [example configuration](examples/awf-workflow.yaml) while the
server is running:

```sh
./bin/awf apply -f examples/awf-workflow.yaml
./bin/awf project show example-project
./bin/awf ticket create --project example-project --workflow feature --title "Add dark mode"
# The returned ticket starts in backlog.
./bin/awf ticket dispatch 2
./bin/awf ticket transition --to implement 2
./bin/awf ticket show 2
./bin/awf ticket transition --to done 2
```

Use the ID returned by create in place of `2`. All commands accept `--server URL`
or use `AWF_SERVER`. A minimal definition looks like:

```yaml
apiVersion: awf/v1
kind: Project
metadata:
  project: my-project
spec:
  agents:
    - name: developer
      provider:
        kind: codex
        codex: {}
  workflows:
    feature:
      initialStage: backlog
      startStage: design
      stages:
        - name: design
          agent: developer
          prompt: Write the design and acceptance criteria.
        - name: implement
          agent: developer
          prompt: Implement the design and tests.
        - name: done
          terminal: true
      transitions:
        - from: design
          to: implement
        - from: implement
          to: done
```

Agents are a project-level list of named objects. Each agent declares its
provider kind and matching settings block (`codex`, `claude`, `opencode`, or the development
`mock` provider). Stages reference these names; an unknown name or duplicate
agent/stage name is rejected. The start stage's agent supplies dispatch settings.
Stage guidance combines the agent's standing prompt with the current stage prompt.
Provider settings no longer belong under `agentRuntime.paseo`.

Named agent sessions are scoped to each ticket. When the destination stage uses
the same named agent, the transition returns that stage's instructions and the
session continues. When the name changes, AWF records a durable handoff in the
stage-change transaction. Required checks and gates pass before that handoff.

The outgoing response contains `next_action: yield` and handoff status, without
the destination prompt or next-stage commands. The agent must end its turn.
AWF immediately creates a separate top-level Paseo session in the same ticket
worktree, or resumes that ticket's existing session for the destination name.
There is no idle wait or acknowledgement step. AWF records the incoming owner
before sending its standing prompt, stage prompt, ticket context, and instructions
to read the shared design, implementation, and attachments. Each assignment is
identified by its handoff ID; incoming agents must verify that ID against the
current ticket and stop on a stale stage assignment. Handoffs and approval wakeups provide a fresh CLI executable by absolute
path, with the server URL and session identity explicit in each command; resumed
sessions do not need to retain their original shell environment.

Handoffs survive server restarts. Delivery retries are bounded to three attempts;
the ticket and board expose status, attempts, and errors. Named-session history
is available as `agents` on ticket responses, and ticket details link to each
session. Existing sessions keep their runtime model/settings when resumed.
The CLI supplies its Paseo session ID on transitions; requests carrying a session
ID that is no longer the active ticket owner are rejected.

An operator can retry a failed handoff with
`awf ticket transition --to CURRENT_STAGE ID`. This retries delivery without
rerunning checks or creating another stage visit. Uncertain launches are reconciled
using the `awf-handoff=HANDOFF_ID` Paseo label; AWF never blindly launches a second
session after losing a create response.

See [the two-agent workflow](examples/awf-workflow-agents.yaml) for developer →
tester → developer reuse with command checks and human acceptance.

Each project may define multiple named workflows with independent stage lists.
Project, workflow, and stage names contain letters, digits, underscores, or
hyphens and start with a letter or digit. `initialStage` is `backlog` and
`startStage` names the first working stage. Backlog and its initial transition
are added automatically. Legacy definitions whose `initialStage` names a working
stage are normalized to backlog plus that `startStage`. Existing tickets keep
their current stages. Persisted definitions with stage maps, runtime provider
settings, or human approval checks are upgraded when read; new submissions must
use stage lists, named agents, and transition gates. Stage `prompt` and `terminal`
fields and the `transitions` list are optional; backlog cannot be terminal.
Prompts and declared transitions can be inspected through `project show`.

Define instructions under each stage's `prompt` (use YAML `|` for multiline text).
After creation and each transition, the CLI prints a confirmation, ticket context,
the stage's instructions, and complete next-transition commands. For example:

````markdown
---
action: transition
created_at: 2026-10-31T09:00:00Z
id: 2
kind: ticket
next_stages:
  - done
previous_stage: design
project: example-project
stage: implement
terminal: false
title: Add dark mode
updated_at: 2026-10-31T10:00:00Z
workflow: feature
---

# Ticket 2

Ticket 2 successfully transitioned from design to implement.

## Stage instructions

Implement the design and tests.
Run the tests and record the results before moving to done.

## Next steps

When the stage work is complete, execute:

```sh
awf ticket transition --to done 2
```
````

Frontmatter holds metadata such as the ticket ID, title, project, workflow,
stage, timestamps, and next-stage choices. The body separates the confirmation,
optional `Description`, `Stage instructions`, and `Next steps` sections. Prompts
and descriptions keep their Markdown formatting; commands use shell code blocks.

`ticket show` displays the current stage's instructions and next commands when
resuming work. Commands include the ticket ID and preserve a nondefault server
URL. Next steps use declared outgoing transitions, preserving their order. If
there are several, the output lists a command for each choice. If none are
declared for a nonterminal stage, it offers the other workflow stages sorted by
name, without assuming stage order. A terminal stage says no next transition is
required. Workflows without verification keep unrestricted transitions; workflows
with verification offer and accept only declared routes.

Prompts come from the latest applied workflow; edit the YAML and reapply it to
update guidance. Markdown output preserves multiline prompts. Stages without prompts
still show next-step guidance. Setting the current stage again says no transition
was made and returns the current guidance. Failed command verification returns
captured stdout, stderr, and exit status without moving the ticket.

The HTTP API remains JSON, as does CLI output with `-o json`. Ticket responses
include `prompt` when defined, `next_stages` when there are next-stage choices,
and `terminal: true` for terminal stages. Transition responses also include
`previous_stage`. Creation returns backlog guidance and a dispatch command. JSON delete
output is `{"id":2,"deleted":true}`; the HTTP DELETE endpoint still returns `204`.

Without verification, any stage declared in the ticket's workflow is a valid
destination. When any transition has verification, only declared edges are
accepted, preventing an undeclared jump around a check. Setting the current
stage again is a no-op and does not rerun checks. Successful stage
changes update `updated_at` and record the previous stage, destination, and time
in SQLite atomically. Deleting a ticket also deletes its transition records.

Apply validates the whole definition and replaces the project's complete
configuration atomically, without restarting the server. Reapplying an unchanged
definition is a no-op, including changes only to YAML formatting or comments.
Existing tickets use the latest configuration but retain their current stage;
changing `startStage` updates the entry guidance for backlog tickets. Removing a workflow or stage
occupied by tickets is rejected with `409`, leaving the configuration unchanged.
Unoccupied stages and workflows may be removed.

Supply both `--project` and `--workflow` to create a workflow ticket. Creation
without either flag remains supported for unassigned tickets; those cannot
transition. Existing databases migrate automatically on startup, preserving
their tickets as unassigned. Assigning existing tickets or switching their
workflow is not implemented yet.

This version supports the stage definitions shown above. Unknown YAML fields
are rejected, including future artifact, agent-review, and acceptance-action
fields in the archived research sketch. Runnable examples are in `examples/`;
`docs/research/examples/` remains illustrative research.

Use `awf serve --addr 0.0.0.0:8080` to listen on all interfaces. This initial API
has no authentication or TLS; use it on a trusted network. Ctrl-C or SIGTERM
gracefully stops the server. The database file is created automatically in an
existing directory and persists across restarts.

## Command verification

[examples/awf-workflow-commands.yaml](examples/awf-workflow-commands.yaml) implements
the command-check subset of the research format:

```yaml
- from: implement
  to: done
  execution: worker-workspace
  checks:
    - name: unit-tests
      kind: command
      command:
        run: mise run test:unit
        workingDirectory: .
        timeout: 10m
```

`awf ticket transition --to done ID` asks the server to run these checks. The
server resolves the recorded agent's workspace using its local Paseo daemon and
verifies the saved host, workspace, and agent identity. It never accepts a cwd or
passing verdict from the transition request and never falls back to the server's
working directory. AWF and the worker must share the machine for this execution
mode. The server needs Paseo, the project toolchain, and dependencies available.

Commands run through the system shell in the current worker directory, with the
AWF server's environment. `workingDirectory` defaults to `.`; relative
subdirectories are supported, with traversal and symlink escapes rejected.
Checks execute in order and stop at the first nonzero exit, timeout, cancellation,
or execution error. Every retry runs the checks again. The default per-command
timeout is 10 minutes; the maximum command and overall verification duration is
30 minutes. Transition HTTP requests allow this longer duration.

While checks run, the ticket keeps its stage and board reads stay available.
Conflicting transitions, handoffs, deletion, and workflow changes are rejected.
Checks cannot execute concurrently in the same registered workspace. Workers
must pause filesystem writes while awaiting the result; this is cooperative
coordination, not filesystem isolation. Commands inspect the live worktree,
including uncommitted files, rather than an immutable submitted artifact. The
current Git HEAD is recorded when available; it does not identify dirty content.

Success atomically stores the result and stage transition. Failure returns HTTP
`422` with `error` and `verification`, and the CLI exits nonzero. Default Markdown
separates check names, command, directory, exit code, stdout, and stderr; `-o json`
keeps those streams in separate fields. Each stream retains its first 32 KiB and
marks truncation. `ticket show` includes the latest attempt, including failures.
All attempts are saved in SQLite with their workflow digest, check definition,
worker identity, location, timing, and results; stale results cannot authorize a
changed ticket or configuration. A server crash leaves an unfinished attempt
reserved for manual inspection rather than automatically rerunning commands.

Command execution remains synchronous. Git-checkout execution, immutable artifact
validation, agent reviews, and a general asynchronous request API remain research
work. Human gates use the persisted decision and wake-up flow below.

## Human approval gates

Add a human gate to a transition’s `gates` list:

```yaml
- from: implement
  to: done
  gates:
    - name: human-acceptance
```

See [examples/awf-workflow-human.yaml](examples/awf-workflow-human.yaml) for a
complete workflow with command verification followed by human acceptance. A
transition with only gates may omit `execution`; gates do not require a workspace.

When the worker requests the transition, all command checks run first. Reaching an
unaccepted human gate returns HTTP `422` with verification status
`waiting_for_human`, gate records containing stable `id` values, and instructions to end the turn.
The ticket stays in its stage and releases its verification/workspace reservation.
The worker must not approve its own gate, poll, or modify the repository while
waiting. Gates are recorded separately from command-check results.

The human can click **Accept stage** on the board card or ticket details, or run:

```sh
awf ticket accept 11
# For an exact gate, including when there are multiple choices:
awf ticket accept 11 --approval APPROVAL_ID -o json
```

The API is `POST /api/v1/tickets/{id}/accept` with
`{"approval_id":"APPROVAL_ID"}`. The exact ID protects against a stale browser
approving a later stage visit. The CLI resolves the single pending gate from the
current ticket when no ID is supplied. No approval is available until a transition
passes its checks and reaches its gates.

Acceptance saves its timestamp and a wake-up delivery record atomically in
SQLite. It does **not** move the ticket. The server's background sender then
messages the assigned Paseo agent with the approval ID and retry command. It uses
`paseo send --behavior steer --no-wait`, preserving an active turn rather than
interrupting it. On wake-up the worker reads the ticket, confirms its assignment,
and retries the transition. Required command checks run again. Multiple human
gates are exposed together and each requires acceptance.

Approvals are scoped to the ticket, current stage visit, target transition,
named gate, workflow digest, and assigned worker. They are not reusable after
stage re-entry, workflow changes, or reassignment. Current gates are exposed in
`human_gates` on ticket and board responses. Historical acceptance records remain
in SQLite. As with current command checks, this stage approval does not pin an
immutable artifact: workers must leave files unchanged while awaiting approval.

Repeated acceptance is idempotent. Wake-up failures leave acceptance intact and
are shown on the board and in `ticket show`; delivery retries with backoff and
survives server restarts. The board's **Retry wake-up** action (or accepting the
same ID again) can retry a failed send without another decision. `sent` means
Paseo accepted the message, not that the worker finished. Delivery can be repeated
after a connection loss; messages identify the same approval so workers can
tolerate duplicates. A queued message is canceled if its stage or assignment
becomes stale. Unassigned tickets can be accepted and transitioned manually.

This uses the existing trusted-local API model. The endpoint does not yet
authenticate a human identity or distinguish an operator from a worker client;
worker instructions prohibit self-approval. Human-only API authorization remains
separate work. The current sender supports the local Paseo host.

## Archive completed tickets

```sh
awf ticket archive 11
awf ticket archive 11 -o json
awf ticket show 11
```

Only tickets in a terminal stage (such as Done) can be archived. The server saves
`archived_at` in SQLite and keeps the ticket, agent association, verification,
and approval history. Archived tickets cannot transition, dispatch, or change
their agent association. They remain readable by ID. Restore is not implemented.

After saving the ticket archive, AWF uses the saved workspace ID on the linked
local Paseo host. It runs `paseo workspace archive WORKSPACE_ID --json`, archiving
the workspace and everything it owns, including agent threads and terminals.
The workspace disappears from the active Paseo sidebar. An agent that is already
archived or missing does not prevent workspace cleanup. AWF does not guess a
workspace from the agent's name or directory.

Missing or already-archived workspaces and tickets without a workspace do not
block ticket archiving. If Paseo is unavailable, the ticket stays archived and
the receipt explains that workspace cleanup could not be confirmed. Repeat the
same command to retry cleanup; the ticket archive timestamp does not change.
This also repairs tickets archived by older AWF versions that archived only
individual agents. Cleanup is best effort and is not queued for automatic retry.
Remote Paseo hosts are not supported by this adapter.

`POST /api/v1/tickets/{id}/archive` returns `ticket`, `changed`, and `workspace_archive`.
The latter reports `archived`, `not_active` (already archived or not found), `not_linked`, or
`unavailable` with an error explanation. The default board omits archived tickets;
`GET /api/v1/board?include_archived=true` includes them. The board exposes the same
option as **Show archived** and counts archived tickets separately from active
and completed work.

## HTTP API

| Method | Path | Request | Success |
| --- | --- | --- | --- |
| GET | `/api/v1/board` | No body | `200`, `{"projects":[],"tickets":[]}` snapshot |
| POST | `/api/v1/tickets` | `{"title":"Required","description":"Optional"}` | `201`, ticket JSON |
| DELETE | `/api/v1/tickets/{id}` | No body | `204`, no body |
| GET | `/api/v1/tickets/{id}` | No body | `200`, ticket JSON |
| POST | `/api/v1/tickets/{id}/transitions` | `{"to":"implement"}` | `200`, updated ticket JSON |
| POST | `/api/v1/tickets/{id}/accept` | `{"approval_id":"…"}` | `200`, saved approval and wake-up status; stage unchanged |
| POST | `/api/v1/tickets/{id}/archive` | No body | `200`, archived ticket and Paseo workspace cleanup outcome |
| POST | `/api/v1/tickets/{id}/dispatches` | No body | `201`, reserved dispatch with ticket and project configuration |
| POST | `/api/v1/tickets/{id}/dispatches/{dispatch}` | `{"status":"launching"}` or a preparation failure | `204` |
| POST | `/api/v1/tickets/{id}/claim` | `{"runtime":"paseo","host_id":"srv_…","agent_id":"…","workspace_id":"wks_…","handoff":false}` | `200`, ticket JSON with `agent` |
| PUT | `/api/v1/projects` | Project workflow definition as JSON | `200`, `{"project":"my-project","changed":true}` |
| GET | `/api/v1/projects/{project}` | No body | `200`, applied workflow definition |

Tickets have a positive integer ID, title, description, and UTC `created_at` and
`updated_at` timestamps. Workflow tickets also have `project`, `workflow`, and
`stage` fields; creation accepts `project` and `workflow` together. Deleted IDs
are never reused. Titles are trimmed and
must contain non-whitespace characters. Creation accepts at most 1 MiB of JSON.
Invalid input returns `400`; unknown tickets or projects return `404`. API errors
use `{"error":"message"}`. Deletion permanently removes the row.

The board endpoint returns applied project definitions sorted by project name
and tickets sorted by descending ID. Both collections are read in one SQLite
transaction, so configuration and ticket stages belong to the same snapshot.
Empty collections are arrays. Ticket entries include current workflow guidance.

## Development

Install [mise](https://mise.jdx.dev/) and run `mise install` to install the project tools, then `mise run board:install` for the board dependencies. Run `mise tasks` to list all available tasks. SQLite uses the pure Go `modernc.org/sqlite` driver,
so no C compiler or standalone SQLite installation is needed.

```sh
mise run check
mise run test
```

Tests exercise CLI requests against an HTTP server with a real temporary SQLite
database, including persistence across restarts, migration from the original
schema, workflow replacement, transitions, deletion, and failure cases.

The original design notes and illustrative examples are in [docs/research](docs/research).
Artifact checks, asynchronous reviews, worker ownership, full history APIs, and
a web board are future increments.

The Paseo board also has [headless browser integration tests](plugins/paseo-awf-board/e2e/README.md).
They run an isolated Paseo daemon and AWF server together in Docker with temporary
repositories, worktrees and databases, using Paseo's development mock provider.
Playwright and Chromium run on the host and connect through Docker-assigned
loopback ports. Run `mise run board:test:e2e` from the repository root with Docker
running; no desktop session or LLM is required.

### Ticket attachments

Upload reports, screenshots, or logs to a ticket with `awf ticket attachment upload ID FILE`. Optional `--stage` and `--commit` flags record context. Use `attachment list ID`, `attachment download ID ATTACHMENT_ID --file PATH`, and `attachment delete ID ATTACHMENT_ID` to manage them. Uploads are limited to 10 MiB each. The board ticket details also support attachments and previews. Attachment bytes are stored in the AWF SQLite database and removed when the ticket is deleted; include the database in backups.

Attachments are optional evidence, not stage submission requirements or trusted test verdicts. Keep designs, code, and tests in the repository; uploading a report does not run or replace configured checks. Commit context is informational and does not establish check applicability.

### CLI reference

Run `mise run docs:generate` to regenerate [docs/cli.md](docs/cli.md) from the
CLI command synopsis and live flag help. Include the generated diff with CLI
changes so reviewers can inspect the public interface without reading Go code.
`mise run generate` also updates this reference; Go tests and CI reject stale docs.
Keep command synopses in the CLI help up to date when adding commands.

### Server API contract

The server's OpenAPI contract is in [`openapi/openapi.yaml`](openapi/openapi.yaml).
After changing it, regenerate the checked-in Go server code and board client (first run `mise run board:install` if needed):

```sh
mise run generate
```

The Go generator is pinned in `internal/api/generate.go` and the TypeScript generator in the board package. The server validates requests against the embedded contract, and both the CLI and board use generated clients. Do not edit generated files by hand. CI checks that regeneration produces no changes.

### Container integration tests

With Docker running and [mise](https://mise.jdx.dev/) installed, run `mise install` and
`mise run integration`. The Ginkgo suite builds `integration/Dockerfile` once,
then runs specs in parallel in isolated containers. Each spec has its own AWF
server, database, Paseo daemon, Git project and worktrees. The real CLI runs
inside the same container; no host ports are published. Paseo uses its scripted
mock provider, so no real model, credentials or model charges are involved.
Runtime scenarios cover dispatch, workspace verification, named-agent handoffs
and resumption, approval wake-ups, restart persistence and workspace archive.
The minimal production `Dockerfile` remains separate from this test image.

The test image and CI target Paseo `0.14.0`. Set `GINKGO_FLAGS` for extra runner options,
for example `GINKGO_FLAGS=--focus=dispatches mise run integration`. These tests
are excluded from ordinary `go test ./...` runs. Real-provider E2E tests are not
part of either suite.
