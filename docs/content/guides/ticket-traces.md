---
title: Ticket traces
weight: 4
---

Agency records a trace of everything it does for a ticket: API requests that change it, dispatch and every Paseo call, transitions and each check, reviews, handoffs and every delivery attempt, questions and messages, the pull request events it acts on, and agent state changes. From dispatch on, a ticket has **one trace** that reads as a hierarchy: the ticket, its stages, the agent turns in each stage and what each turn did. `agency ticket trace ID` prints it as one tree: who did what, when, how long it took and what failed. The design is in the ticket trace design (`docs/ticket-trace-design.md` in the repository).

## The hierarchy

```text
ticket · #38 Make a ticket's trace one hierarchy                    (opens at dispatch, ends at done or archive)
├─ ticket.stage · stage=backlog end=dispatched to=implement
│  └─ POST /api/v1/tickets/{id}/dispatch · launchDispatch · admin/alice (admin) · 200
│     └─ dispatch → paseo.workspace.create, paseo.agent.create, ticket.claim …
├─ ticket.stage · stage=implement end=transition to=pull-request
│  ├─ agent.turn · agent=developer start=dispatch end=handed_on
│  │  │  states: running 12m · idle 5s · running 3m
│  │  └─ POST …/transitions · transitionTicket · …/agent/developer (project_agent) · 422
│  │     └─ ticket.transition → transition.attempt → transition.check test, review.plan → handoff.queue → handoff.deliver
│  ├─ agent.turn · agent=reviewer start=handoff end=handed_on
│  │  ├─ POST …/findings · createFinding        └─ POST …/submit · submitReview
│  └─ agent.turn · agent=developer start=handoff end=stage_ended
└─ ticket.stage · stage=pull-request end=done
   ├─ agent.turn · agent=developer start=stage end=waiting_for_pull_request     (the agent opened the PR and yielded)
   │  └─ POST …/questions … (the agent's own requests)
   ├─ ticket.wait · waiting_for=pull_request pr=7 end=wakeup                    (the ticket waits for the PR's human review)
   │  └─ pull_request.poll · repo=example/repo pr=7 outcome=round_opened        (events: CI check K1 failed)
   ├─ agent.turn · agent=developer start=wakeup reason=pull_request_check_failed end=waiting_for_pull_request
   └─ ticket.wait · waiting_for=pull_request pr=7 end=done
      └─ pull_request.poll · outcome=merged                                     (event: pull_request.merged)
```

