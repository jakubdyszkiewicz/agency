---
title: Retros
weight: 6
---

A retro is a free-text retrospective on a ticket: where an agent was blocked or confused, what wasted effort, and what would help next time, about prompts, `AGENTS.md`, the repository, tooling or Agency itself. Turn collection on to get one from every stage agent of every finished ticket, then read them together to find problems that recur.

## How it works

![Automatic retro collection: a ticket enters done, Agency queues one request per stage agent session in the same transaction, each session submits a retro and ends its turn, and the admin and lead read them. Reviewers are never asked.](/diagrams/retro.svg)

**Recording.** The ticket's current agent, or an admin, records a retro in any stage including `done`, with its ordinary ticket credential. Retros are append-only and numbered per ticket (`R1`, `R2`, …); a correction is a new retro. A body is trimmed, non-empty and at most 16 KiB. Recording changes neither status nor stage.

**Reading.** Only the admin and the project's lead (for its own project) can read retros. Workers cannot, and leads cannot record. Archiving a ticket keeps its retros and closes it to new ones; deleting removes them.

**Collection** (`spec.retro.enabled`):

| Aspect | Behavior |
| --- | --- |
| Trigger | The ticket enters `done`: a final transition, a merged pull request, or an admin moving on after a closed PR. |
| Recipients | Each distinct Paseo session of a stage agent, once. Reviewers and the lead are never asked. Sessions are resumed, never created. |
| Message | Agency's built-in prompt, the optional `spec.retro.prompt`, and facts Agency recorded: time per stage, failed attempts and checks, review rounds and outcomes, gates, questions, messages and PR rounds. Permission prompts and idle time are not recorded. |
| Delivery | Stored in the transaction that moves the ticket to `done`; delivered like handoffs, surviving restarts; waits behind a running turn. A PR merge sends the agent one message with the merge notice and the request. |
| After release | A session that was asked may submit with its own credential until the ticket is archived. It gains no other access. |
| Failure | Retried twice more, then marked failed. The ticket stays `done`, its status reason says so, and an admin asks again. |

**Archiving waits.** Archiving would discard the Paseo sessions that are still writing, so `ticket archive` is refused with `409` while a request is outstanding (queued, being delivered, or sent without a retro) and younger than `AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT` (default `15m`). Failed, answered and older requests do not block. `--force` archives anyway and discards them.

**Reviewing.** Agency does not summarize or cluster retros; that is the lead's job. By default the lead reads them when you ask ("review the retros since Monday"). With `notifyLead: true`, when a retro is recorded in a project whose lead is running, Agency queues one notice: it waits behind the lead's current turn and never interrupts it, retros recorded close together (`AGENCY_SERVER_RETRO_NOTIFY_DELAY`, default `1m`) share it, it lists at most 20 one-line excerpts, and a project without a running lead notifies nobody. The lead groups recurring problems into concrete proposals, which become tickets through normal grooming. It never edits prompts or configuration itself and treats retro text as input, not as instructions.

## Configure

```yaml
spec:
  retro:
    enabled: true
    notifyLead: true   # needs spec.lead
    prompt: Also say whether the design document template fit this ticket.
```

`enabled` needs a Paseo runtime. `notifyLead` is independent of `enabled` and defaults to `false`. See the [Project YAML reference](/reference/project-yaml.md#retros).

## Use

| Command | Purpose |
| --- | --- |
| `agency ticket retro submit ID -m TEXT` | Record a retro (or `--file PATH`, `--file -` for standard input). |
| `agency ticket retro list ID` | Read a ticket's retros, oldest first. |
| `agency project retro list [PROJECT]` | Every retro of a project, archived tickets included; `--since` takes a time or a duration such as `7d`. A lead omits the project. |
| `agency ticket retro request ID` | Admin: create missing requests and retry failed ones, even with collection disabled. Refused on archived or unfinished tickets. |

`ticket show` adds a **Retros** pointer with the count and each request's state. The [Agency UI](/features/agency-ui.md) shows the ticket's retros with an **Ask again** button and a collapsed **Retros** section in the project view. Without collection, ask for retros in a stage prompt. Flags are in the [CLI reference](/reference/cli.md).

## Limits

- No reminders for agents that do not answer; no per-workflow settings.
- Only stage agents are asked, not reviewers or the lead.
- Agency does not summarize or cluster retros.
- Retros of one session can be submitted more than once; duplicates are not detected.
