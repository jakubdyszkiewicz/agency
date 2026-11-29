---
title: Concepts
weight: 3
---

## How the pieces fit

The CLI and the Agency UI share one Agency server. The server owns workflow state in SQLite and delegates agent sessions, Git worktrees, and command execution to Paseo.

![Architecture: CLI and the Agency UI use the Agency API; Agency owns SQLite and coordinates workspaces and agents through Paseo.](/diagrams/architecture.svg)

## Projects, workflows, and tickets

A Project is an applied YAML document identified by `metadata.project`. Each project has one or more named workflows. A workflow lists working stages in order; Agency supplies `backlog` before them and terminal `done` after them.

A ticket belongs to a project and workflow when both are supplied at creation. Tickets without them are also supported. Tickets carry a title, description, timestamps, and a permanent numeric ID. Stage identifies the workflow position; status describes what is happening now.

An example workflow with a developer and a tester shows both stage progression and the point where ownership changes:

![Ticket lifecycle: backlog, design, implement, test, done. The developer continues between design and implement, then hands off to the tester in the same worktree.](/diagrams/workflow.svg)

## Named agents and isolated work

Agents are named project definitions, with a provider and optional standing prompt. A stage references an agent by name and adds its own prompt. Providers include Codex, Claude, OpenCode, and the development mock provider; `provider.name` selects a named Paseo provider.

Dispatch reserves an unclaimed backlog ticket, resolves the configured Paseo project, creates a Git worktree, launches an independent worker, and records its association. The ticket moves into the workflow's first stage when the agent is recorded, so the worker starts working there. Concurrent dispatches cannot launch the same ticket twice.

When adjacent stages use the same named agent, its session continues. A change of agent records a durable handoff and launches or resumes that ticket's destination session in the same workspace. The outgoing agent receives `next_action: yield` and must end its turn. Session history remains linked to the ticket.

## Ticket trace

Agency records a trace of everything it does for a ticket as OpenTelemetry-compatible spans in a separate SQLite file. From dispatch on, a ticket is one trace: the ticket, its stages, the agent turns in each stage and what each turn did, so the admin, the project lead and the ticket's own worker read one tree with `agency ticket trace ID` or `GET /api/v1/tickets/{id}/trace`: API mutations with their actor under the agent's turn or the stage, Paseo calls, each check with its duration and exit code, handoff delivery attempts with retries and backoff, reviews, questions and messages, the GitHub polls that found something Agency acts on, and agent state changes as events on the turn. Routine GitHub polls are not recorded. Failures carry their error message; operations still running show as running. Recording never fails the operation it traces. Archiving keeps the trace and deleting the ticket removes it. The trace starts with the version that introduced it and has no retention yet: a ticket is about 150–500 spans, and an open pull request adds almost nothing. The board shows the same trace in the ticket details as a timeline with nested spans, durations, status, an errors-only filter and the ticket and its stages open by default, linking a failed check to its output. See [Ticket traces](/guides/ticket-traces.md) and the design in `docs/ticket-trace-design.md`.

## Verification before advancement

A stage's verification applies when leaving that stage, including the final transition to `done`. Requirements run in this order:

![Verification: command checks, agent review, and human gates must pass before advancing. Failed checks require fixes, review findings loop with the reviewer, and human gates wait for acceptance.](/diagrams/verification.svg)

Command checks execute in the assigned worker workspace through Paseo. Agency captures exit status and output in verification history. Checks are commands configured by project administrators; agent claims and attachment uploads do not count as test results. An `attachment` check only verifies that a file of a required type was attached in the stage.

Workers see what their stage will verify in `ticket show` (`stage_verification` in the API) and the results of past attempts with `agency ticket verification list`, without project-level read access; they do not need to repeat checks Agency already ran. When a stage with a review skips its checks because they passed on the approved commit, the attempt records which attempt ran them (`checks_from`).

