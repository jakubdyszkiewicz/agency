---
title: Features
weight: 4
---

Each feature has one page with the same shape: what it does, how it works, the Project YAML that turns it on, the commands you use and its limits. Build on the [concepts](/concepts.md) first.

{{< cards >}}
  {{< card link="stage-checks" title="Stage checks" icon="badge-check" subtitle="Run your commands in the worker's workspace before a ticket leaves a stage." >}}
  {{< card link="agent-review" title="Agent review" icon="chat-alt-2" subtitle="A second agent reviews committed work and records findings the author must fix or dispute." >}}
  {{< card link="human-approval" title="Human approval" icon="hand" subtitle="Gate a stage on a person's acceptance and attach evidence to the ticket." >}}
  {{< card link="pull-requests" title="Pull request babysitting" icon="code" subtitle="Keep an agent on a GitHub PR through CI and review until a human merges." >}}
  {{< card link="project-lead" title="Project lead" icon="user-group" subtitle="A lead agent grooms the backlog, dispatches work and answers workers' questions." >}}
  {{< card link="retros" title="Retros" icon="annotation" subtitle="Collect each agent's retrospective when a ticket is done and review them together." >}}
  {{< card link="ticket-traces" title="Ticket traces" icon="chart-bar" subtitle="See every operation Agency performed for a ticket, how long it took and what failed." >}}
  {{< card link="agency-ui" title="Agency UI" icon="view-boards" subtitle="The Paseo plugin: a live board to follow tickets and act on them." >}}
{{< /cards >}}

## Ticket status

Every feature that waits for something shows it as the ticket's status. Agency derives the status on each read; `status_reason` explains it.

| Status | Meaning |
| --- | --- |
| `backlog` | Not started; no agent linked. |
| `working` | Agent active, starting, or receiving a handoff or wake-up. Also while Agency verifies a transition. |
| `awaiting_lead` | The worker yielded while waiting for the project lead's answer. |
| `awaiting_gate` | A human gate, an escalated review or PR, or a PR ready for a human merge. |
| `awaiting_external` | Waiting for CI, GitHub reviewers or mergeability. |
| `awaiting_input` | The agent stopped or needs permission, the stage has no agent, a question needs an admin, or a PR was closed unmerged. |
| `failed` | A handoff or wake-up failed, or the agent session errored or is missing. |
| `done` | Terminal stage reached. |
| `archived` | Ticket archived. |

A background monitor polls Paseo for each open ticket's agent every three seconds (`AGENCY_SERVER_AGENT_STATE_INTERVAL`) and requires ten seconds of idleness (`AGENCY_SERVER_AGENT_IDLE_GRACE`) before a ticket becomes `awaiting_input`. When Paseo is unreachable, or the agent runs on another host, the agent state is `unknown` and the ticket stays `working`.
