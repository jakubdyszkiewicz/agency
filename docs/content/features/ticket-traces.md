---
title: Ticket traces
weight: 7
aliases:
  - /guides/ticket-traces/
---

Agency records everything it does for a ticket as OpenTelemetry-compatible spans: API requests that change it, dispatch and every Paseo call, transitions and each check, reviews, handoffs and their delivery attempts, questions, messages, the GitHub events it acts on, and agent state changes. Use the trace to answer "what happened to this ticket, how long did it take and what failed?".

## How it works

From dispatch on, a ticket is **one trace** that reads as a hierarchy:

```text
ticket · #38 …                                       (dispatch → done or archive)
├─ ticket.stage · stage=implement end=transition
│  ├─ agent.turn · agent=developer start=dispatch end=handed_on
│  │  └─ POST …/transitions · 422
│  │     └─ ticket.transition → transition.attempt → transition.check test → handoff.deliver
│  └─ agent.turn · agent=reviewer start=handoff end=handed_on
└─ ticket.stage · stage=pull-request end=done
   ├─ ticket.wait · waiting_for=pull_request pr=7 end=wakeup
   └─ agent.turn · agent=developer start=wakeup reason=pull_request_check_failed
```

| Span | Meaning |
| --- | --- |
| `ticket` | The root: opens at dispatch, ends at `done` or archive. |
| `ticket.stage` | One visit to a stage; a stage visited twice has two. Dispatch ends the `backlog` visit with `end=dispatched`. |
| `agent.turn` | One period of one agent session working in a stage visit. Starts at dispatch, claim, handoff, stage entry or a wake-up (`reason=`); ends when the agent hands on, hands to a human (`waiting_for_pull_request`, `waiting_for_human`, `waiting_for_review_decision`), is replaced, or the stage or ticket ends. Agent states are events on the turn. |
| `ticket.wait` | The ticket waiting for a person: a PR, an approval or a review decision. Read together, waits show how long a ticket sat with a human. |
| Operations | API mutations with their actor, Paseo calls, checks (command, exit code, duration), handoff deliveries with retries, reviews, questions, messages and PR polls. |

An agent's own requests hang under its open turn; requests by the admin or lead hang under the open wait or stage; work Agency queued continues the trace of the operation that queued it. Failures carry their message; running operations show as running.

**Not recorded:** tokens, message, question, answer, retro and finding bodies, prompts, check output (a check span points to its verification record), denied requests, reads, and routine GitHub polls that find nothing. Recording never fails or slows the operation it traces.

**Access.** Admins read any ticket, a project lead its own project's, and a ticket's worker its own ticket.

**Storage.** Spans live in a separate SQLite file, `AGENCY_SERVER_TRACE_DB_PATH` (default: the database path with `-trace.db`). If it cannot be opened, Agency logs `ticket trace disabled`, keeps working and the API answers `503`. A ticket is about 150–500 spans (0.1–0.4 MB) and nothing is pruned yet. Open ticket, stage and turn spans persist in the ticket database, so deleting the trace file loses history but not open tickets' structure. Archiving keeps a trace; deleting the ticket removes it.

## Configure

Tracing is always on and needs no YAML. Optionally set `AGENCY_SERVER_TRACE_DB_PATH` (see [environment variables](/reference/environment.md)) and include the file in [backups](/guides/operations.md#storage-and-backups).

## Use

| Command | Purpose |
| --- | --- |
| `agency ticket trace ID` | The whole trace as a tree: start time (UTC), duration, status, span name and key attributes; failed spans repeat their error. |
| `agency ticket trace ID --errors` | Only failed spans and their ancestors. |
| `agency ticket trace ID --since 2h` | Spans running at or after a time or duration. |
| `agency ticket trace ID -o json` | Every span with all attributes, events and links. |

`--errors` lists failures of Agency or its dependencies (failed checks, 5xx answers, failed Paseo calls, deliveries or GitHub requests), not routine workflow answers such as a 4xx or a transition handed to a reviewer. Consecutive identical `pull_request.poll` spans fold into one `×N` line; `--all` prints each. `GET /api/v1/tickets/{id}/trace` returns the flat span list with `since`, `trace_id`, `limit` and `page_token`; see the [API reference](/reference/api.md) and the [CLI reference](/reference/cli.md).

In the [Agency UI](/features/agency-ui.md), a collapsed **Trace** section in the ticket details shows the same spans as a timeline with durations, an errors-only filter, links from a failed check to its output, and a refresh every five seconds.

## Limits

- Tickets dispatched before one-trace-per-ticket keep a trace per operation; older tickets have none.
- No retention or pruning, and no OTLP export yet (the model is exportable).
- Operations that belong to no ticket, such as project apply, are not traced.
- Spans of an ordinary operation still running at a restart are closed as errors (`agency.interrupted=true`).
