# Agency

A Go server and CLI for an agentic workflow system. Define project workflows in
YAML, create tickets, and move them between stages. The server owns SQLite;
every CLI operation goes through HTTP.

Read the [project documentation](docs/index.md) for setup, features, Project YAML,
environment variables, and the API reference. A running `agency serve` publishes the
searchable documentation site at `/docs/` (for example
`http://127.0.0.1:8080/docs/`); preview it without a server using
`mise run docs:serve` (port 4321).

See the generated [CLI reference](docs/cli.md) for command syntax, flags, and defaults.

For a containerized local play environment with the Paseo UI and the Agency UI plugin, see
[local Compose development](dev/README.md).

## Persistent local installation

Install the host CLI and the Agency UI with `mise install`, `mise run
ui:install`, `mise run local:install`, and `mise run local:ui:install`.
Run the server with Docker Compose and persist its database and signing key;
see [Operations](docs/operations.md) for a host-network setup and GitHub token
rotation. The UI task uses the `paseo` you run outside the repository; set
`PASEO_BIN_DIR` to override it.

## Run

```sh
mise install
mise run build
# Set a secret shared by token issuance and the server (at least 32 bytes).
export AGENCY_SIGNING_KEY="$(openssl rand -hex 32)"
./bin/agency serve
```

In another terminal, set the same `AGENCY_SIGNING_KEY` securely and issue an admin token. Keep the key and token private; anyone with the key can issue admin tokens. Tokens are valid for one year. Agent tokens are passed to Paseo through its `--env` command argument, so other local processes able to inspect the launch command may see them. Run the server and Paseo on a trusted host.

```sh
export AGENCY_TOKEN="$(./bin/agency token issue --name operator)"
./bin/agency ticket create --title "Build the first workflow" --description "Start small."
# Ticket 1 successfully created.
./bin/agency ticket delete 1
# Deleted ticket 1
```

For the Agency UI, enter the Agency server URL and an admin token in its
connection settings. The token is stored in Paseo host plugin settings; protect
access to those settings.

When dispatched agents cannot reach the same URL as the CLI, start the server
with `AGENCY_SERVER_ADVERTISED_URL` set to the HTTP URL those agents can reach. The
server uses it for dispatch instructions, handoffs, and approval notifications;
without it, existing local defaults apply. The value must be an HTTP or HTTPS URL
without a query or fragment.

The server defaults to `127.0.0.1:8080`. To connect to another server:

```sh
export AGENCY_SERVER=http://server-host:8080
./bin/agency ticket create --title "A remote ticket"
./bin/agency ticket delete 1
# Or override the environment for one command:
./bin/agency ticket delete --server http://server-host:8080 2
```

Output defaults to Markdown with YAML frontmatter. Use `agency --help` or append
`--help` to a command for its options. Flags may appear before or after positional arguments.
Errors go to stderr and produce a nonzero exit code; successful output goes to
stdout. All data commands support `-o json` (or `--output json`) for scripts:

```sh
./bin/agency ticket create --title "Scripted ticket" -o json
./bin/agency ticket show 1 -o json
./bin/agency ticket dispatch 1 -o json
./bin/agency ticket transition 1 -o json
./bin/agency ticket delete 1 -o json
./bin/agency apply -f examples/agency-workflow.yaml -o json
./bin/agency project show example-project -o json
```

`-o markdown` explicitly selects the default (`-o text` is a compatibility alias).
Unsupported output formats are rejected before making any server request.
Every successful data command uses frontmatter
for metadata and a Markdown body. `project show` includes the workflow definition
in a fenced YAML block; apply and delete include a short confirmation.

## Dispatch a ticket

New workflow tickets always start in **backlog**. Dispatch launches an independent
agent in a new worktree and moves the ticket into the workflow's first listed
stage when it records the agent, so the agent's work happens, and is traced, in
that stage. The first stage's instructions are the agent's assignment; the move
runs no checks, gates or review.

Name the project's repository in the applied workflow. `spec.repository` is
required and has the form `HOST/OWNER/NAME`. Agency infers the Paseo project key
from it as `remote:` followed by the repository, which is how Paseo keys a
project whose Git remote is that repository. Set `agentRuntime.paseo.projectKey`
only when Paseo keys the project differently (find the key in
`$PASEO_HOME/projects/projects.json`, usually `~/.paseo/projects/projects.json`).
Replace the example repository in
[examples/agency-workflow.yaml](examples/agency-workflow.yaml):

```yaml
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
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
      stages:
        - name: design
          agent: developer
          prompt: Write the design and acceptance criteria.
```

```sh
./bin/agency apply -f examples/agency-workflow.yaml
./bin/agency ticket create --project example-project --workflow feature --title "A new task"
./bin/agency ticket dispatch 8 --agent-runtime=paseo --paseo-provider=codex --paseo-thinking=medium --base=main
```

