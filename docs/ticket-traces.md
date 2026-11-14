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

The trace never contains tokens, message, question, answer, retro or finding bodies, prompts, or check output. A check span refers to its verification record: the attempt ID (`awf.attempt.id`) is on its parent `transition.attempt` span, the check itself carries `awf.check.name` and `awf.check.index`. `awf ticket verification list` and the board's Checks section show the output.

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
- **`--errors`** keeps only failed spans and their ancestors. A span is failed when AWF or something it depends on failed: a failing check, a failed attempt, a 5xx answer, a failed Paseo call, delivery or GitHub request. Routine workflow answers are not failures: a 4xx response, a transition handed to a reviewer or a human, a watched pull request and a transition refused while AWF delivers a message leave the span without a status (or `ok`) and are never listed by `--errors`.
- **`--since TIME`** takes an RFC 3339 time or a duration such as `2h` or `7d` and keeps the spans that were running at or after it. With `--errors`, the CLI fetches the whole trace of an error span whose ancestors ended before the window.
- **`-o json`** prints every span with every attribute, event and link, as the API returns them.

A span whose parent is outside the selection is shown as a root with `(parent outside the selection)`.

## What is recorded

Every span has a trace ID, span ID, parent span ID, name, kind, nanosecond start and end time, status with an error message, typed attributes, events and links, as in OpenTelemetry. Attribute names follow the OpenTelemetry semantic conventions where one exists (`http.request.method`, `process.command_line`, `process.exit.code`, `error.type`); AWF's own use the `awf.` prefix (`awf.response.message`, the message of a 4xx answer; `awf.transition.outcome`, one of `passed`, `waiting_for_review`, `waiting_for_human`, `waiting_for_pull_request`, `refused` or `failed`; `awf.ticket.id`, `awf.actor`, `awf.stage`, `awf.paseo.host.id`, ...).

| Area | Spans |
| --- | --- |
| API | One server span per authorized mutating request on a ticket, with the OpenAPI operation, the authenticated subject and role, and the status code. Denied requests and reads are not recorded. |
| Tickets | `ticket.create`, `ticket.edit`, `ticket.archive`, `ticket.delete`, `ticket.claim`. |
| Dispatch | `dispatch` with `dispatch.reconcile` steps; every Paseo call as `paseo.git.resolve_base` (with a `paseo.git.fetch` child; `awf.git.base.requested`, `awf.git.base.ref` and `awf.git.base.commit`), `paseo.workspace.create`, `paseo.agent.create`, `paseo.agent.message`, `paseo.agent.list`, `paseo.workspace.archive`, and so on, with the Paseo host, workspace and agent IDs. |
| Transitions | `ticket.transition`, `transition.attempt`, `git.snapshot`, one `transition.check` per check (command, exit code, duration, status), `review.plan`, `transition.gate`, `gate.accept`. |
| Handoffs | `handoff.queue`, and one `handoff.deliver` per delivery attempt with its outcome (`sent`, `retry`, `failed`), attempt number and backoff. |
| Collaboration | `question.ask`, `question.answer`, `question.escalate`, `message.send`, `lead_notification.queue`/`deliver`, `approval.notify`, `retro.request`, `retro.submit`. |
| Reviews | `review.finding.*`, `review.submit`. |
| Pull requests | `pull_request.poll` for every GitHub poll (batch size, requests, rate limit, failure and backoff), `pull_request.escalate`, `pull_request.resume`. |
| Agent state | `agent.state` for each observed state change (not every monitor tick). |

Work that AWF queues in a database row (a handoff, an approval wake-up, a lead notification, a dispatch) continues the trace of the operation that queued it, so a transition and the deliveries it caused stay one tree. The eleventh and later delivery attempts start their own traces, linked to the queuing span.

Recording never fails or slows the operation it traces: a tracing error is logged and dropped. Operations that belong to no ticket (project apply, lead sessions) are not traced.

