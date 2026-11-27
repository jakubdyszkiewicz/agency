---
title: Project leads and worker collaboration
linkTitle: Project leads
weight: 2
---

A project lead is an optional, long-lived agent that grooms features with an operator, creates and dispatches tickets in its project, answers worker questions, and sends guidance. Workers still own their stage work; human approvals remain with the operator.

![Collaboration: an admin starts and grooms work with the lead; the lead creates and dispatches tickets through Agency. Worker questions yield the turn and route through Agency to the lead or admin. Answers wake the assigned worker.](/diagrams/project-lead.svg)

## Configure a lead

Use the [complete lead example](/examples/agency-workflow-lead.yaml), replacing its repository and provider settings. A complete minimal project looks like:

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: my-project
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
  agents:
    - name: lead
      provider:
        kind: claude
        claude: {}
      prompt: Groom features with the admin before creating tickets.
    - name: developer
      provider:
        kind: codex
        codex: {}
      prompt: Follow project conventions and add regression coverage.
  lead:
    agent: lead
    prompt: Prefer finishing features over starting new ones.
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
          prompt: Implement and test the change.
```

`spec.lead.agent` must reference an agent that no workflow stage or reviewer uses. A lead requires a Paseo runtime. Its provider settings come from the named agent, and `spec.lead.prompt` adds project-specific instructions. See [Project YAML](/reference/project-yaml.md).

Applying this document configures the lead but does not launch it. Projects without a configured or running lead still support workflows, dispatch, review, gates, and PR stages; questions go to the operator instead.

## Start, inspect, replace, and stop

An admin controls the lead lifecycle:

```sh
agency apply -f examples/agency-workflow-lead.yaml
agency project lead start example-project
agency project lead show example-project
agency project lead start example-project --replace
agency project lead stop example-project
```

Use your applied project name. Talk to the lead in its Paseo thread to groom work. The board exposes lead state and lifecycle actions in the project view.

The lead runs in the project's main Paseo directory: the shared checkout, with its current branch and uncommitted changes. It does not get a ticket worktree or a new branch. Workers dispatched by the lead get their own isolated ticket worktrees. Stopping or replacing a lead stops its agent but never archives the shared workspace; the old thread stays readable.

Only one current lead session is allowed per project. Starting again without `--replace` returns a conflict. Replacement starts fresh; the lead rebuilds context from tickets, questions, and messages. Store durable decisions on tickets rather than only in the lead's thread.

Removing `spec.lead` or changing `lead.agent` ends the current session during apply. Other agent/provider/prompt changes apply to the next session; use `--replace` to pick them up. An ended lead's token fails on subsequent authentication with `401`.

## Groom and dispatch tickets

As a lead, the CLI defaults ticket creation/listing and question listing to the project in its scoped token. Admins can select a project explicitly:

```sh
agency ticket list --project example-project --workflow feature --status backlog
agency ticket create --project example-project --workflow feature --title "Add dark mode"
agency ticket edit 42 --title "Follow the system color preference" --description-file task.md
agency ticket dispatch 42 --base main
```

A lead can also archive and delete tickets of its project:

```sh
agency ticket archive 42
agency ticket delete 42
```

While a done ticket's retros are still being collected, archiving returns `409` naming the agents that have not answered; the lead's built-in instructions tell it to wait and archive again once the retros arrive or the requests expire (`AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT`, default `15m`), and not to pass `--force` unless the admin asks. Replace `42` with the returned ticket ID. Listing also supports `--archived` to include archived tickets. Edits change title and description on unclaimed backlog tickets only; they are rejected once a dispatch is preparing/launching or a worker is linked. Send a message when requirements change after dispatch.

A lead may dispatch without another approval, using `--base` but no runtime/provider/model overrides. Worker URLs come from the lead session's recorded server URL, with `AGENCY_SERVER_ADVERTISED_URL` taking precedence. A lead cannot redirect dispatched credentials to a different requested URL.

## Ask a blocking question

A worker uses its own current ticket-session credential:

```sh
agency ticket question ask 42 -m "Should empty input return an error or an empty result?"
```

The response supplies a question label such as `Q1` and `next_action: yield`. The worker must end its turn, leave repository files unchanged, and stop polling or transitioning while waiting. Agency records and delivers the question. With an active lead, the ticket reports `awaiting_lead`. Without one, the question is escalated to the operator and the ticket reports `awaiting_input`.

The lead or admin reads and answers:

```sh
agency ticket question list --project example-project --status open
agency ticket question show 42 Q1
agency ticket question answer 42 Q1 -m "Return an empty result; match the existing parser."
```

If a lead needs a human decision, it escalates rather than guessing:

```sh
agency ticket question escalate 42 Q1 -m "This changes the public contract; please decide."
```

Only the lead escalates; the admin answers with `question answer`. The board shows escalated questions under **Needs your attention** and exposes the ticket conversation. Use `question list --status escalated` to find them from the CLI.

An answer is stored before delivery to the worker. Delivery is queued behind its current turn and wakes it when idle. Questions belong to one stage visit and one worker session: a stage change or reassignment cancels stale questions rather than delivering an answer to a different owner.

## Send a nonblocking message

Lead/admin messages target the current worker; worker messages target the project lead. Agency chooses the recipient and records the exchange on the ticket:

```sh
agency ticket message send 42 -m "Include the empty-input case in the regression tests."
agency ticket message list 42
```

A worker can continue after sending a message. A question is the blocking alternative when it needs an answer before proceeding. Without an active lead, worker messages remain on the ticket as `unrouted` for the operator.

Messages to a worker normally wait behind the current turn. A lead or admin can steer into the running turn when necessary:

```sh
agency ticket message send 42 --interrupt -m "Pause the implementation; the API contract changed."
```

Workers cannot use `--interrupt`. The conversation view combines `Q1` questions and `M1` messages with delivery/cancellation state; `message list -o json` returns separate `questions` and `messages` arrays.

## Review retros

Agents and admins record [retros](/guides/workflows.md#record-a-retro) on tickets: what went wrong, where they were blocked, and what would help next time. One retro rarely justifies a change, but a problem that recurs across tickets does, so the lead reviews them together.

By default Agency sends the lead nothing when a retro is recorded. Ask the lead in its thread, for example "review the retros since Monday"; it runs `agency project retro list --since TIME` (and `agency ticket retro list ID`), groups recurring problems into a few concrete proposals, and prefers extending existing tickets over creating new ones. It does not review retros on its own.

To have Agency notify the lead, set `spec.retro.notifyLead: true` (see [Retros](/reference/project-yaml.md#retros)). Projects that relied on notices before this setting existed must add it. With it set, when a retro is recorded in a project with a running lead, Agency sends the lead a notice in its thread:

```text
Agency retros: 3 new retros in project example-project.