Use the ID returned by creation instead of `8`. Runtime settings default to the
start stage’s named agent configuration. Optional overrides are `--agent-runtime`,
`--paseo-provider`, `--paseo-model`, `--paseo-thinking`, and `--paseo-mode`.
`--base` defaults to `main`. Dispatch fetches `origin` first and branches from `origin/<base>` when the branch exists there (see [Workflows](docs/workflows.md#where-the-worktree-starts)). The Paseo project, repository directory, workspace,
and branch are derived or generated automatically. The server requires Paseo 0.15.0 or later.
It talks to the daemon over Paseo's WebSocket protocol through the
[Go Paseo SDK](paseo-go-sdk/README.md) and does not need the `paseo` CLI.
Install the `agency` CLI on the Paseo host's PATH for dispatched agents and
handoffs; the target repository does not need to contain Agency source.
For a password-protected daemon,
set `AGENCY_SERVER_PASEO_PASSWORD` on the Agency server so it can authenticate.
Set `AGENCY_SERVER_PASEO_HOST` to the daemon's address; it defaults to
`127.0.0.1:6767`. Agency does not use `PASEO_HOME`, `PASEO_HOST` or
`PASEO_PASSWORD` for server operations.

Codex workers default to Paseo's **Auto-review** mode (`auto-review`), so eligible
execution approvals are handled automatically. Set `provider.codex.mode` on the named agent
in the applied workflow or use `--paseo-mode` to override it. Board dispatch uses
the same default.

Dispatch returns after launch and association, without waiting for completion.
The Markdown receipt (or `-o json`) identifies the ticket, runtime, generated
workspace, branch, and agent. The Agency server performs the runtime launch and remains authoritative for ticket data.
The board's agent-thread link is available as soon as the association is stored.
The launcher moves the ticket from backlog into the first stage; the agent starts there.
A later `agency ticket transition` (by the agent, or by an admin) leaves that first
stage and runs its checks.

An unclaimed backlog ticket is required. A server-side reservation prevents
concurrent or repeated launches. Preparation failures release that reservation.
If the launch outcome cannot be confirmed, the reservation remains, Agency reconciles it with Paseo and the error
identifies the dispatch and workspace. The ticket shows the unconfirmed dispatch
and archiving it abandons the dispatch; do not retry it yourself. Preparation can leave a worktree for inspection.
A launched agent whose association cannot be confirmed is interrupted and its
identity is included in the error, and Agency reconciles that dispatch too. There is no `--wait`, `--dry-run`, or workspace-selection option.

To generate a handoff without launching anything:

```sh
./bin/agency ticket instructions 8
./bin/agency ticket instructions 8 -o json
```

Instructions include the ticket, current stage prompt, refresh
command, and next-transition commands. The launcher sends this same Markdown
handoff to the agent. JSON instruction output has `ticket` and `instructions`.

The launcher registers the agent automatically. Claiming or reassigning an agent
requires an admin token with `workers:manage`; ticket agents cannot claim. For
manual administration, `claim` defaults to `PASEO_AGENT_ID`, discovers the host via
`paseo status --json`, and accepts `AGENCY_PASEO_HOST_ID` and
`AGENCY_PASEO_WORKSPACE_ID`. Explicit IDs are also supported:

```sh
agency ticket claim 8 --host-id srv_example --workspace-id wks_example --agent-id AGENT_ID
agency ticket claim 8 --host-id srv_example --agent-id NEW_AGENT_ID --handoff
```

One current association is stored per ticket. Repeating the same claim is a
no-op; replacing another association requires explicit `--handoff`. Claim and
release timestamps are retained in SQLite. Links survive completion and server
restarts; deleting a ticket removes its association history. The reserved
`AGENCY_DISPATCH_ID` environment value connects launch-time claims to their dispatch.
Claim conflict checks apply to associations, not authentication of ticket writes.

## Agency UI plugin (Paseo)

The [Agency UI plugin](plugins/paseo-agency-ui) displays live tickets in Paseo.
It uses HTTP to read snapshots and create tickets on the selected Agency server;
it does not access SQLite. Agent dispatch reuses the Agency CLI on the Paseo host.

With Agency running and Paseo plugins enabled, install the local plugin:

```sh
mise run ui:install
mise run ui:check
mise run ui:test
paseo plugin install "$PWD/plugins/paseo-agency-ui"
```

Open **Agency UI** in Paseo's sidebar, or use **Open Agency UI** in the workspace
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

In **Dispatch settings**, set the base branch (default `main`). The Agency server
needs access to the Paseo daemon and, for local verification, the workspace.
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
IDs on different Agency servers do not determine the target thread: each card uses
the association returned by its selected Agency server.

After editing the plugin:

```sh
mise run ui:check
mise run ui:test
paseo plugin reload agency-ui
```

The plugin's browser integration tests run against Paseo 0.15.3.
Rebuild and restart an older Agency server to
enable `/api/v1/board`; otherwise the plugin shows an update message.

## Project workflows

Apply the runnable [example configuration](examples/agency-workflow.yaml) while the
server is running:

```sh
./bin/agency apply -f examples/agency-workflow.yaml
./bin/agency project show example-project
./bin/agency ticket create --project example-project --workflow feature --title "Add dark mode"
# The returned ticket starts in backlog.
./bin/agency ticket dispatch 2
./bin/agency ticket transition 2
./bin/agency ticket show 2
./bin/agency ticket transition 2
```

Use the ID returned by create in place of `2`. All commands accept `--server URL`
or use `AGENCY_SERVER`. A minimal definition looks like:

```yaml
apiVersion: agency/v1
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
      stages:
        - name: design
          agent: developer
          prompt: Write the design and acceptance criteria.
        - name: implement
          agent: developer
          prompt: Implement the design and tests.
```

Agents are a project-level list of named objects. Each agent declares its
provider kind and matching settings block (`codex`, `claude`, `opencode`, or the development
`mock` provider). Stages reference these names; an unknown name or duplicate
agent/stage name is rejected. The start stage's agent supplies dispatch settings.
Stage guidance combines the agent's standing prompt with the current stage prompt.
Provider settings no longer belong under `agentRuntime.paseo`.

Set `provider.name` to use a named Paseo provider while retaining the matching
`kind` settings. For example, `kind: codex`, `name: isodev-codex`, and a
`codex` settings block launch Paseo's `isodev-codex` provider. If `name` is
omitted, it defaults to `kind`. A dispatch's `--paseo-provider` overrides the
name for that dispatch; later agent handoffs use their configured provider names.

Named agent sessions are scoped to each ticket. When the destination stage uses
the same named agent, the transition returns that stage's instructions and the
session continues. When the name changes, Agency records a durable handoff in the
stage-change transaction. Required checks and gates pass before that handoff.

The outgoing response contains `next_action: yield` and handoff status, without
the destination prompt or next-stage commands. The agent must end its turn.
Agency immediately creates a separate top-level Paseo session in the same ticket
worktree, or resumes that ticket's existing session for the destination name.
There is no idle wait or acknowledgement step. Agency records the incoming owner
before sending its standing prompt, stage prompt, ticket context, and instructions
to read the shared design, implementation, and attachments. Each assignment is
identified by its handoff ID; incoming agents must verify that ID against the
current ticket and stop on a stale stage assignment. Handoffs and approval wakeups provide a fresh CLI executable by absolute
path, with the server URL and session identity explicit in each command; resumed
sessions do not need to retain their original shell environment.

Handoffs survive server restarts. Agency delivers up to eight handoffs at once, one
at a time per ticket, so a ticket's handoffs, answers and messages arrive in
order. Delivery retries are bounded to three attempts;
the ticket and board expose status, attempts, and errors. Named-session history
is available as `agents` on ticket responses, and ticket details link to each
session. Existing sessions keep their runtime model/settings when resumed.
The CLI supplies its Paseo session ID on transitions; requests carrying a session
ID that is no longer the active ticket owner are rejected.

An operator can retry a failed handoff with
`agency ticket transition ID`. This retries delivery without
rerunning checks or creating another stage visit. Uncertain launches are reconciled
using the `agency-handoff=HANDOFF_ID` Paseo label; Agency never blindly launches a second
session after losing a create response.

See [the two-agent workflow](examples/agency-workflow-agents.yaml) for a developer → tester handoff with human acceptance.

Each project may define multiple named workflows with independent stage lists.
Project, workflow, and stage names contain letters, digits, underscores, or
hyphens and start with a letter or digit. New tickets begin in the implicit
`backlog` stage. The first listed stage is the start stage; subsequent stages
are executed in list order, followed by the implicit terminal `done` stage.
Stage `prompt` and `verification` fields are optional. `backlog` and `done`
are reserved and must not appear in the list.
A stage’s verification runs before advancing, including the final working stage’s
verification before entering `done`. Prompts and verification requirements can be
inspected through `project show`.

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
agency ticket transition 2
```
````

Frontmatter holds metadata such as the ticket ID, title, project, workflow,
stage, timestamps, and next-stage choices. The body separates the confirmation,
optional `Description`, `Stage instructions`, and `Next steps` sections. Prompts
and descriptions keep their Markdown formatting; commands use shell code blocks.

`ticket show` displays the current stage's instructions and next commands when
resuming work. Commands include the ticket ID and preserve a nondefault server
URL. Next steps offer the next listed stage. A terminal stage says no next
transition is required.

Prompts come from the latest applied workflow; edit the YAML and reapply it to
update guidance. Markdown output preserves multiline prompts. Stages without prompts
still show next-step guidance. Failed command verification blocks
the transition without moving the ticket.

The HTTP API remains JSON, as does CLI output with `-o json`. Ticket responses
include `prompt` when defined, `next_stages` when there are next-stage choices,
`terminal: true` for terminal stages, and `stage_verification` when leaving the
current stage runs checks, a review or gates. Transition responses also include
`previous_stage`. Creation returns backlog guidance and a dispatch command. JSON delete
output is `{"id":2,"deleted":true}`; the HTTP DELETE endpoint still returns `204`.

Only the next listed stage is accepted, and verification configured on the
current stage must pass before advancing. Successful stage
changes update `updated_at` and record the previous stage, destination, and time
in SQLite atomically. Deleting a ticket also deletes its transition records.

Apply validates the whole definition and replaces the project's complete
configuration atomically, without restarting the server. Reapplying an unchanged
definition is a no-op, including changes only to YAML formatting or comments.
Existing tickets use the latest configuration but retain their current stage;
changing the first listed stage updates the entry guidance for backlog tickets. Removing a workflow or stage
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

The API lives under `/api/v1/`. The server also publishes the documentation site,
embedded in the binary, at `/docs/` without authentication, and redirects `/` there.

Set `AGENCY_SERVER_ADDR=0.0.0.0:8080` to listen on all interfaces. The API uses bearer tokens but does not provide TLS itself; use a trusted network or a TLS-terminating proxy. Ctrl-C or SIGTERM
gracefully stops the server. The database file is created automatically in an
existing directory and persists across restarts.

## Command verification

Command checks run in the ticket's claimed Paseo workspace on the configured
Paseo host. Agency creates a fresh terminal for each check, runs checks in order,
and stops at the first failure. A failed check, timeout, or unavailable terminal
blocks the transition and records the result. Human gates open only after checks
pass. The working directory must resolve inside the workspace.

`agency ticket show` summarizes the last attempt's checks in one line and lists, under
*Verification when leaving STAGE*, the checks, review and gates the current stage
will run (`stage_verification` in the ticket response; workers read it without
project access). `agency ticket verification list ID [-o json]` shows every attempt
with tails of failed output; `-o json` has the full output. When a review approved
a commit whose checks already passed, the final attempt reruns nothing and names the
attempt that ran them (`checks_from`). Stage agents are told that Agency runs these
checks when they transition, so they need not repeat checks that already passed.

## Ticket trace

Agency records a trace of everything it does for a ticket (API mutations and their
actor, Paseo calls, each check, handoff deliveries and retries, reviews, questions,
messages, GitHub polls, agent state changes) as OpenTelemetry-compatible spans in a
separate SQLite file, `AGENCY_SERVER_TRACE_DB_PATH`. `agency ticket trace ID [--errors]
[--since 2h] [-o json]` prints it as a tree; the admin, the project lead and the
ticket's own worker can read it. The board's ticket details show it as a Trace
section with a nested timeline, folded polls and an errors-only filter. See [docs/ticket-traces.md](docs/ticket-traces.md).

Terminal output combines stdout and stderr in the result's `stdout` field. Paseo
retains a bounded terminal scrollback; output may be truncated. Commands require
a POSIX shell and `base64` on the Paseo host, and encoded commands are limited
to 3000 bytes. A lost terminal is reported as an error, never as a pass.

[examples/agency-workflow-commands.yaml](examples/agency-workflow-commands.yaml)
shows a workflow with a command check.

## Agent review

A stage can require another named agent to review its work before it advances.
Review is a kind of transition verification, evaluated after command checks and
before human gates:

```yaml
- name: design
  agent: designer
  verification:
    execution: worker-workspace
    review:
      maxRounds: 3                    # 1..10, defaults to 3
      reviewers:
        - name: design-review
          agent: design-reviewer      # a different named agent
          prompt: Check the design is complete and testable.
    gates:
      - name: human-acceptance
```

[examples/agency-workflow-review.yaml](examples/agency-workflow-review.yaml) is a
complete workflow. A review requires `execution: worker-workspace`, a stage
`agent`, and exactly one reviewer whose agent exists and differs from the stage
agent. The terms: the **stage agent** is `stage.agent`; the **reviewer** is the
agent in `review.reviewers`; an **admin** holds `guards:approve`.

How a review runs:

1. The stage agent commits its work and runs `agency ticket transition`. Agency checks
   Git itself in the worker workspace (no uncommitted changes, current `HEAD`,
   the merge base with the dispatch base) and opens round 1. The response is
   HTTP `422` with status `waiting_for_review` and `next_action: yield`, and the
   ticket stays in its stage. Agency hands the ticket to the reviewer's session
   with the usual durable agent handoff.
2. The reviewer reviews the whole branch (`git diff BASE..HEAD`, printed by
   `agency ticket review show`), adds findings with
   `agency ticket review finding add` (`--severity blocking|suggestion`, optional
   `--file`/`--line`, or `-f findings.yaml`), then `agency ticket review submit`.
   Pending findings can be edited or deleted until submitted. The reviewer must
   not change the shared worktree: submitting fails if it is dirty or `HEAD`
   moved.
3. Agency derives the verdict. No open blocking findings: `approved`. Otherwise
   `changes_requested`, or `escalated` when the round was the last one.
4. After `changes_requested` the stage agent fixes and commits, or disputes with
   a reason, every open blocking finding (`agency ticket review reply ID F1 --fixed`
   or `--dispute -m MESSAGE`) and runs `agency ticket transition` again. Later
   rounds review only `previous..HEAD`: the reviewer resolves or reopens each
   fixed or disputed finding (`--resolve`, `--reopen -m MESSAGE`) and may raise
   new findings only on files changed in that round. History must not be
   rewritten and a `fixed` answer needs a new commit.
5. At the round limit unresolved findings escalate and the ticket's status is
   `awaiting_gate`. An admin decides each escalated finding:
   `agency ticket review decide ID F2 --dismiss|--uphold [-m MESSAGE]` or
   `--all`. If everything is dismissed the review is approved; any upheld
   finding grants one more round in which it must be fixed (it cannot be
   disputed).
6. When the review is approved Agency wakes the stage agent, which requests the
   transition again. The approval is bound to the approved commit: command
   checks that passed on it are not run again, and a later commit opens a new
   round. Gates then apply as usual.
7. Suggestions never block approval, but the stage agent must decide each one
   before it can advance: `agency ticket review reply ID F1 --applied [-m MESSAGE]`
   after committing the change, or `--declined -m REASON`. This works while the
   review is `changes_requested` or `approved`; applying after approval needs a
   commit and therefore another review round, declining does not.

A review belongs to one stage visit and workflow digest, like a gate: applying a
different workflow cancels the active review and the next transition request
starts a new one at round 1. Archiving a ticket cancels it too. Reviews, rounds,
findings and threads of earlier stages stay readable
(`GET /api/v1/tickets/{id}/reviews`, the ticket's `review` summary, and the
board). The review base is the dispatch base stored when the ticket was
dispatched.

Authorization: agent sessions receive the project-agent scope `ticket:review`.
It is an upper bound; Agency derives the role on every request from the token's
agent name and the applied workflow, so only the reviewer can add findings,
submit, or resolve and reopen, and only the stage agent can answer with fixed or
disputed. Admins cannot add findings; decisions use the existing
`guards:approve` scope. Agent sessions started before `ticket:review` existed
must be dispatched again.

## Pull request stage

A stage with a `pullRequest` block makes its agent open a pull request and look
after it until a human merges it. The agent does all the work on GitHub with
`gh` and `git`, as a bot account whose credentials live in the agent's own
environment. Agency polls GitHub itself with read-only access and wakes the agent
in rounds when something needs it: a failed check, a review thread or comment
without an answer, a merge conflict, a branch behind its base, or a push by
someone else. While it waits for CI or reviewers the agent is not running. Agency
never merges and never posts to GitHub; when a human merges the PR it moves the
ticket to the next stage. [docs/pull-request-design.md](docs/pull-request-design.md)
describes the design in full; [examples/agency-workflow-pull-request.yaml](examples/agency-workflow-pull-request.yaml)
is a complete workflow.

```yaml
spec:
  repository: github.com/example/project
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
        - name: pull-request
          agent: developer
          prompt: Open the PR with gh, following the repository's PR template.
          pullRequest:
            maxRounds: 20   # 1 to 100; how often Agency may wake the agent before an admin must act
            requireUpToDate: false   # true: Agency requires the branch to contain its base, even without branch protection
```

A pull request stage needs an `agent`, a Paseo agent runtime and a `github.com`
repository, and has no `verification` block. A workflow has at most one. The
PR's base branch is the branch the ticket was dispatched from (`--base`); when
that is a tag or a commit, any base is accepted.

The Agency server needs the `gh` CLI (the Docker image includes it) and a
read-only token in `AGENCY_SERVER_GITHUB_TOKEN` or a rotating token file via
`AGENCY_SERVER_GITHUB_TOKEN_FILE`. Without it, applying the
project still works, but starting a watch fails with an explanation. Use a
fine-grained personal access token limited to the repositories, with read access
to Metadata, Pull requests, Issues, Checks, Commit statuses, Actions and
Contents. `AGENCY_SERVER_GITHUB_POLL_INTERVAL` (default `60s`, at most `15m`; every poll
spends GitHub rate limit) sets how often one server loop polls every watched PR, in batches of up
to 20. The bot account of the agent needs write access to push, open PRs,
comment and re-run workflows, but must not be able to merge: require an approval
and restrict who can update the base branch.

The agent runs `agency ticket transition` once it has pushed and opened the PR;
Agency finds the PR for the ticket's branch, checks its base and head, and starts
watching it. In each round the agent runs `agency ticket show` to see its items
(`T1` threads, `C1` comments and review bodies, `K1` failed checks) and
conditions, handles them with `gh` and `git`, and runs `agency ticket transition`
again; Agency checks that the worktree is clean, the head is pushed, history was
not rewritten and every item has an answer or a new commit. The agent always
merges the base into its branch and never rebases or force-pushes. Review
threads count whoever the author; conversation comments and review bodies by
GitHub Apps (`Bot` authors) are ignored.

```sh
agency ticket pr escalate 42 -m "CI fails on main"   # agent: stop and ask an admin
agency ticket pr resume 42 [--rounds N] [-m MESSAGE]  # admin: continue, or start over after a closed PR
agency ticket transition 42                            # admin: move on without a merge, only when no PR is open
```

When the round limit is reached or the agent escalates, the ticket is
`awaiting_gate` until an admin resumes it. A closed PR leaves the ticket
`awaiting_input`: reopen the PR on GitHub, run `pr resume` with a message to
make the agent open a new PR, archive the ticket, or move it on. Archiving ends
the watch without touching the PR. Poll failures retry with exponential
backoff; after five in a row the ticket is `failed` until polling recovers.

## Human approval gates

Add a human gate to the current stage's `verification.gates` list:

```yaml
- name: implement
  verification:
    gates:
      - name: human-acceptance
```

See [examples/agency-workflow-human.yaml](examples/agency-workflow-human.yaml) for a
complete workflow with human acceptance. A
transition with only gates may omit `execution`; gates do not require a workspace.

When the worker requests the transition, reaching an
unaccepted human gate returns HTTP `422` with verification status
`waiting_for_human`, gate records containing stable `id` values, and instructions to end the turn.
The ticket stays in its stage and releases its verification/workspace reservation.
The worker must not approve its own gate, poll, or modify the repository while
waiting. Gates are recorded separately from command-check results.

The human can click **Accept stage** on the board card or ticket details, or run:

```sh
agency ticket accept 11
# For an exact gate, including when there are multiple choices:
agency ticket accept 11 --approval APPROVAL_ID -o json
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
and retries the transition. Multiple human
gates are exposed together and each requires acceptance.

Approvals are scoped to the ticket, current stage visit, target transition,
named gate, workflow digest, and assigned worker. They are not reusable after
stage re-entry, workflow changes, or reassignment. Current gates are exposed in
`human_gates` on ticket and board responses. Historical acceptance records remain
in SQLite. This stage approval does not pin an
immutable artifact: workers must leave files unchanged while awaiting approval.

Repeated acceptance is idempotent. Wake-up failures leave acceptance intact and
are shown on the board and in `ticket show`; delivery retries with backoff and
survives server restarts. The board's **Retry wake-up** action (or accepting the
same ID again) can retry a failed send without another decision. `sent` means
Paseo accepted the message, not that the worker finished. Delivery can be repeated
after a connection loss; messages identify the same approval so workers can
tolerate duplicates. A queued message is canceled if its stage or assignment
becomes stale. Unassigned tickets can be accepted and transitioned manually.

The acceptance endpoint requires an admin token with the `guards:approve` scope.
Possession of that credential is sufficient authority; Agency does not separately
verify that a human performed the approval. The current sender supports the local Paseo host.

## Archive and delete tickets

```sh
agency ticket archive 11
agency ticket archive 11 -o json
agency ticket show 11
agency ticket delete 11
```

Tickets can be archived in any stage: a finished ticket, a backlog ticket you no
longer want, or an unfinished ticket whose agent failed or is waiting and that
you decide to abandon. The server saves `archived_at` in SQLite and keeps the
ticket, agent association, verification, and approval history. Queued handoffs
and wake-ups are canceled. Archived tickets cannot transition, dispatch, or
change their agent association. They remain readable by ID. Restore is not
implemented. Archiving is refused with `409` while a dispatch is still launching,
a transition is running checks, or a handoff is being delivered; retry when it
finishes.

`agency ticket delete` (`DELETE /api/v1/tickets/{id}`) permanently removes a ticket
with its history and attachments. The board offers Delete only for archived
tickets, so archive a ticket first to stop its agents and clean up its workspace.
A project lead can delete tickets of its own project.

After saving the ticket archive, Agency uses the saved workspace ID on the linked
local Paseo host. It runs `paseo workspace archive WORKSPACE_ID --json`, archiving
the workspace and everything it owns, including agent threads and terminals.
For an unfinished ticket this stops its running agents.
The workspace disappears from the active Paseo sidebar. An agent that is already
archived or missing does not prevent workspace cleanup. Agency does not guess a
workspace from the agent's name or directory.

Missing or already-archived workspaces and tickets without a workspace do not
block ticket archiving. If Paseo is unavailable, the ticket stays archived and
the receipt explains that workspace cleanup could not be confirmed. Repeat the
same command to retry cleanup; the ticket archive timestamp does not change.
This also repairs tickets archived by older Agency versions that archived only
individual agents. Cleanup is best effort and is not queued for automatic retry.
Remote Paseo hosts are not supported by this adapter.

`POST /api/v1/tickets/{id}/archive` returns `ticket`, `changed`, and `workspace_archive`.
The latter reports `archived`, `not_active` (already archived or not found), `not_linked`, or
`unavailable` with an error explanation. The default board omits archived tickets;
`GET /api/v1/board?include_archived=true` includes them. The board exposes the same
option as **Show archived** and counts archived tickets separately from active
and completed work.

## Project lead

A project can have a lead: one long-lived agent that grooms features with you,
creates and dispatches tickets in its project, answers the workers' questions
and steers them. It is optional. A project without `spec.lead` works exactly as
before, and workers' questions go to you.

```yaml
spec:
  agents:
    - name: lead
      provider: {kind: claude, claude: {model: claude-opus-5-5, thinking: high}}
      prompt: Groom features with the admin before creating tickets.
  lead:
    agent: lead            # an agent no stage or reviewer uses
    prompt: Prefer finishing features over starting new ones.
```

See [examples/agency-workflow-lead.yaml](examples/agency-workflow-lead.yaml). Applying
a configuration never starts the lead; an admin does:

```sh
agency project lead start example-project            # runs in the project's main directory
agency project lead start example-project --replace  # fresh session, same project
agency project lead stop example-project
agency project lead show example-project
```

The lead runs in the project's main Paseo directory (the checkout you also use,
without a worktree or a new branch), and Agency never archives that workspace. It
receives `AGENCY_SERVER` and an `AGENCY_TOKEN` that works for its project only, and no
Paseo settings. The token belongs to the lead session: stopping or replacing the
lead, or removing `spec.lead`, makes it fail with `401`. The lead may dispatch
without your approval, with `--base` only. It can archive and delete tickets of
its project. It cannot apply configuration, approve gates, decide findings or move
tickets between stages.

