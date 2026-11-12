# Features and concepts

## How the pieces fit

The CLI and board share one AWF server. The server owns workflow state in SQLite and delegates agent sessions, Git worktrees, and command execution to Paseo.

![Architecture: CLI and board use the AWF API; AWF owns SQLite and coordinates workspaces and agents through Paseo.](diagrams/architecture.svg)

## Projects, workflows, and tickets

A Project is an applied YAML document identified by `metadata.project`. Each project has one or more named workflows. A workflow lists working stages in order; AWF supplies `backlog` before them and terminal `done` after them.

A ticket belongs to a project and workflow when both are supplied at creation. Tickets without them are also supported. Tickets carry a title, description, timestamps, and a permanent numeric ID. Stage identifies the workflow position; status describes what is happening now.

An example workflow with a developer and a tester shows both stage progression and the point where ownership changes:

![Ticket lifecycle: backlog, design, implement, test, done. The developer continues between design and implement, then hands off to the tester in the same worktree.](diagrams/workflow.svg)

## Named agents and isolated work

Agents are named project definitions, with a provider and optional standing prompt. A stage references an agent by name and adds its own prompt. Providers include Codex, Claude, OpenCode, and the development mock provider; `provider.name` selects a named Paseo provider.

Dispatch reserves an unclaimed backlog ticket, resolves the configured Paseo project, creates a Git worktree, launches an independent worker, and records its association. The worker makes the first stage transition. Concurrent dispatches cannot launch the same ticket twice.

When adjacent stages use the same named agent, its session continues. A change of agent records a durable handoff and launches or resumes that ticket's destination session in the same workspace. The outgoing agent receives `next_action: yield` and must end its turn. Session history remains linked to the ticket.

## Verification before advancement

A stage's verification applies when leaving that stage, including the final transition to `done`. Requirements run in this order:

![Verification: command checks, agent review, and human gates must pass before advancing. Failed checks require fixes, review findings loop with the reviewer, and human gates wait for acceptance.](diagrams/verification.svg)

Command checks execute in the assigned worker workspace through Paseo. AWF captures exit status and output in verification history. Checks are commands configured by project administrators; attachment uploads and agent claims do not count as test results.

Agent review covers committed Git work. A separate named reviewer creates findings, the stage agent fixes or disputes them, and the reviewer resolves or reopens them. One reviewer is currently supported per stage. A bounded number of rounds ends in escalation when disagreement remains; an admin upholds or dismisses escalated findings.

Human gates require acceptance after checks and review pass. Acceptance records a decision and queues an agent wake-up; it does not move the ticket. The worker retries the transition. Decisions are scoped to the exact stage visit, workflow, route, and worker assignment.

### Acceptance and wake-up

The operator's acceptance and the worker's transition are separate steps. AWF saves the decision before delivering the wake-up, so a delivery failure does not lose the approval.

![Acceptance sequence: worker requests transition, AWF exposes a gate, operator accepts, AWF queues and delivers a wake-up, then the worker retries before the ticket advances.](diagrams/acceptance.svg)

## Pull requests through human merge

A stage with `pullRequest` asks its agent to open a GitHub PR and maintain it until a human merges. AWF observes GitHub with read-only credentials and wakes the agent in bounded rounds for failed CI, unanswered review activity, conflicts, a branch behind its base, or another person's push. Between rounds the worker yields while AWF waits on CI and reviewers.

![Pull request lifecycle: agent opens and maintains the PR, AWF observes GitHub and wakes it for actionable changes, an admin handles escalation, and a human merge advances the ticket.](diagrams/pull-request.svg)

The agent uses its own bot credentials for `gh` and `git`. AWF does not post, push, or merge. The server advances the ticket after observing a human merge; reaching a ready-to-merge state alone does not advance it. Review threads on GitHub are distinct from AWF's earlier agent-review verification.

A workflow supports one PR stage, with a default of 20 wake-up rounds and a maximum of 100. Escalation or an exhausted budget requires an admin to resume. See [Pull request stages](pull-requests.md) for setup, commands, and closed-PR recovery.

## Project leads, questions, and messages