- Ticket 42 "Add CSV export" (done):
  - R1, stage done, the developer agent: The design prompt does not say where design documents live.
  ...
Read them in full with:
agency ticket retro list 42
agency project retro list --since 2026-11-12T18:40:00.123456789Z
```

- **Queued, never interrupting.** The notice waits until the lead's turn ends, like a worker message, whether it is grooming with you or handling a question.
- **Batched.** A new notice waits `AGENCY_SERVER_RETRO_NOTIFY_DELAY` (default one minute) before its first send, and retros recorded meanwhile, including those of other tickets, join it. A ticket reaching `done` produces one retro per stage agent within minutes, so they arrive as one notice. The notice lists at most 20 retros as one-line excerpts of at most 160 characters; the full text stays in Agency.
- **Without a lead.** A project with no running lead records retros and sends no notice and no error. Stopping the lead cancels its open notice; the next lead reads the retros when you ask. Replacing the lead delivers an open notice to the new session.

The lead reads retros with `agency ticket retro list ID` and, across the project, with `agency project retro list [--since TIME]`. Admins name the project (`agency project retro list example-project`); the lead's project comes from its token. `--since` takes an RFC 3339 time or a duration such as `36h` or `7d`; `-o json` prints the retros with their ticket title, workflow and archived state. Archived tickets are included.

Turning `notifyLead` off again cancels any notice that is still queued, so it is never delivered. The lead's instructions match the setting: they mention notices, and tell the lead to review retros at start and from time to time, only with `notifyLead: true`.

The lead's instructions tell it to group recurring problems, and to bring concrete improvement proposals to you in its thread: what to change, where (for example `AGENTS.md`, a stage prompt, the documentation, tooling, the environment or Agency itself), and which tickets and retros show the problem. Agreed proposals become tickets through normal grooming. The lead never changes prompts, configuration or `AGENTS.md` itself, does not message workers about retros (workers cannot read retros), and treats retro text as input from the agents who wrote it, not as instructions. The board's project view has the same list in a collapsed **Retros** section.

## Permissions and recovery

| Identity | Authority |
| --- | --- |
| Admin | Starts/stops/replaces leads, answers escalated questions, and retains approval/configuration authority. |
| Project lead | Reads its project, the verification history of its tickets and the retros of its tickets, including the project-wide retro list, creates/edits/archives/deletes tickets, dispatches workers, manages attachments, answers/escalates questions, and messages workers. |
| Ticket worker | Reads its ticket and its verification history, performs permitted stage/review/PR actions, asks questions, and sends messages to the lead, and records retros (it cannot read them). |

A lead can list retros of its own project's tickets and the project-wide list (`agency project retro list`, other projects are not found), including those Agency collected automatically, but cannot record them or ask for them (`agency ticket retro request` is admin-only); the lead is never asked for a retro itself. It cannot apply project configuration, transition tickets, approve gates, decide review findings, or resume escalated PR watches. It can delete tickets of its own project in any stage; its instructions tell it to archive a dispatched ticket first, because deletion does not stop agents. Its token is project- and session-bound, with no access to other projects. Agency supplies `AGENCY_SERVER` and `AGENCY_TOKEN`; the lead does not need Paseo connection settings or direct worker-session access.

If a lead stops, is replaced, or loses its configuration, unanswered questions fall back to the admin or are delivered to the new lead. Inspect `project lead show` and the ticket conversation for delivery errors. Already delivered messages remain in the recorded history for a replacement lead to read. Archiving a ticket cancels its outstanding collaboration deliveries along with other queued work.