Everything between the lead and a worker goes through Agency, which records it on
the ticket, delivers it with Paseo and picks the recipient:

```sh
agency ticket list [--workflow W] [--status S]          # the lead's view of its project
agency ticket edit 42 --title T --description D         # backlog tickets only
agency ticket question ask 42 -m "Which wins?"          # worker; ends its turn
agency ticket question list [--status open|escalated]
agency ticket question answer 42 Q1 -m "Z wins."        # lead or admin; wakes the worker
agency ticket question escalate 42 Q1 -m "Needs you."   # lead only
agency ticket message send 42 [--interrupt] -m "..."    # lead/admin to the worker, worker to the lead
agency ticket message list 42
```

Without a running lead, questions are escalated to you (shown under Needs your
attention on the board) and worker messages stay on the ticket. Answers and
messages to a worker are queued behind its current turn and wake it when idle;
`--interrupt` steers into the running turn. A question belongs to one stage
visit and one agent session: moving the ticket or replacing the agent cancels
it. See [docs/project-lead-design.md](docs/project-lead-design.md).

### Retros

An agent records feedback on a ticket (what went wrong, where it was blocked,
what would help next time) with `agency ticket retro submit 42 -m "..."` or
`--file FILE` (`-` for standard input), in any stage including `done`. Retros
are free text of at most 16384 bytes and append-only. The admin and the
project's lead read them with `agency ticket retro list 42`, in `agency ticket show`
and in the board's ticket details; workers cannot. Archiving keeps them and
deleting the ticket removes them. See [docs/workflows.md](docs/workflows.md#record-a-retro).

With `spec.retro.enabled: true` in the Project YAML, Agency asks each stage agent
that worked on a ticket for a retro, once, when the ticket reaches `done`:
reviewers are not asked, a failed delivery leaves the ticket in `done` and an
admin asks again with `agency ticket retro request 42`. See
[docs/workflows.md](docs/workflows.md#collect-retros-automatically).

`agency project retro list PROJECT [--since 7d]` lists the retros of every ticket
of a project, archived ones included, and the board's project view has a
Retros section. With `spec.retro.notifyLead: true`, a running project lead is notified of new
retros (batched, queued behind its current turn, never interrupting it);
otherwise it reads them when asked. It reviews them together and brings
improvement proposals to the admin. See
[docs/project-leads.md](docs/project-leads.md#review-retros).

## Ticket status

Every ticket response includes a `status`, separate from its workflow stage:

| Status | Meaning |
| --- | --- |
| `backlog` | Not started and no agent is linked. |
| `working` | An agent is running, starting, receiving a handoff, or being woken after acceptance. |
| `awaiting_lead` | The worker asked a question and the project lead has it. It needs no person. |
| `awaiting_gate` | A human gate waits for acceptance, an escalated review waits for an admin decision, or a pull request is ready to merge or escalated. |
| `awaiting_input` | The current agent stopped without moving the ticket, is waiting for a permission, the stage has no agent, or the pull request was closed without merging. |
| `awaiting_external` | The ticket waits for something outside Agency that is not an admin decision, such as CI or reviewers on GitHub. |
| `failed` | A handoff or wake-up failed, or the agent session errored or no longer exists. |
| `done` | The ticket reached its terminal stage. |
| `archived` | The ticket is archived. |

`status_reason` explains the status, for example which gate is pending or what
the agent is waiting for. Statuses are not stored: Agency derives them on every
read. Gates, handoffs and stages come from SQLite, so they are always current.

Whether the agent is running comes from a background monitor. Every 3 seconds
(`AGENCY_SERVER_AGENT_STATE_INTERVAL`) it fetches the current agent of each
unarchived ticket that is not done from the Paseo daemon, and keeps the results
in memory. `agent_state` reports the latest
observation of the current agent: its Paseo state (`initializing`, `running`,
`idle`, `error`, `closed`, `missing` or `unknown`), any tools waiting for
permission, `since` (when the agent entered that state) and `observed_at`. An agent
must stay idle for 10 seconds (`AGENCY_SERVER_AGENT_IDLE_GRACE`) before its ticket
becomes `awaiting_input`, because agents are briefly idle between turns. Paseo unloads sessions that stay
idle for a while and reports them as `closed`; a message resumes them, so they
still count as waiting for input. If Paseo is unavailable or the
agent is on another host, the state is `unknown` and the ticket stays `working`.
After a restart the monitor needs one poll before agent states are available.

## HTTP API

| Method | Path | Request | Success |
| --- | --- | --- | --- |
| GET | `/api/v1/board` | No body | `200`, `{"projects":[],"tickets":[]}` snapshot |
| POST | `/api/v1/tickets` | `{"title":"Required","description":"Optional"}` | `201`, ticket JSON |
| DELETE | `/api/v1/tickets/{id}` | No body | `204`, no body |
| GET | `/api/v1/tickets/{id}` | No body | `200`, ticket JSON |
| GET | `/api/v1/tickets/{id}/verifications` | No body | `200`, every transition attempt with check results, oldest first |
| POST | `/api/v1/tickets/{id}/transitions` | `{}` | `200`, updated ticket JSON |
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

Install [mise](https://mise.jdx.dev/) and run `mise install` to install the project tools, then `mise run ui:install` for the UI dependencies. Run `mise tasks` to list all available tasks. SQLite uses the pure Go `modernc.org/sqlite` driver,
so no C compiler or standalone SQLite installation is needed.

```sh
mise run check
mise run test
```

Tests exercise CLI requests against an HTTP server with a real temporary SQLite
database, including persistence across restarts, migration from the original
schema, workflow replacement, transitions, deletion, and failure cases.

The original design notes and illustrative examples are in [docs/research](docs/research).
See the [features guide](docs/features.md) for current runtime, review, approval,
and UI capabilities and their limits.

The Agency UI also has [headless browser integration tests](plugins/paseo-agency-ui/e2e/README.md).
They run an isolated Paseo daemon and Agency server in separate Docker containers with temporary
repositories, worktrees and databases, using Paseo's development mock provider.
Playwright and Chromium run on the host and connect through Docker-assigned
loopback ports. They use the same Compose definition as the container integration
suite, but start a separate stack. Run `mise run ui:test:e2e` from the repository root with Docker
running; no desktop session or LLM is required.

### Ticket attachments

Upload reports, screenshots, or logs to a ticket with `agency ticket attachment upload ID FILE`. The server records the ticket’s current stage; the optional `--commit` flag records commit context. Use `attachment list ID`, `attachment download ID ATTACHMENT_ID --file PATH`, and `attachment delete ID ATTACHMENT_ID` to manage them. Uploads are limited to 10 MiB each. The board ticket details also support attachments and previews. Attachment bytes are stored in the Agency SQLite database and removed when the ticket is deleted; include the database in backups.

Attachments are optional evidence, not stage submission requirements or trusted test verdicts. Keep designs, code, and tests in the repository; uploading a report does not run or replace configured checks. Commit context is informational and does not establish check applicability.

### CLI reference

Run `mise run docs:generate` to regenerate [docs/cli.md](docs/cli.md) from the
CLI command synopsis and live flag help. Include the generated diff with CLI
changes so reviewers can inspect the public interface without reading Go code.
`mise run generate` also updates this reference; Go tests reject stale docs.
Keep command synopses in the CLI help up to date when adding commands.

### Server API contract

The server's OpenAPI contract is in [`openapi/openapi.yaml`](openapi/openapi.yaml).
After changing it, regenerate the checked-in Go server code and UI client (first run `mise run ui:install` if needed):

```sh
mise run generate
```

The Go generator is pinned in `internal/api/generate.go` and the TypeScript generator in the UI package. The server validates requests against the embedded contract, and both the CLI and the Agency UI use generated clients. Do not edit generated files by hand. CI checks that regeneration produces no changes.

### Container integration tests

With Docker and Docker Compose running and [mise](https://mise.jdx.dev/) installed,
run `mise install` and `mise run integration`. The mise task builds the main Agency
image and an integration Paseo image, then starts a disposable, uniquely named Compose stack for
the Ginkgo run, then removes it even if the tests fail. Agency and Paseo run in
separate containers with separate filesystems. Parallel specs share the Agency
server, SQLite database and Paseo daemon;
each gets unique Agency projects, a registered Git repository and temporary files.
The real CLI runs inside the container, no host ports or credentials are mounted,
and Paseo uses its scripted mock provider. Test-owned tickets, Paseo projects,
workspaces and temporary files are cleaned up per spec. Agency project records
remain in the shared database until the disposable stack is removed after the run.

Specs that restart a service use their own disposable pair of containers built
from the same image so they cannot interrupt parallel tests. Runtime coverage includes
dispatch, concurrent project isolation, remote command checks, named-agent
handoffs and resumption, approval wake-ups, restart persistence and workspace
archive. Browser tests use the same stack with a UI-enabled Compose override.

The test image targets Paseo `0.15.4`. Set `GINKGO_FLAGS` for extra runner options,
for example `GINKGO_FLAGS=--focus=dispatches mise run integration`. These tests
are excluded from ordinary `go test ./...` runs. Real-provider E2E tests are not
part of either suite.