Agent review covers committed Git work. A separate named reviewer creates findings, the stage agent fixes or disputes blocking findings, and the reviewer resolves or reopens them. Suggestions never block approval, but the stage agent must apply each one or decline it with a reason before the stage can advance; Agency records every decision. One reviewer is currently supported per stage. A bounded number of rounds ends in escalation when disagreement remains; an admin upholds or dismisses escalated findings.

Human gates require acceptance after checks and review pass. Acceptance records a decision and queues an agent wake-up; it does not move the ticket. The worker retries the transition. Decisions are scoped to the exact stage visit, workflow, route, and worker assignment.

### Acceptance and wake-up

The operator's acceptance and the worker's transition are separate steps. Agency saves the decision before delivering the wake-up, so a delivery failure does not lose the approval.

![Acceptance sequence: worker requests transition, Agency exposes a gate, operator accepts, Agency queues and delivers a wake-up, then the worker retries before the ticket advances.](/diagrams/acceptance.svg)

## Pull requests through human merge

A stage with `pullRequest` asks its agent to open a GitHub PR and maintain it until a human merges. Agency observes GitHub with read-only credentials and wakes the agent in bounded rounds for failed CI, unanswered review activity, conflicts, a branch behind its base, or another person's push. With `pullRequest.requireUpToDate` Agency itself requires the branch to contain its base before the PR counts as ready, even without branch protection, and re-runs the previous stage's checks after the update. Between rounds the worker yields while Agency waits on CI and reviewers.

![Pull request lifecycle: agent opens and maintains the PR, Agency observes GitHub and wakes it for actionable changes, an admin handles escalation, and a human merge advances the ticket.](/diagrams/pull-request.svg)

The agent uses its own bot credentials for `gh` and `git`. Agency does not post, push, or merge. The server advances the ticket after observing a human merge; reaching a ready-to-merge state alone does not advance it. Review threads on GitHub are distinct from Agency's earlier agent-review verification.

A workflow supports one PR stage, with a default of 20 wake-up rounds and a maximum of 100. Escalation or an exhausted budget requires an admin to resume. See [Pull request stages](/guides/pull-requests.md) for setup, commands, and closed-PR recovery.

## Project leads, questions, and messages

An optional project lead grooms work with an operator, creates and dispatches tickets, answers workers, and sends guidance. Its long-lived session uses the main project checkout; workers keep their isolated worktrees. A lead has project-scoped authority, while gates, review decisions, and configuration stay with the operator.

![Project lead collaboration: worker questions route through Agency to the lead, escalate to the admin when needed, and wake the worker once answered. Messages and decisions stay on the ticket.](/diagrams/project-lead.svg)

A worker asks a blocking question with `ticket question ask` and yields its turn. Agency delivers it to the active lead, or escalates it to the admin when no lead is running. Answers wake the assigned worker. Nonblocking messages let the worker continue; lead/admin messages normally queue behind a worker turn, with `--interrupt` available for steering an active turn.

Questions and messages are recorded on the ticket and scoped to its stage/assignment. The board exposes the conversation and escalated questions under **Needs your attention**. See [Project leads and collaboration](/guides/project-leads.md).

## Retros

A retro is a free-text retrospective on a ticket: what went wrong, where the agent was blocked or confused, what wasted effort, and what would help next time. The feedback can be about anything: prompts, `AGENTS.md`, the repository, tooling, the environment, or Agency itself.

The ticket's current agent records one with `agency ticket retro submit`, in any stage including `done`, using its ordinary ticket credential. An admin can record one too. Leads and agents of other tickets cannot. Only the admin and the project's lead (for its own project) can read retros: `agency ticket retro list`, the count and pointer in `agency ticket show`, and the board's ticket details. Workers cannot read them.

With `spec.retro.enabled`, Agency asks for retros itself: when a ticket reaches `done`, it asks every stage agent that worked on the ticket, once, to write one, so nothing has to be added to stage prompts.