- **`ticket`** is the root. It opens when the ticket is first dispatched (or claimed, or moved out of the backlog by hand) and ends when the ticket reaches done (`agency.ticket.end_reason=done`) or is archived (`archived`).
- **`ticket.stage`** is one visit to a stage. It opens when the ticket enters the stage and ends when it leaves it (`transition`, `merged`, `done`, `archived`). Dispatch ends the `backlog` visit with `end=dispatched`: the dispatched agent works in the workflow's first stage, so its first turn is under that stage. A stage visited twice has two spans.
- **`agent.turn`** is one period in which one agent session is working on the ticket in one stage visit. It carries the agent name and the Paseo host, workspace and agent IDs. It **starts** when Agency hands work to an agent: the dispatch (`dispatch`), a claim by another session (`claim`), a stage or review handoff that is delivered (`handoff`), the ticket entering a stage that its current agent keeps (`stage`), or Agency waking the agent that has no open turn (`wakeup`, with `reason=`). It **ends** when the agent hands on (`handed_on`: its transition queued a review or a stage handoff, or its review was submitted), **when the agent hands the work to a human** (`waiting_for_pull_request`: its transition started or advanced the pull request watch, so the PR waits for human review and merge; `waiting_for_human`: its transition stopped at a human approval gate; `waiting_for_review_decision`: the reviewer's escalated submission waits for an admin), when another session takes over (`replaced`), when the stage ends (`stage_ended`), or with the ticket (`done`, `archived`). A turn links to the span that started it (`started_by`).
- **`ticket.wait`** shows the ticket waiting for a person, not an agent. It opens under the stage when a turn ends at a human hand-off and carries `waiting_for=pull_request` (`pr=`), `approval` (`gates=`) or `review_decision` (`review=`). It runs until Agency acts again and ends with `end=wakeup` (a new turn started), `approved` (the gate was accepted), `decided` (the last escalated finding was decided), the end of the stage (`merged`, `transition`, `done`) or `archived`. At most one wait is open. A time-axis view reads the waits as the time a ticket sat with a human.
- **Wake-ups.** When Agency wakes an agent whose turn is open (an answer or message while it works), the wake-up is a `turn.wake` event on that turn. When the agent has no open turn because it handed the work to a human, the wake-up starts a **new turn** (`start=wakeup`) and ends the wait. `reason=` names the wake-up: `pull_request_check_failed`, `pull_request_comment` (a comment, review or thread), `pull_request_conflict`, `pull_request_behind`, `pull_request_head_moved` (someone else pushed), `pull_request_resumed` (an admin granted another round or restarted a closed PR), `pull_request_open` (the reminder to open the PR), `message`, `answer` or `approval`. A wake-up never starts a turn while another agent holds the ticket or a handoff to another agent is pending.
- **Agent state** (running, idle, waiting for permission, ...) is recorded as `agent.state` events on the turn, not as spans. The CLI prints them as one `states:` line under the turn, each state with how long it lasted; a turn whose agent was observed in state `error` or `missing` counts as an error line for `--errors`.

The waits and turns are rows in Agency's database, so an open wait survives a restart of Agency like the other long-lived spans.

**Where operations go.** An API request by the ticket's agent hangs under that agent's open turn, so its transition, the attempt and the checks sit under the agent. A request by the admin or the project lead (a message, an answer, a gate approval, a review decision, an edit, the dispatch) hangs under the open `ticket.wait` when the ticket waits for a human, else under the open stage. Pull request polls and reminders run while the ticket waits, so they hang under the open `ticket.wait`. Work Agency queued (a handoff delivery, a lead notification, an approval wake-up) continues the span that queued it, so it stays under whatever caused it. After the ticket is done, late operations hang under the ended root.

**Before dispatch and old tickets.** Creating, editing and uploading to a backlog ticket keep their own small traces: they show as roots before the ticket root. A ticket that was already dispatched when this version arrived keeps one trace per operation for its whole life: the CLI and the board show both shapes.

```sh
agency ticket trace 35
agency ticket trace 35 --errors
agency ticket trace 35 --since 2h
agency ticket trace 35 -o json
```

## Who can read it

| Caller | Access |
| --- | --- |
| Admin | Any ticket (`tickets:read`). |
| Project lead | Tickets of its own project; another project's ticket reads as not found. |
| Ticket worker | Its own ticket (`ticket:read`); another ticket is `403`. A released retro session has no access. |

The trace never contains tokens, message, question, answer, retro or finding bodies, prompts, or check output. A check span refers to its verification record: the attempt ID (`agency.attempt.id`) is on its parent `transition.attempt` span, the check itself carries `agency.check.name` and `agency.check.index`. `agency ticket verification list` and the board's Checks section show the output.

## Reading the output

Each line shows the start time (UTC), the duration, the status (`ok`, `err` or `▶` for running), the span name and its key attributes. A failed span repeats its error message on the next line, prefixed `✗`. Child spans are indented under their parent.

```text
## 2026-11-13
20:07:02.300  ▶ 1h31m   ▶    ticket · #35 Record a trace of everything Agency does for a ticket
20:07:53.700  ▶ 1h30m   ▶    └─ ticket.stage · stage=implement
20:07:53.700  ▶ 1h30m   ▶       └─ agent.turn · agent=developer start=stage · running for 1h30m
                                   │  states: running 23m40s · idle 5s · running ▶ 1h06m
20:31:40.120    4m02s   err        ├─ POST /api/v1/tickets/{id}/transitions · transitionTicket · project/agency/ticket/35/agent/developer (project_agent) · 422
20:31:40.125    4m02s   err        │  └─ ticket.transition · from=implement to=review
20:31:41.020     3.4s   ok         │     ├─ transition.check · check=test exit=0
20:31:44.420    3m58s   err        │     └─ transition.check · check=integration exit=1
                                   │        ✗ check "integration" failed: exit code 1
21:38:00.010   ▶ 1.9s   ▶          └─ transition.check · check=integration · running for 1.9s
```

- **Running spans** (a check that is executing now) have no end time and show `▶` with the elapsed time.
- **Folding.** Consecutive sibling `pull_request.poll` spans of one pull request with the same status, outcome or error message and no children collapse into one `×N` line: the routine polls of a ticket traced before one trace per ticket, and repeated failed polls while GitHub is down. `--all` prints each one.
- **`--errors`** keeps only failed spans and their ancestors: the ticket, the stage and the turn above a failed check. A span is failed when Agency or something it depends on failed: a failing check, a failed attempt, a 5xx answer, a failed Paseo call, delivery or GitHub request. Routine workflow answers are not failures: a 4xx response, a transition handed to a reviewer or a human, a watched pull request and a transition refused while Agency delivers a message leave the span without a status (or `ok`) and are never listed by `--errors`.
- **`--since TIME`** takes an RFC 3339 time or a duration such as `2h` or `7d` and keeps the spans that were running at or after it. With `--errors`, the CLI fetches the whole trace of an error span whose ancestors ended before the window.
- **`-o json`** prints every span with every attribute, event and link, as the API returns them.

A span whose parent is outside the selection is shown as a root with `(parent outside the selection)`.

## What is recorded

Every span has a trace ID, span ID, parent span ID, name, kind, nanosecond start and end time, status with an error message, typed attributes, events and links, as in OpenTelemetry. Attribute names follow the OpenTelemetry semantic conventions where one exists (`http.request.method`, `process.command_line`, `process.exit.code`, `error.type`); Agency's own use the `agency.` prefix (`agency.response.message`, the message of a 4xx answer; `agency.transition.outcome`, one of `passed`, `waiting_for_review`, `waiting_for_human`, `waiting_for_pull_request`, `refused` or `failed`; `agency.ticket.id`, `agency.actor`, `agency.stage`, `agency.paseo.host.id`, ...).

| Area | Spans |
| --- | --- |
| API | One server span per authorized mutating request on a ticket, with the OpenAPI operation, the authenticated subject and role, and the status code. Denied requests and reads are not recorded. |
| Tickets | `ticket.create`, `ticket.edit`, `ticket.archive`, `ticket.delete`, `ticket.claim`. |
| Dispatch | `dispatch` with `dispatch.reconcile` steps; every Paseo call as `paseo.git.resolve_base` (with a `paseo.git.fetch` child; `agency.git.base.requested`, `agency.git.base.ref` and `agency.git.base.commit`), `paseo.workspace.create`, `paseo.agent.create`, `paseo.agent.message`, `paseo.agent.list`, `paseo.workspace.archive`, and so on, with the Paseo host, workspace and agent IDs. |
| Transitions | `ticket.transition`, `transition.attempt`, `git.snapshot`, one `transition.check` per check (command, exit code, duration, status), `review.plan`, `transition.gate`, `gate.accept`. |
| Handoffs | `handoff.queue`, and one `handoff.deliver` per delivery attempt with its outcome (`sent`, `retry`, `failed`), attempt number and backoff. |
| Collaboration | `question.ask`, `question.answer`, `question.escalate`, `message.send`, `lead_notification.queue`/`deliver`, `approval.notify`, `retro.request`, `retro.submit`. |
| Reviews | `review.finding.*`, `review.submit`. |
| Ticket, stages, turns | `ticket`, `ticket.stage` and `agent.turn`, described above. They stay open for minutes to hours and survive Agency restarts with the same IDs. |
| Pull requests | `pull_request.poll` only when a poll finds something Agency acts on or fails: a round opens (a failing check, a review comment or thread needing an answer, a conflict, the base moving under `requireUpToDate`, someone else pushing), an item opens or is resolved, the watch escalates, the PR closes, reopens or merges, or GitHub errors (rate limits, request failures, a PR that cannot be found). The poll carries `pull_request.item`, `pull_request.round_opened` and `pull_request.merged` events, and hangs under the stage agent's turn. Routine polls that find nothing are not recorded. Also `pull_request.escalate`, `pull_request.resume`. |
| Agent state | `agent.state` events on the turn, for each observed state change (not every monitor tick). Tickets without a trace root keep `agent.state` root spans. |

Work that Agency queues in a database row (a handoff, an approval wake-up, a lead notification, a dispatch) continues the trace of the operation that queued it, so a transition and the deliveries it caused stay one tree. The first ten delivery attempts are always recorded; later attempts of work that retries forever (answers, messages, wake-ups) are recorded only when their outcome or error differs from the previous attempt, so a failure that repeats for an hour adds one span instead of fifty.

Recording never fails or slows the operation it traces: a tracing error is logged and dropped. Operations that belong to no ticket (project apply, lead sessions) are not traced.

## On the board

The board's ticket details show the same trace in a **Trace** section below the stage panel. It covers the whole ticket (the stage selection does not filter it), starts collapsed and loads nothing until you expand it.

**Rows.** Each row is one span, in start order: local start time, the span name with its key attributes (the same list and order as `agency ticket trace`), the status, the duration and a bar. The status is ok (check), error (cross), running (dashed circle) or a muted dot for a span that ended without a status. A failed span repeats its error message under the row. Roots are listed in start order with a separator at each new day. A ticket dispatched with one trace per ticket has one root, `ticket`, whose bar spans the ticket's lifetime from dispatch, so a turn's bar shows where it lies in the ticket; the create, edit and upload requests before dispatch, and tickets traced per operation, have a root per operation. A running span shows `▶` and its elapsed time, which ticks every second. Narrow layouts wrap the row and drop the bar.

**Expansion.** The `ticket` root and its `ticket.stage` spans open by themselves, so the section shows the ticket, its stages and their turns at once; turns and operations start collapsed. The ancestors of every error and every running span also open by themselves and stay open when the span finishes. Use a row's chevron to open or close its children; your choice is kept across refreshes. Turn events (agent states, wake-ups) are listed in the span details.

**Folded polls.** Consecutive successful `pull_request.poll` spans of one pull request with the same outcome and no children fold into one row (routine polls of tickets traced per operation; a ticket with one trace has none), `pull_request.poll ×N`, with the time range of the run. Its chevron ("Expand N polls of owner/repo#number") shows the individual polls, 100 at a time (**Show 100 more**).

**Errors only** keeps the spans with status error and their ancestors, with every kept span open. It is disabled while there are no errors. The window chips **All**, **24 h** and **1 h** narrow what is loaded; a span whose parent falls outside the window is a root marked "parent not loaded" with a **Load whole trace** action, and **Errors only** then loads the whole trace of each such error span by itself.

**Loading and refresh.** The board loads up to 5,000 spans at a time. When more exist it says so and offers **Load more**; a section stopped at that point does not refresh until the rest is loaded or a shorter window is chosen. Otherwise the section refreshes every five seconds, asking only for what changed since the latest span it has, so a running span updates and a finished one ends without reopening the ticket.

**Span details.** Select a row to open its details: name, kind, status and the full error message, start and end (local, and as the API returned them), trace, span and parent IDs, every attribute, events and links. **Show linked span** selects a loaded linked span; **Load linked trace** fetches it.

**Links into the board.** A check span has **Show output**, which opens the Checks section of the attempt's stage with that check expanded (while the attempt is still running its output is not stored yet; the link appears once it finishes). Spans of a review have **Show review**, spans of the pull request watch **Show pull request** and **Open on GitHub**, and spans that carry the Paseo agent of one of the ticket's agents **Open agent thread**.

**Errors and disabled tracing.** A failed request is shown in red above the spans, as in the other sections, and the spans already loaded stay. When the server answers `503`, the section says that tracing is disabled on the Agency server; it recovers once the server restarts with a working trace file.

## Storage

Spans are stored in a separate SQLite file, `AGENCY_SERVER_TRACE_DB_PATH`, which defaults to the ticket database path with `.db` replaced by `-trace.db` (`agency.db` becomes `agency-trace.db`). A writer batches spans, so tracing does not take part in ticket transactions. If the file cannot be opened, Agency logs `ticket trace disabled` and keeps working; `GET /api/v1/tickets/{id}/trace` answers `503`.

- The trace survives restarts. An ordinary span (a request, a check, a delivery) still running when Agency stopped is closed as an error with `agency.interrupted=true`. The ticket, stage and turn spans are not: they keep their IDs in the ticket database and end when their end condition happens, in whichever Agency process that is. The next start also republishes any of them that the stopped process had not yet written.
- Archiving a ticket ends its open root, stage and turn (`archived`) and keeps its trace; deleting the ticket deletes it.
- The trace starts with the version that introduced it; older tickets have none. Tickets dispatched before one trace per ticket keep a trace per operation.
- **Growth and retention.** A ticket, with or without a pull request stage, is about 150–500 spans (0.1–0.4 MB) in one trace, however long its pull request stays open: only polls that matter are recorded, so an open PR adds a few spans a day, not 1,440. Nothing is pruned yet. The trace file may be removed while Agency is stopped without affecting tickets: the open ticket, stage and turn spans reappear from the ticket database at the next start.
- **OTLP.** The model is exportable later: a span exports once, when it ends, so a backend receives a ticket's trace bottom-up over minutes to hours and shows it as in progress until the root ends. See the OTLP mapping in the design.

## API

`GET /api/v1/tickets/{id}/trace` returns a flat list of spans with parent span IDs in start order. `since`, `trace_id`, `limit` (default 1000, at most 5000) and `page_token` narrow and page it. See the [API reference](/reference/api.md).