## On the board

The board's ticket details show the same trace in a **Trace** section below the stage panel. It covers the whole ticket (the stage selection does not filter it), starts collapsed and loads nothing until you expand it.

**Rows.** Each row is one span, in start order: local start time, the span name with its key attributes (the same list and order as `awf ticket trace`), the status, the duration and a bar. The status is ok (check), error (cross), running (dashed circle) or a muted dot for a span that ended without a status. A failed span repeats its error message under the row. Each operation is its own trace, so roots are listed in start order with a separator at each new day, and a bar is scaled to its root's extent rather than the ticket's lifetime. A running span shows `▶` and its elapsed time, which ticks every second. Narrow layouts wrap the row and drop the bar.

**Expansion.** Roots start collapsed, so a ticket reads as one row per operation. The ancestors of every error and every running span open by themselves and stay open when the span finishes. Use a row's chevron to open or close its children; your choice is kept across refreshes.

**Folded polls.** Consecutive successful `pull_request.poll` spans of one pull request with the same outcome and no children fold into one row, `pull_request.poll ×N`, with the time range of the run. Its chevron ("Expand N polls of owner/repo#number") shows the individual polls, 100 at a time (**Show 100 more**).

**Errors only** keeps the spans with status error and their ancestors, with every kept span open. It is disabled while there are no errors. The window chips **All**, **24 h** and **1 h** narrow what is loaded; a span whose parent falls outside the window is a root marked "parent not loaded" with a **Load whole trace** action, and **Errors only** then loads the whole trace of each such error span by itself.

**Loading and refresh.** The board loads up to 5,000 spans at a time. When more exist it says so and offers **Load more**; a section stopped at that point does not refresh until the rest is loaded or a shorter window is chosen. Otherwise the section refreshes every five seconds, asking only for what changed since the latest span it has, so a running span updates and a finished one ends without reopening the ticket.

**Span details.** Select a row to open its details: name, kind, status and the full error message, start and end (local, and as the API returned them), trace, span and parent IDs, every attribute, events and links. **Show linked span** selects a loaded linked span; **Load linked trace** fetches it.

**Links into the board.** A check span has **Show output**, which opens the Checks section of the attempt's stage with that check expanded (while the attempt is still running its output is not stored yet; the link appears once it finishes). Spans of a review have **Show review**, spans of the pull request watch **Show pull request** and **Open on GitHub**, and spans that carry the Paseo agent of one of the ticket's agents **Open agent thread**.

**Errors and disabled tracing.** A failed request is shown in red above the spans, as in the other sections, and the spans already loaded stay. When the server answers `503`, the section says that tracing is disabled on the AWF server; it recovers once the server restarts with a working trace file.

## Storage

Spans are stored in a separate SQLite file, `AWF_SERVER_TRACE_DB_PATH`, which defaults to the ticket database path with `.db` replaced by `-trace.db` (`awf.db` becomes `awf-trace.db`). A writer batches spans, so tracing does not take part in ticket transactions. If the file cannot be opened, AWF logs `ticket trace disabled` and keeps working; `GET /api/v1/tickets/{id}/trace` answers `503`.

- The trace survives restarts. A span still running when AWF stopped is closed as an error with `awf.interrupted=true`.
- Archiving a ticket keeps its trace; deleting the ticket deletes it.
- The trace starts with the version that introduced it; older tickets have none.
- **Growth and retention.** A ticket without a pull request stage adds a few hundred spans (about 0.2–0.5 MB). Each day a pull request stays open adds about 1,440 poll spans (about 1 MB at the default 60 s interval). Nothing is pruned yet. The trace file may be removed while AWF is stopped without affecting tickets.

## API

`GET /api/v1/tickets/{id}/trace` returns a flat list of spans with parent span IDs in start order. `since`, `trace_id`, `limit` (default 1000, at most 5000) and `page_token` narrow and page it. See the [API reference](api.md).