![Automatic retro collection: a ticket enters done, Agency queues one request per stage agent session in the same transaction, each session submits with agency ticket retro submit and ends its turn, the admin and lead read the retros, and reviewers are never asked.](/diagrams/retro.svg)

- **Trigger:** the ticket enters `done` through a final transition (with or without verification), a merged pull request, or an admin moving a ticket on after its PR was closed.
- **Recipients:** each distinct Paseo session of a stage agent, that is, an agent named by one of the workflow's stages such as the ticket owner and the developer. Reviewers and the lead are never asked. A session that worked in several stages is asked once. The sessions are idle but resumable, so they keep their context; Agency never creates a session for a retro.
- **Message:** Agency's built-in retro prompt (see the [workflow guide](/guides/workflows.md#collect-retros-automatically)), the optional `spec.retro.prompt`, and a short factual summary of what Agency recorded about the ticket: stages and time in each, failed transition attempts and checks, review rounds and finding outcomes, human gates, questions and messages, and pull request rounds.
- **Durable and once:** requests are stored in the same transaction as the move to `done` and delivered like handoffs, so they survive a restart and a session is never asked twice. A request waits while its recipient is working.
- **Pull request merge:** when the merge finishes the ticket, the PR stage agent gets one message with the merge notice and the retro request instead of two.
- **Released sessions may submit:** a session Agency asked can submit retros with its own credential after the ticket moved on, until the ticket is archived. It gains no other access.
- **Failures:** a request that cannot be delivered is retried twice more, then marked failed. The ticket stays in `done`; its status reason, `agency ticket show` and the board report it, and an admin asks again with `agency ticket retro request`. Archiving cancels outstanding requests (and needs `--force` while they are outstanding), and archived tickets are never asked.

Retros are append-only and numbered per ticket (`R1`, `R2`, …); a correction is a new retro. Each records its author, the ticket's stage, the session and the time. A body is trimmed, must not be empty and is limited to 16384 bytes (16 KiB) of UTF-8. Recording a retro notifies only the project's running lead, and only when `spec.retro.notifyLead` is true (see below) and never changes the ticket's status or stage. Archiving keeps retros (and closes the ticket to new ones); deleting the ticket removes them. See [Record a retro](/guides/workflows.md#record-a-retro).

Retros are most useful read together. `agency project retro list` shows the retros of every ticket of a project, archived ones included, with each ticket's ID and title, the author, the stage and the time; `--since` limits it to recent retros. The admin and the project's lead (for its own project only) can read it, and the board's project view has a collapsed **Retros** section with the same list, newest first. With `spec.retro.notifyLead: true` (default `false`), when a retro is recorded in a project whose lead is running, Agency queues one notice for the lead: it waits behind the lead's current turn like a worker message and never interrupts it, retros recorded close together share one notice (`AGENCY_SERVER_RETRO_NOTIFY_DELAY`, default one minute), and a project without a running lead records the retro and notifies nobody. Without `notifyLead` the lead reads retros when the admin asks. Its built-in instructions tell it to review retros together, group problems that recur across tickets and bring concrete improvement proposals to the admin; agreed proposals become tickets through normal grooming, and the lead never changes prompts or configuration itself. Agency does not summarize or cluster retros: that is the lead's job. See [Review retros](/guides/project-leads.md#review-retros).

## Live status

| Status | Meaning |
| --- | --- |
| `backlog` | Not started; no agent linked. |
| `working` | Agent active, starting, or receiving a handoff/wake-up. |
| `awaiting_lead` | Worker yielded while waiting for an answer from the active project lead. |
| `awaiting_gate` | Human gate, escalated review/PR, or PR ready for a human merge. |
| `awaiting_external` | Waiting for CI, GitHub reviewers, or mergeability computation. |
| `awaiting_input` | Agent stopped or needs permission, stage has no agent, a worker question needs an admin, or the pull request was closed without merging. |
| `failed` | Handoff/wake-up failure, or agent session error/missing. |
| `done` | Terminal stage reached. |
| `archived` | Ticket archived. |

