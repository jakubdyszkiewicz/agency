---
title: Project lead
weight: 5
aliases:
  - /guides/project-leads/
---

A project lead is an optional long-lived agent that grooms work with you, creates and dispatches tickets in its project, answers workers' questions and sends them guidance. Use it to keep a backlog moving without being present for every question. Workers still own their stage work, and approvals, review decisions and configuration stay with you.

## How it works

![Collaboration: an admin grooms work with the lead, which creates and dispatches tickets. Worker questions yield the turn and route through Agency to the lead or admin. Answers wake the worker.](/diagrams/project-lead.svg)

- **Lifecycle.** Applying `spec.lead` configures the lead; you start it explicitly. It runs in the project's main checkout (with its branch and uncommitted changes), while dispatched workers keep isolated worktrees. One lead session per project; `--replace` starts a fresh one. Stopping or replacing never archives the shared workspace. The lead rebuilds context from tickets, questions and messages, so keep decisions on tickets, not only in its thread.
- **Ending a session.** Removing `spec.lead` or changing `lead.agent` ends the session during apply, and its token then fails with `401`. Other agent, provider and prompt changes apply to the next session.
- **Authority.** Its token is bound to one project and session. It can read the project's tickets, verification history and retros, create, edit, archive and delete tickets, dispatch workers (with `--base`, but no runtime overrides), manage attachments, and answer or escalate questions and message workers. It cannot apply configuration, transition tickets, approve gates, decide review findings or resume PR watches.
- **Questions.** A worker asks a blocking question and ends its turn; the ticket shows `awaiting_lead`. The lead answers, or escalates to the admin when it needs a human decision. With no running lead, questions go straight to the admin (`awaiting_input`). The answer is stored, then delivered behind the worker's current turn, waking it when idle. A question belongs to one stage visit and worker session, so a stage change or reassignment cancels it instead of misdelivering.
- **Messages.** Nonblocking: a worker keeps going. Lead and admin messages wait behind the worker's turn unless sent with `--interrupt` (workers cannot). Worker messages go to the lead, or stay `unrouted` for you when there is none.
- **Recovery.** Unanswered questions fall back to the admin when a lead stops, or reach its replacement. Everything is recorded on the ticket.

## Configure

```yaml
spec:
  agentRuntime:
    type: paseo
  agents:
    - name: lead
      provider: { kind: claude, claude: {} }
      prompt: Groom features with the admin before creating tickets.
    - name: developer
      provider: { kind: codex, codex: {} }
  lead:
    agent: lead
    prompt: Prefer finishing features over starting new ones.
```

`lead.agent` must name an agent that no stage or reviewer uses, and needs a Paseo runtime. See the [Project YAML reference](/reference/project-yaml.md#project-lead) and the [lead example](/examples/agency-workflow-lead.yaml).

## Use

| Who | Command | Purpose |
| --- | --- | --- |
| Admin | `agency project lead start PROJECT` | Start the lead (`show`, `stop`, and `start --replace` manage it). Then talk to it in its Paseo thread. |
| Lead | `agency ticket create`, `edit`, `dispatch`, `archive`, `delete` | Groom and dispatch; project and base default from its token. |
| Worker | `agency ticket question ask ID -m TEXT` | Ask a blocking question and yield. |
| Lead, admin | `agency ticket question list`, `show`, `answer ID Q1 -m TEXT` | Read and answer questions. |
| Lead | `agency ticket question escalate ID Q1 -m TEXT` | Hand a decision to the admin. Only the lead escalates. |
| Anyone on the ticket | `agency ticket message send ID -m TEXT`, `message list ID` | Nonblocking messages and the recorded conversation. |

The [Agency UI](/features/agency-ui.md) lists escalated questions under **Needs your attention** and has a **Project lead** bar to start, replace and stop it. Edits change title and description of unclaimed backlog tickets only; after dispatch, send a message. When a done ticket's [retros](/features/retros.md) are still being collected, archiving returns `409` and the lead's instructions tell it to wait. Flags are in the [CLI reference](/reference/cli.md).

## Limits

- One lead per project; a Paseo runtime is required.
- Edits are refused once a worker is linked or a dispatch is preparing.
- A lead cannot redirect worker credentials to another server URL.
- Deleting does not stop agents, so the lead's instructions say to archive a dispatched ticket first.
- The lead has no access to other projects.
