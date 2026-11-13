# Ticket traces

AWF records a trace of everything it does for a ticket: API requests that change it, dispatch and every Paseo call, transitions and each check, reviews, handoffs and every delivery attempt, questions and messages, pull request polls, and agent state changes. `awf ticket trace ID` prints it as one ordered tree: who did what, when, how long it took and what failed. The design is in the ticket trace design (`docs/ticket-trace-design.md` in the repository).

```sh
awf ticket trace 35
awf ticket trace 35 --errors
awf ticket trace 35 --since 2h
awf ticket trace 35 -o json
```

## Who can read it

| Caller | Access |
| --- | --- |
| Admin | Any ticket (`tickets:read`). |
| Project lead | Tickets of its own project; another project's ticket reads as not found. |
| Ticket worker | Its own ticket (`ticket:read`); another ticket is `403`. A released retro session has no access. |

The trace never contains tokens, message, question, answer, retro or finding bodies, prompts, or check output. A check span refers to its verification record (`awf.attempt.id`, `awf.check.index`); `awf ticket verification list` shows the output.

## Reading the output

Each line shows the start time (UTC), the duration, the status (`ok`, `err` or `▶` for running), the span name and its key attributes. A failed span repeats its error message on the next line, prefixed `✗`. Child spans are indented under their parent.

```text
## 2026-11-13
20:31:40.120    4m02s  err  POST /api/v1/tickets/{id}/transitions · transitionTicket · project/awf/ticket/35/agent/developer (project_agent) · 422
20:31:40.125    4m02s  err  └─ ticket.transition · from=implement to=review
20:31:41.020     3.4s  ok         ├─ transition.check · check=test exit=0
20:31:44.420    3m58s  err        └─ transition.check · check=integration exit=1
                                     ✗ check "integration" failed: exit code 1
20:40:00.000       ×58  ok  pull_request.poll · repo=example/repo outcome=unchanged (20:40–21:37, 58 polls)
21:38:00.010   ▶ 1.9s  ▶   transition.check · check=integration · running for 1.9s
```

- **Running spans** (a check that is executing now) have no end time and show `▶` with the elapsed time.
- **Folding.** Consecutive successful polls of one pull request with the same outcome and no children collapse into one `×N` line. `--all` prints each one.
- **`--errors`** keeps only failed spans and their ancestors.
- **`--since TIME`** takes an RFC 3339 time or a duration such as `2h` or `7d` and keeps the spans that were running at or after it. With `--errors`, the CLI fetches the whole trace of an error span whose ancestors ended before the window.
- **`-o json`** prints every span with every attribute, event and link, as the API returns them.

A span whose parent is outside the selection is shown as a root with `(parent outside the selection)`.

## What is recorded

Every span has a trace ID, span ID, parent span ID, name, kind, nanosecond start and end time, status with an error message, typed attributes, events and links, as in OpenTelemetry. Attribute names follow the OpenTelemetry semantic conventions where one exists (`http.request.method`, `process.command_line`, `process.exit.code`, `error.type`); AWF's own use the `awf.` prefix (`awf.ticket.id`, `awf.actor`, `awf.stage`, `awf.paseo.host.id`, ...).

| Area | Spans |
| --- | --- |
| API | One server span per authorized mutating request on a ticket, with the OpenAPI operation, the authenticated subject and role, and the status code. Denied requests and reads are not recorded. |
| Tickets | `ticket.create`, `ticket.edit`, `ticket.archive`, `ticket.delete`, `ticket.claim`. |
| Dispatch | `dispatch` with `dispatch.reconcile` steps; every Paseo call as `paseo.workspace.create`, `paseo.agent.create`, `paseo.agent.message`, `paseo.agent.list`, `paseo.workspace.archive`, and so on, with the Paseo host, workspace and agent IDs. |
| Transitions | `ticket.transition`, `transition.attempt`, `git.snapshot`, one `transition.check` per check (command, exit code, duration, status), `review.plan`, `transition.gate`, `gate.accept`. |
| Handoffs | `handoff.queue`, and one `handoff.deliver` per delivery attempt with its outcome (`sent`, `retry`, `failed`), attempt number and backoff. |
| Collaboration | `question.ask`, `question.answer`, `question.escalate`, `message.send`, `lead_notification.queue`/`deliver`, `approval.notify`, `retro.request`, `retro.submit`. |
| Reviews | `review.finding.*`, `review.submit`. |
| Pull requests | `pull_request.poll` for every GitHub poll (batch size, requests, rate limit, failure and backoff), `pull_request.escalate`, `pull_request.resume`. |
| Agent state | `agent.state` for each observed state change (not every monitor tick). |

Work that AWF queues in a database row (a handoff, an approval wake-up, a lead notification, a dispatch) continues the trace of the operation that queued it, so a transition and the deliveries it caused stay one tree. The eleventh and later delivery attempts start their own traces, linked to the queuing span.

Recording never fails or slows the operation it traces: a tracing error is logged and dropped. Operations that belong to no ticket (project apply, lead sessions) are not traced.

## Storage

Spans are stored in a separate SQLite file, `AWF_SERVER_TRACE_DB_PATH`, which defaults to the ticket database path with `.db` replaced by `-trace.db` (`awf.db` becomes `awf-trace.db`). A writer batches spans, so tracing does not take part in ticket transactions. If the file cannot be opened, AWF logs `ticket trace disabled` and keeps working; `GET /api/v1/tickets/{id}/trace` answers `503`.

- The trace survives restarts. A span still running when AWF stopped is closed as an error with `awf.interrupted=true`.
- Archiving a ticket keeps its trace; deleting the ticket deletes it.
- The trace starts with the version that introduced it; older tickets have none.
- **Growth and retention.** A ticket without a pull request stage adds a few hundred spans (about 0.2–0.5 MB). Each day a pull request stays open adds about 1,440 poll spans (about 1 MB at the default 60 s interval). Nothing is pruned yet. The trace file may be removed while AWF is stopped without affecting tickets.

## API

`GET /api/v1/tickets/{id}/trace` returns a flat list of spans with parent span IDs in start order. `since`, `trace_id`, `limit` (default 1000, at most 5000) and `page_token` narrow and page it. See the [API reference](api.md).