Status is not stored: Agency derives it on every read, and `status_reason` explains it. Gates, handoffs and stages come from SQLite, so they are always current. A background monitor fetches the current agent of each unarchived ticket that is not done from the Paseo daemon every three seconds and keeps the results in memory (`AGENCY_SERVER_AGENT_STATE_INTERVAL`). Idle must persist for ten seconds (`AGENCY_SERVER_AGENT_IDLE_GRACE`) before becoming `awaiting_input`; closed sessions are resumable and also count as waiting. The ticket's `agent_state` reports the latest observation: the Paseo state (`initializing`, `running`, `idle`, `error`, `closed`, `missing` or `unknown`), any tools waiting for permission, `since` and `observed_at`. Paseo unloads sessions that stay idle for a while and reports them as `closed`; a message resumes them. The state is `unknown` when Paseo is unavailable or the agent runs on another host, and unknown agent state keeps a ticket `working`. After restart, agent observations need one poll to populate. In a pull-request stage whose agent stopped before opening the PR (typically because the same agent ran the stage before, so no handoff announced the stage), Agency wakes the agent once per entry into the stage with the round-0 instructions after the idle grace; it is recorded as a handoff with purpose `pull_request_open`, survives restarts without repeating, and the ticket is `working` ("Waking the developer agent to open the PR") while it is delivered. If the agent is idle again without a PR, the ticket is `awaiting_input` with "In pull-request stage, but no PR has been opened yet; the developer agent stopped after being reminded". While Agency verifies a transition (a running attempt for the ticket's stage), an idle or unloaded agent keeps the ticket `working` with "Agency is verifying FROM → TO"; a pending permission request, an errored or missing agent session, gates, questions and failures still take precedence.

## Board, evidence, and lifecycle

The Agency UI combines tickets with applied workflows in a consistent snapshot. It links agent threads, displays verification and review details and the ticket's trace, accepts gates, and manages attachments. Archived tickets are hidden unless requested.

Attachments store reports, screenshots, logs, or [QA videos](/guides/qa-evidence.md) in SQLite, up to 10 MiB per upload; the Agency UI plays webm and mp4 videos inline. Stage and optional commit metadata provide context; they are informational evidence, unless a stage's `attachment` check requires a file of a given type to have been uploaded in that stage.

Archiving preserves ticket history and attempts to archive the linked Paseo workspace, including its agents and terminals. Restore is not implemented. Because that workspace cleanup would lose retros that are still being written, archiving a done ticket is refused (`409`) while its retro requests are outstanding, meaning queued, being delivered or sent without a retro from the asked session, and created less than `AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT` (default `15m`) ago. `agency ticket archive ID --force` and the board's **Archive anyway** override it and discard the requests. The board shows **Collecting retros (N pending)** instead of Archive until the retros arrive, fail or time out. See [Collect retros automatically](/guides/workflows.md#collect-retros-automatically). Deletion permanently removes a ticket and its associated history, attachments, and retros.

## Current boundaries

Workflows are sequential; explicit branching and backward transitions are not supported. Command verification supports `worker-workspace` execution only. The runtime adapter's cleanup and approval sender support the local Paseo host. PR stages currently support `github.com` only and cannot be combined with stage verification. Review supports one reviewer per stage, with at most ten rounds. An unconfirmed dispatch outcome is reconciled with Paseo automatically (see [Workflow guide](/guides/workflows.md)); until then the ticket shows it and cannot be dispatched again, but it can be archived. Retro collection has no reminders for agents that do not answer, asks only stage agents (not reviewers or the lead), has no per-workflow overrides, and there is no project-wide retro view or summary. Agency does not record tool permission prompts or idle time, so the facts it gives agents leave them out.