An optional project lead grooms work with an operator, creates and dispatches tickets, answers workers, and sends guidance. Its long-lived session uses the main project checkout; workers keep their isolated worktrees. A lead has project-scoped authority, while gates, review decisions, and configuration stay with the operator.

![Project lead collaboration: worker questions route through AWF to the lead, escalate to the admin when needed, and wake the worker once answered. Messages and decisions stay on the ticket.](diagrams/project-lead.svg)

A worker asks a blocking question with `ticket question ask` and yields its turn. AWF delivers it to the active lead, or escalates it to the admin when no lead is running. Answers wake the assigned worker. Nonblocking messages let the worker continue; lead/admin messages normally queue behind a worker turn, with `--interrupt` available for steering an active turn.

Questions and messages are recorded on the ticket and scoped to its stage/assignment. The board exposes the conversation and escalated questions under **Needs your attention**. See [Project leads and collaboration](project-leads.md).

## Retros

A retro is a free-text retrospective on a ticket: what went wrong, where the agent was blocked or confused, what wasted effort, and what would help next time. The feedback can be about anything: prompts, `AGENTS.md`, the repository, tooling, the environment, or AWF itself.

The ticket's current agent records one with `awf ticket retro submit`, in any stage including `done`, using its ordinary ticket credential. An admin can record one too. Leads and agents of other tickets cannot. Only the admin and the project's lead (for its own project) can read retros: `awf ticket retro list`, the count and pointer in `awf ticket show`, and the board's ticket details. Workers cannot read them.

Retros are append-only and numbered per ticket (`R1`, `R2`, …); a correction is a new retro. Each records its author, the ticket's stage, the session and the time. A body is trimmed, must not be empty and is limited to 16384 bytes (16 KiB) of UTF-8. Recording a retro notifies nobody and never changes the ticket's status or stage. Archiving keeps retros (and closes the ticket to new ones); deleting the ticket removes them. See [Record a retro](workflows.md#record-a-retro).

## Live status

| Status | Meaning |
| --- | --- |
| `backlog` | Not started; no agent linked. |
| `working` | Agent active, starting, or receiving a handoff/wake-up. |
| `awaiting_lead` | Worker yielded while waiting for an answer from the active project lead. |
| `awaiting_gate` | Human gate, escalated review/PR, or PR ready for a human merge. |
| `awaiting_external` | Waiting for CI, GitHub reviewers, or mergeability computation. |
| `awaiting_input` | Agent stopped or needs permission, stage has no agent, or a worker question needs an admin. |
| `failed` | Handoff/wake-up failure, or agent session error/missing. |
| `done` | Terminal stage reached. |
| `archived` | Ticket archived. |

Status is derived when read. `status_reason` explains it. A background monitor polls current agents every three seconds (`AWF_SERVER_AGENT_STATE_INTERVAL`). Idle must persist for ten seconds (`AWF_SERVER_AGENT_IDLE_GRACE`) before becoming `awaiting_input`; closed sessions are resumable and also count as waiting. Unknown agent state keeps a ticket `working`. After restart, agent observations need one poll to populate.

## Board, evidence, and lifecycle

The Paseo board combines tickets with applied workflows in a consistent snapshot. It links agent threads, displays verification and review details, accepts gates, and manages attachments. Archived tickets are hidden unless requested.

Attachments store reports, screenshots, or logs in SQLite, up to 10 MiB per upload. Stage and optional commit metadata provide context; they are informational evidence.

Archiving preserves ticket history and attempts to archive the linked Paseo workspace, including its agents and terminals. Restore is not implemented. Deletion permanently removes a ticket and its associated history, attachments, and retros.

## Current boundaries

Workflows are sequential; explicit branching and backward transitions are not supported. Command verification supports `worker-workspace` execution only. The runtime adapter's cleanup and approval sender support the local Paseo host. PR stages currently support `github.com` only and cannot be combined with stage verification. Review supports one reviewer per stage, with at most ten rounds. Unconfirmed dispatch outcomes require manual inspection before retrying. Retros are recorded on request only: AWF does not yet collect them automatically when a ticket reaches `done`, and there is no project-wide retro view or summary.
