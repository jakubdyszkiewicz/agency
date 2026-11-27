# Ticket trace design

Status: implemented (ticket 35). Revised and implemented by ticket 40: a
ticket's trace is one hierarchy, the ticket, its stages, the
agent turns in each stage and the operations of each turn, instead of one
trace per operation. This document describes how Agency records a trace of
everything it does for a ticket, in an OpenTelemetry-compatible span model
stored in SQLite. The admin, the ticket's project lead and the ticket's own
worker read it as one tree with `agency ticket trace ID`.

## Revision: one trace per ticket (ticket 40)

Ticket 35 started a new trace for every API request, background delivery,
GitHub poll and agent state change, so a ticket's trace reads as a flat,
time-ordered list of roots. It rejected one trace per ticket because tickets
were assumed to last days and a pull request stage to add about 1,440 polls a
day. The admin decided otherwise: tickets usually finish within ten minutes
to a few hours, and routine GitHub polls are no longer recorded. One trace
per ticket then stays at a few hundred spans, which suits SQLite and a later
OTLP export.

```text
POST /api/v1/tickets · createTicket                  (own small trace: before dispatch)
ticket #38                                           (root: dispatch → done or archive)
├─ ticket.stage backlog                              (ends at dispatch: end=dispatched)
│  └─ POST …/dispatch · launchDispatch               (lead request: child of the stage)
│     └─ dispatch → paseo.* calls, ticket.claim
├─ ticket.stage implement                            (the dispatch moves the ticket here)
│  ├─ agent.turn developer                           (dispatch → handed on to the reviewer)
│  │  ├─ POST …/transitions → ticket.transition → transition.attempt
│  │  │  ├─ transition.check test, transition.check integration
│  │  │  └─ review.plan → handoff.queue → handoff.deliver …
│  │  └─ events: agent.state running · idle · running
│  ├─ agent.turn reviewer                            (handoff review_request → handed on)
│  │  └─ POST findings, POST …/submit → review.submit → handoff.queue
│  └─ agent.turn developer                           (handoff review_result → stage ended)
│     └─ POST …/transitions → … checks reused
└─ ticket.stage pull-request
   ├─ agent.turn developer                           (stage → waiting_for_pull_request)
   │  └─ POST …/transitions → pull_request watch starts; the agent yields
   ├─ ticket.wait pull_request                       (the PR waits for a human; ends: wakeup)
   │  └─ pull_request.poll  round_opened (check K1 failed) → handoff.queue
   ├─ agent.turn developer                           (wakeup pull_request_check_failed → waiting_for_pull_request)
   │  └─ POST …/transitions → pull_request.round.submit …; events: agent.state …
   └─ ticket.wait pull_request                       (ends with the stage: done)
      └─ pull_request.poll  merged → retro.request; stage and root end
```

What changes, and what each part of this document now says:

| Part | Section |
| --- | --- |
| One trace per ticket from dispatch: root, stage, turn and wait spans, their start and end rules (a turn ends when its agent hands the work to a human, a `ticket.wait` span shows the wait, and a wake-up after it starts a new turn), and where every operation is parented. | [Ticket trace hierarchy](#ticket-trace-hierarchy) |
| Long-lived ("durable") spans recorded through the storage layer with IDs kept in the main database, so they survive restarts; deferred spans for polls. | [Recording API](#recording-api), [Storage](#storage) |
| Routine GitHub polls dropped; polls that find something Agency acts on, and failed polls, recorded under the turn. | [Pull-request stage](#pull-request-stage) |
| Agent state changes as events on the turn. | [Agent state](#agent-state) |
| OTLP mapping for one trace per ticket. | [OTLP mapping](#otlp-mapping-for-a-future-exporter) |
| CLI tree, board expansion, docs, tests. | [CLI](#cli), [Board](#board), [Test plan](#test-plan) |

**Required for acceptance:** everything in the sections above marked
"(ticket 40)" or described as the current rule, including the trace and main
database migrations, the restart handling, the CLI tree and the board's
automatic expansion of the ticket and its stages.

**Follow-ups, not part of ticket 40:**

- links from the root to the ticket's pre-dispatch traces (create, edit,
  upload), which readers already show as earlier roots of the same ticket;
- the board's time-axis view that draws turns and their agent state segments
  (ticket 41), and folding repeated failed polls on the board;
- the agent's Paseo timeline under its turns (ticket 37);
- the OTLP exporter itself, retention and pruning;
- a periodic, not only startup, repair of durable spans whose trace record
  was dropped;
- updating the root's `agency.ticket.title` when the ticket is edited.

Coordination: ticket 39 changes the HTTP status rule in
`internal/server/trace.go` (4xx and workflow outcomes no longer errors). This
revision changes only how that file picks the request span's parent, so the
two merge without overlap; whichever lands second rebases onto the other.
Ticket 38 (merged as #36) added `paseo.git.resolve_base` and
`paseo.git.fetch` under `dispatch`; they now sit inside the ticket's root with
the rest of the dispatch.

## Implementation notes

Differences between this design and what shipped in ticket 40:

- **Deferred and discarded spans** are marked by internal attributes
  (`agency.trace.deferred`, `agency.trace.discard`, `agency.trace.prev_error`) that the
  processor reads and never stores, instead of IDs kept in memory, so
  `Discard(span)` needs no recorder.
- **Scoping durable changes.** Rows of `ticket_trace_spans` are written only
  inside a span scope that a store with a recorder opens
  (`Store.spanScope`) in the functions that own a transaction, and are
  published by `Store.commit`. A store without a recorder writes no rows, and a
  helper called outside a scope does nothing.
- **Item events.** `pull_request.item` events are added by `syncItems` for every
  item status change it makes (including `rerun`), and the poll is recorded when
  any was added.
- **Last stage of a ticket.** The stage that ends with the merge into done has
  `end_reason=done`, not `merged`; `merged` is used when the merge moves the
  ticket to another stage.
- **No separate `ticket` ID on the board's root row.** The API's span has no
  ticket ID, so the board shows the root's title only; the CLI shows `#ID`.

Differences between this design and what shipped in ticket 35:

- **Ticket propagation.** `tracing.Start` copies `agency.ticket.id` from the parent
  span's attributes instead of a context value; the processor reads it from
  the span's attributes. Behavior is as described.
- **Span names.** Dispatch cleanup uses `paseo.dispatch.abandon` (children
  `paseo.agent.archive` and `paseo.workspace.archive`) and the reconciler's
  workspace lookup is `paseo.workspace.list`, not a separate `dispatch.abandon`.
- **Not traced yet.** The
  `pull_request.watch.start`, `pull_request.round.*`, `pull_request.merged`
  and `retro.*` children beyond `retro.request`/`retro.submit`, `review.cancel`,
  `handoff.retry` and `ticket.move` spans, and errors of the
  background loops that occur before a row identifies a ticket (those still go
  to `slog`). The poll span's `agency.pull_request.outcome` shows what a poll did
  (`merged`, `round_opened`, a new watch status or `unchanged`).
- **Canceled deliveries.** A handoff, lead notification or approval wake-up that
  is canceled as stale records a span only for the approval wake-up.

## Problem

What Agency did for a ticket, who asked for it, when, how long it took and what
failed, is spread across about 20 tables: `ticket_transitions`,
`transition_attempts`, `ticket_dispatches`, `ticket_agents`,
`agent_handoffs`, `human_approvals`, `approval_notifications`, `reviews` and
their rounds, verdicts, findings and comments, `pull_requests` and their
rounds and items, `ticket_questions`, `ticket_messages`,
`lead_notifications` and `ticket_retros`. Many of these keep only the latest
state. `agent_handoffs.attempts` and `last_error` are overwritten on every
retry. `ticket_dispatches.error` holds one message. A PR watch keeps one
`poll_error`.

A lot is not recorded at all:

- **Paseo calls.** Dispatch, handoff delivery, archive and the reconciler call
  Paseo with no record of which call ran, how long it took or how it failed.
  `reconcileDispatch` drops `runtime.Notify` errors (`_ =`), and
  `UnconfirmedDispatches` errors are ignored.
- **Check timing.** Each check stores a duration inside the attempt's JSON
  result only when the attempt finishes. A check that is running now is
  invisible, and no start time is stored.
- **Delivery attempts.** Each retry of a handoff, approval wake-up or lead
  notification overwrites the previous error. Backoff is computed and
  forgotten.
- **GitHub polls.** Polls exist only as their latest effect on the watch row.
  Only the first error of a poll pass reaches `slog`.
- **API actor.** `slog.Info("authorized API mutation", ...)` logs who changed a
  ticket and whether it failed, but not on the ticket. `human_approvals` does
  not store who accepted a gate.
- **Background loop errors.** The approval, handoff, lead notification and
  PR loops log errors only with `slog` (`notifications.go:95`,
  `handoffs.go:704/716`, `lead_delivery.go:306`,
  `pull_request_observe.go:659/761`).
- **Agent state changes.** `agentstate.Monitor` keeps only the current
  observation in memory.

## Goals and boundaries

- Every operation Agency performs for a ticket is a span with trace ID, span ID,
  parent span ID, name, kind, start and end time, status and message, typed
  attributes, events and links. Spans in progress are stored and shown as
  running.
- The model is the OpenTelemetry span model (W3C IDs, nanosecond times,
  semantic convention attribute names), so a later OTLP exporter maps stored
  rows without changing what is recorded.
- One small Go API (`internal/tracing`) records spans for every caller.
- Recording never fails, blocks or rolls back the traced operation.
- `GET /api/v1/tickets/{id}/trace` and `agency ticket trace ID` show the trace
  to the admin, the project's lead and the ticket's worker.
- Deleting a ticket deletes its trace. Archiving keeps it.
- (Ticket 40) From dispatch on, a ticket's spans form one trace: the ticket,
  its stages, the agent turns in each stage and what each turn did. The
  long-lived ticket, stage and turn spans survive restarts with the same IDs.

Out of scope (the board view is described in
[board-ticket-trace-design.md](board-ticket-trace-design.md); the rest are separate tickets): fetching an
agent's Paseo timeline (tool calls), an OTLP exporter, retention and
pruning, and operations not tied to a ticket (project apply, lead sessions,
retro notices to the lead, which are batched per project). The trace starts
when this change is deployed. Existing tickets get no backfill from the
existing tables.

## Approach

1. **OpenTelemetry Go API and SDK, with a SQLite span processor.** Callers use
   the standard `go.opentelemetry.io/otel/trace` API through a few helpers in
   a new `internal/tracing` package. The SDK `TracerProvider` has one
   `SpanProcessor` of our own. It writes a span when it starts (as running)
   and again when it ends. The processor hands records to a single writer
   goroutine that batches them into a separate SQLite file.
2. **One trace per ticket from dispatch (ticket 40).** Every span belongs to
   exactly one ticket (`ticket_id` column, `agency.ticket.id` attribute). From
   dispatch until the ticket is done or archived, its spans form one trace
   under a `ticket` root span, with a `ticket.stage` span per stage visit and
   an `agent.turn` span per agent turn (see
   [Ticket trace hierarchy](#ticket-trace-hierarchy)). An API request becomes
   a child of the caller's turn or of the current stage. Work queued in a
   durable row (a handoff, an approval wake-up, a lead notification, a
   dispatch) stores the W3C `traceparent` of the span that queued it, and its
   later deliveries continue that trace as children. Operations before
   dispatch, and every operation of a ticket dispatched before this revision,
   still start their own small traces keyed by the ticket.
3. **Durable spans for what lives long (ticket 40).** The root, stage and turn
   spans stay open for minutes to hours and across restarts, which an
   in-process SDK span cannot. They are written through the storage layer:
   their identity and attributes are a row in the main database, changed in
   the same transaction as the ticket state that opens or ends them, and the
   recorder mirrors each change into the trace file after the commit.
4. **Read API and CLI.** A flat, paged list of spans with parent IDs, ordered
   by start time. The CLI builds the tree and can filter by time and errors.

### Alternatives considered

- **One trace per operation (ticket 35's design, replaced by ticket 40).**
  Short traces suit backends, and grouping by the indexed `agency.ticket.id`
  gives "everything for this ticket". But the trace reads as a flat list of
  roots: which agent did what in which stage has to be pieced together from
  attributes and timestamps, and agent state changes and polls are hundreds of
  unrelated roots. Ticket 35 rejected a ticket root because it assumed tickets
  lasting days and a PR stage adding about 1,440 polls a day. Tickets usually
  finish within ten minutes to a few hours, and routine polls are no longer
  recorded, so a ticket's trace stays at a few hundred spans. Jaeger and
  Tempo show such a trace as incomplete until its root ends, which the admin
  accepted.
- **Long-lived spans as SDK spans with stored IDs.** A custom `IDGenerator`
  could recreate a span with a known ID after a restart, but an SDK span
  that started in another process cannot be ended in this one: its start
  time and attributes are gone, and `OnEnd` would write a new span. Writing
  the few long-lived spans directly through the storage layer keeps them
  exact across restarts, and their children are ordinary SDK spans with a
  remote parent, which the SDK supports.
- **Span context in columns on `tickets`.** Three span ID columns (root,
  stage, turn) are enough to parent new spans, but they keep no history: a
  span ended just before a crash, whose end record was still queued, could
  not be ended after the restart with its real end time. A small table with
  one row per durable span keeps start, end and attributes, so the startup
  repair rewrites exactly what happened.
- **A turn per `ticket_agents` row.** A row exists while one session holds the
  ticket, but the same session keeps its row across a stage change (no handoff
  when both stages name the same agent), and a turn per stage is what the
  hierarchy needs. Turns are their own rows.
- **Agent state as child spans of the turn.** Zero-length child spans would
  draw as dots, not segments, and would add 50–300 spans per ticket. Events
  on the turn cost no rows, keep their order and time, and a time-axis view
  draws each state from its event to the next.
- **The trace file for durable span state.** It is written asynchronously and
  may drop records, so it cannot be the source of truth for which spans are
  open; the main database already serializes every state change that opens
  or ends one.
- **One trace per operation with span links instead of parent/child for
  queued work.** OpenTelemetry's messaging conventions allow either. Links
  would split a transition from the handoff deliveries it caused into separate
  trees, which hurts the one thing users read the trace for: following cause
  and effect. Deliveries are short and follow their cause within minutes, so
  keeping them in the producer's trace does not create long traces. Links are
  still modelled and used where an operation joins another one (see
  [Links](#links)).
- **Own span types without the SDK.** A custom tracer would be about 300
  lines: IDs, context propagation, span state, a mutex. The SDK already gives
  all of it in standard form, and these types fit SQLite cleanly.
  `SpanProcessor.OnStart` receives the span with its name, IDs, parent, kind,
  start time and initial attributes, so running spans can be stored.
  `OnEnd` receives everything else. An exporter later becomes a second
  processor (`sdktrace.WithBatcher(otlptrace...)`), and stored rows convert
  to `sdktrace.ReadOnlySpan` with `tracetest.SpanStub` for a backfill. The
  cost is three direct dependencies: `go.opentelemetry.io/otel`, `otel/trace`
  and `otel/sdk`. The first two are already indirect dependencies at v1.44.0,
  and the SDK is pinned to the same version.
- **The existing database with a schema migration.** It would make deleting
  a ticket's trace part of the delete transaction. But `tickets.Open` uses
  one connection (`SetMaxOpenConns(1)`) and every ticket write serializes on
  it. Span batches on that connection would queue behind, and in front of,
  ticket transactions. A second connection would compete for SQLite's single
  write lock and make ticket writes wait in `busy_timeout`. Span volume (about
  1,440 rows a day per open PR) would also dominate the main database's size
  and backups, and a broken trace table could not be isolated from ticket
  data. A separate file has its own write lock and its own failure domain.
  The cost is a non-transactional delete, handled below.
- **Writing spans synchronously in the caller's transaction.** This is
  rejected by the requirement that tracing never slows down, blocks or rolls
  back ticket writes.
- **A tree-shaped API response.** It needs a recursive schema (awkward in
  generated clients). It cannot be paged, and it cannot represent a page or a
  `since` window that contains a child without its parent. A flat list with
  `parent_span_id` matches OTLP and the storage, and clients build the tree.
- **An event log table instead of spans.** One row per thing that happened is
  simpler to write. But durations, nesting and running operations would have
  to be reconstructed by pairing events, and it would not map to OTLP.

## Span model

A stored span has these fields:

| Field | Type | Notes |
| --- | --- | --- |
| `trace_id` | 16 bytes, 32 lowercase hex | W3C trace ID, random (SDK default ID generator). |
| `span_id` | 8 bytes, 16 lowercase hex | W3C span ID, random. |
| `parent_span_id` | 16 hex or empty | Empty for a trace's root span. |
| `ticket_id` | integer | The ticket the span belongs to. Exported as `agency.ticket.id`. |
| `name` | text | Low-cardinality operation name, `area.operation` (see [Traced operations](#traced-operations)). HTTP server spans use `{method} {route}`. |
| `kind` | `internal`, `server`, `client`, `producer`, `consumer` | OTel `SpanKind`. |
| `start_time`, `end_time` | integer Unix nanoseconds | `end_time` is NULL while the span is running. |
| `status` | `unset`, `ok`, `error` | `ok` once Agency ends a span that succeeded. `unset` only while running, or for spans ended without a verdict. |
| `status_message` | text | The error message for `error`, at most 4 KiB. |
| `attributes` | typed key-values | `string`, `int` (int64), `double`, `bool` and arrays of each. |
| `events` | list of name, time, attributes | Point-in-time facts inside a span, for example `checks.reused`. |
| `links` | list of trace ID, span ID, attributes | See [Links](#links). |

Status rules:

- A span ends with `ok` when its operation succeeded. It ends with `error`
  and the error message only when Agency or something it depends on failed: a
  failing check, a failed verification attempt, a 5xx answer, a failed Paseo
  call, delivery or GitHub request. Agency is the application here, so it sets
  `ok` itself, as the OTel specification allows for applications.
- HTTP server spans follow the HTTP semantic conventions: 5xx answers end with
  `error` and `error.type` set to the status code; 4xx answers leave the
  status unset, set no `error.type` and keep `http.response.status_code`. The
  response message is recorded as `agency.response.message`, so the reason stays
  visible. This covers 400, 403 and 404 too: they are the caller's problem,
  not a failure of Agency. A transition answers 422 while it waits for review, a
  human or a pull request and 409 when it is refused (for example while Agency is
  delivering a message to the agent); these are routine outcomes of the
  workflow, not failures.
- `ticket.transition` records its outcome in `agency.transition.outcome`:
  `passed`, `waiting_for_review`, `waiting_for_human`,
  `waiting_for_pull_request`, `refused` or `failed`. Waiting ends `ok`, a
  refusal (an error the API maps to 4xx) ends with the status unset and
  `agency.response.message`, and `failed` ends `error`.
- A span for any other outcome that is not a failure (a delivery skipped
  because the handoff became stale) ends `ok`, with the outcome in an
  attribute.
- Other request-driven domain spans (`ticket.edit`, `message.send`,
  `question.*`, `review.*`, ...) still end `error` when the store refuses with
  a 4xx error; only transitions use the refusal rule so far.

### Attribute conventions

Where OpenTelemetry has a semantic convention, Agency uses it:

| Attribute | Used on |
| --- | --- |
| `http.request.method`, `http.route`, `url.path`, `http.response.status_code` | API request spans. |
| `process.command_line`, `process.working_directory`, `process.exit.code` | Check spans. |
| `server.address` | Paseo client spans (the configured daemon endpoint), GitHub poll spans (`api.github.com`). |
| `graphql.operation.type` | GitHub poll spans (`query`). |
| `error.type` | Every span with status `error`: a short, low-cardinality class such as `timeout`, `canceled`, `conflict`, `not_found`, `forbidden`, `rate_limited`, `paseo_unavailable`, `exit_code`, the HTTP status code for API spans, or `_OTHER`. |

Agency-specific attributes use the `agency.` prefix:

| Attribute | Type | Meaning |
| --- | --- | --- |
| `agency.ticket.id` | int | The ticket (stored in its own column; see the OTLP mapping). |
| `agency.project`, `agency.workflow`, `agency.stage` | string | Ticket context where relevant; `agency.stage` is the stage when the operation ran. |
| `agency.actor`, `agency.actor.role` | string | Authenticated subject and role (`admin`, `project_lead`, `project_agent`) of an API request. |
| `agency.operation` | string | OpenAPI operation ID of an API request, for example `transitionTicket`. |
| `agency.agent.name` | string | Named agent from the project (`developer`, `reviewer`). |
| `agency.paseo.host.id`, `agency.paseo.workspace.id`, `agency.paseo.agent.id` | string | Paseo identity of the agent session or workspace an operation used. Set on every span that acts on an agent session or workspace. |
| `agency.dispatch.id`, `agency.attempt.id`, `agency.handoff.id`, `agency.approval.id`, `agency.review.id`, `agency.pull_request.id`, `agency.question.number`, `agency.message.number`, `agency.retro.number`, `agency.attachment.id` | string or int | IDs of Agency records, so a span refers to the record instead of copying it. |
| `agency.transition.from`, `agency.transition.to` | string | Stages of a transition. |
| `agency.check.name`, `agency.check.index`, `agency.check.status`, `agency.check.timeout_ms` | string, int | Check identity in the attempt's definition, its result status (`passed`, `failed`, `timed_out`, `canceled`, `error`) and effective timeout. |
| `agency.delivery.attempt`, `agency.delivery.outcome`, `agency.delivery.next_attempt_at`, `agency.delivery.backoff_ms` | int, string | Delivery attempt number (the row's `attempts` after the lease), outcome (`sent`, `retry`, `failed`, `canceled`) and when it is retried. |
| `agency.handoff.purpose`, `agency.handoff.from`, `agency.handoff.to` | string | The handoff's purpose and agent names. |
| `agency.review.round`, `agency.review.verdict`, `agency.review.plan`, `agency.finding.number`, `agency.finding.severity`, `agency.finding.action`, `agency.finding.decision` | | Review details; never finding bodies. |
| `agency.pull_request.repository`, `agency.pull_request.number`, `agency.pull_request.round`, `agency.pull_request.outcome`, `agency.pull_request.poll_failures`, `agency.pull_request.next_poll_at` | | PR watch details. |
| `agency.github.requests`, `agency.github.batch_size`, `agency.github.rate_limit.remaining`, `agency.github.rate_limit.cost`, `agency.github.rate_limit.reset` | int, string | Cost of a poll: `gh` invocations serving this PR's batch, PRs per batch, rate limit after the batch. |
| `agency.agent.state`, `agency.agent.previous_state`, `agency.agent.permissions_pending`, `agency.agent.state_detail` | string, bool | Observed agent state change. |
| `agency.interrupted` | bool | Set when Agency closed a span left running by a stopped process. |
| `agency.ticket.title`, `agency.ticket.end_reason` | string | (Ticket 40) On the `ticket` root: the title when the root opened, and why it ended (`done`, `archived`). |
| `agency.stage.agent`, `agency.stage.end_reason` | string | (Ticket 40) On a `ticket.stage` span: the agent the stage assigns, and why the visit ended (`transition`, `merged`, `done`, `archived`). With `transition` and `merged`, `agency.transition.to` names the next stage. |
| `agency.turn.start_reason`, `agency.turn.end_reason` | string | (Ticket 40) On an `agent.turn` span: what started it (`dispatch`, `claim`, `handoff`, `stage`) and what ended it (`handed_on`, `replaced`, `stage_ended`, `done`, `archived`). A turn started by a handoff also has `agency.handoff.id` and `agency.handoff.purpose`. |
| `agency.pull_request.item.kind`, `agency.pull_request.item.label`, `agency.pull_request.item.status`, `agency.pull_request.conditions`, `agency.pull_request.items` | string, string array | (Ticket 40) On `pull_request.poll` events and spans: a PR item that opened, reopened or was resolved (`check`, `thread`, `comment`; its label such as `K1`; `open`, `answered`, `resolved`), and the conditions and item labels of an opened round. Never comment bodies. |

Never recorded: tokens, signing material, message, question, answer, retro
and finding bodies, prompts, check output, attachment content. A check span
refers to its verification record (the attempt ID is on the parent
`transition.attempt` span; the check carries `agency.check.index`)
instead of copying output; `agency ticket verification list` shows that output.

### Links

The model and the API carry links. This change records one kind:

- A transition request that attaches to a verification already running for
  the same agent and session (`attachAttempt`) does not start a new attempt.
  Its `ticket.transition` span links to the running attempt's
  `transition.attempt` span. The `attempt` struct keeps the attempt span's
  `SpanContext` for this, with the link attribute
  `agency.link.reason=attached_to_attempt`.

- (Ticket 40) An `agent.turn` span links to the span that started it, with
  `agency.link.reason=started_by`: the `handoff.deliver` attempt that made the
  agent the ticket's agent, the `ticket.claim` of a dispatch or claim, or the
  `ticket.transition` or `transition.attempt` that moved the ticket into a
  stage the same agent continues in. The delivery sits in the subtree of the
  operation that queued it, usually in the previous turn or stage, so the
  link is how a reader gets from the new turn back to its cause.

Other queued work continues its producer's trace as a child, so it needs no
link. A future exporter maps links unchanged. Ticket 35's
`agency.link.reason=retry` link from an eleventh delivery attempt's own trace is
gone (see [Queued work and delivery retries](#queued-work-and-delivery-retries)).

## Ticket trace hierarchy

(Ticket 40; this replaces ticket 35's "Ticket-to-trace mapping", one trace per
operation.)

From dispatch on, a ticket has one trace. Its spans form this tree:

```text
ticket                      root: dispatch → done or archive
└─ ticket.stage             one per stage visit
   ├─ agent.turn            one per agent turn in the visit
   │  └─ operations of the agent: its requests, polls and reminders for it
   └─ operations of the admin and the lead, and of agents without a turn
```

The `ticket`, `ticket.stage` and `agent.turn` spans are durable spans (see
[Durable spans](#durable-spans)): they stay open for minutes to hours, survive
restarts with the same IDs and are ended by whatever ends them, possibly in a
later process. Everything below them is an ordinary SDK span, as before.

### Ticket root

- **Name** `ticket`, kind `internal`, attributes `agency.ticket.title` (the
  title when the root opens), `agency.project`, `agency.workflow`, and the ticket ID
  in its column. It ends `ok` with `agency.ticket.end_reason`.
- **Opens** when the ticket is first dispatched or claimed from the backlog:
  before the request span of `launchDispatch`, `beginDispatch`, `claimTicket`
  or `transitionTicket` on a ticket that is in `backlog`, not archived, has a
  project and has no root yet. The request middleware calls
  `Store.OpenTicketTrace(ctx, id, arrival)` (one small transaction that
  inserts the root and its first `ticket.stage backlog` span), then starts the
  request span under that stage. The dispatch claim then ends the backlog stage
  (`end=dispatched`) and opens the first working stage. The root's start time is the request's
  arrival, so it covers its first child.
  - A request that then fails (an invalid dispatch, a refused claim) leaves the
    root and its backlog stage open. The next dispatch continues under them,
    and archiving ends them. This costs one durable pair for a ticket whose
    dispatch never succeeds, which is cheaper than undoing it.
  - `transitionTicket` is included so that an admin who moves an undispatched
    ticket out of the backlog by hand also gets the hierarchy (without turns,
    because no agent holds the ticket).
  - Code that changes tickets without a request (the dispatch reconciler,
    tests that call the store) relies on the root opened by the request that
    began the dispatch. A ticket whose root could not be opened (tracing
    disabled at the time, a failed statement) keeps ticket 35's per-operation
    traces for its whole life; nothing else opens a root later.
- **Ends** in the transaction that moves the ticket into a terminal stage
  (`agency.ticket.end_reason=done`), or in the archive transaction of a ticket
  whose root is still open (`archived`). Its open stage and turn end with it.
- **After the root ends** (a done ticket's retro submissions, its archive,
  late deliveries), new operations become children of the ended root. A child
  that starts after its parent ended is valid OpenTelemetry, as for any
  asynchronous work. A stage change after the root ended (an admin moving a
  done ticket elsewhere, if a workflow allows it) opens no new stage span.

### Stage spans

- **Name** `ticket.stage`, attributes `agency.stage` and `agency.stage.agent` (the
  agent the stage assigns, if any). It ends `ok` with `agency.stage.end_reason`
  and, for a move, `agency.transition.to`.
- **Opens** with the root (the `backlog` visit of a dispatched ticket), and in
  every transaction that changes the ticket's stage to a non-terminal stage:
  - the dispatch claim (`Claim` with the dispatch's reservation), which moves a
    backlog ticket into the workflow's first stage: the backlog span ends with
    `agency.stage.end_reason=dispatched` and `agency.transition.to=<first stage>`,
    the first stage opens, and the dispatch turn starts under it. The move
    runs no checks, gates or review (the `backlog → first` edge has no
    verification) and queues no handoff, because the dispatched agent is the
    first stage's agent;
  - a direct transition (`transitionTicket` without verification,
    `workflows.go`);
  - a verified transition when its attempt passes (`runVerification`'s finish
    transaction, `verification.go`);
  - the move after a merge (`moveTicket`, `pull_request_observe.go`).
  Re-entering a stage visited before (`review → implement`) opens a new span:
  each visit is its own span.
- **Ends** in the same transaction, before the new one opens:
  `end_reason=transition` (a request or a passed attempt), `merged` (moved by
  the pull request), `done` (the next stage is terminal: no span opens for it,
  and the root ends) or `archived`.
- A stage visit's span is the parent of the admin's and the lead's operations
  on the ticket while it lasts (see [Parenting](#parenting-of-operations)).

### Agent turns

A turn is one period in which one agent session holds the ticket's work in one
stage visit. Turns of one ticket never overlap: at most one is open.

- **Name** `agent.turn`, attributes `agency.agent.name`, `agency.paseo.host.id`,
  `agency.paseo.workspace.id`, `agency.paseo.agent.id` (ticket 37 attaches the
  agent's Paseo timeline under the turn by these), `agency.stage`,
  `agency.turn.start_reason`, and `agency.handoff.id` and `agency.handoff.purpose` when
  a handoff started it. It ends `ok` with `agency.turn.end_reason`. It links to
  the span that started it (see [Links](#links)).
- Its parent is the stage span that was open when it started.

**A turn starts** when Agency hands the ticket's work to an agent:

| Start reason | When | Where |
| --- | --- | --- |
| `dispatch` | The dispatched agent becomes the ticket's agent: the `ticket.claim` with the dispatch's reservation succeeds (the dispatch request, or the reconciler adopting the agent). | `Claim` transaction. |
| `claim` | Another session claims the ticket through `claimTicket` (including an explicit `handoff: true` replacement). | `Claim` transaction. |
| `handoff` | A stage, review (`review_request`, `review_response`, `review_result`) or pull-request (`pull_request`, `pull_request_open`) handoff is delivered and its recipient holds the ticket, unless that same session already has the open turn of the current stage visit. | `executeHandoff`, in the transaction that records the recipient as the ticket's agent (or confirms it), before Paseo is told. |
| `stage` | The ticket moves to a non-terminal stage and its current agent keeps it, because no stage handoff is queued (the new stage names the same agent, or no agent). | The stage-change transaction, after the new stage span opens. |
| `wakeup` | Agency tells the ticket's current agent to act again and it has no open turn, because it handed the work to a human or its turn ended. `agency.turn.wake_reason` says why (below). Not started while a turn is open (the wake-up is then a `turn.wake` event), while another agent's turn or an escalated review's wait is open, or while a stage or review handoff is pending for the ticket. | `executeHandoff` for answers, messages and pull-request wake-ups; the transaction that marks an approval wake-up `sending`. A retried delivery finds the turn open. |

A turn's start time is Agency's assignment, not Paseo's confirmation. A handoff
delivery that fails after its recipient was recorded is retried; the retry
finds the turn already open and starts nothing.

**A turn ends** at the first of:

| End reason | When |
| --- | --- |
| `handed_on` | A handoff away from the turn's agent is queued: its transition's attempt queues a `review_request`, its review submission or the admin's decision that closes an escalation queues `review_result` or `review_response`, or a no-op transition re-queues the stage handoff to the stage's assigned agent. Ended in the transaction that queues the handoff (`queueHandoff`, `queueReviewHandoff`, when the recipient differs from the sender). A project apply that hands a reviewer's ticket back to the stage agent ends the reviewer's turn the same way. A stage handoff queued by a stage change finds the turn already ended (`stage_ended`, below). |
| `waiting_for_pull_request`, `waiting_for_human`, `waiting_for_review_decision` | The agent that holds the open turn hands the work to a human and its request gets a waiting outcome: `waiting_for_pull_request` when the PR watch starts, a round is submitted, or a request is answered "PR closed", "no round open" or "escalated" (the PR waits for human review and merge); `waiting_for_human` when its transition stops at a pending human approval gate; `waiting_for_review_decision` when the reviewer's submission escalates to an admin. Ended in the transaction that records the outcome, so a failed attempt keeps the turn. A waiting outcome requested by an admin or by an agent that does not hold the open turn ends no turn. `waiting_for_review` (the reviewer is working) is not a human wait. |
| `replaced` | Another session's turn starts without a handoff from this one (a claim replacement). |
| `stage_ended` | The stage visit ends. The stage-change transaction ends the turn before it ends the stage, and before `queueHandoff` runs, so a transition that changes the stage always ends the turn with `stage_ended`. |
| `done`, `archived` | The root ends. |

Wake-ups while the turn is open are not turns. These add a `turn.wake` event
(attributes `agency.handoff.purpose`, `agency.handoff.id` or `agency.approval.id`) to the
open turn when their delivery is sent to its agent:

- answers and messages (`question`, `message` handoffs);
- approval wake-ups (`approval.notify`) after a human gate;
- pull-request rounds and the reminder to open the PR (`pull_request`,
  `pull_request_open` handoffs).

Once a turn ended at a human hand-off, the same wake-ups start a new turn
(`start=wakeup`), because the agent was idle and the ticket waited for a person.
(Ticket 40 treated same-agent wake-ups as part of the current turn; that holds
only while the turn is open.) `agency.turn.wake_reason` is:

| Wake reason | Source |
| --- | --- |
| `pull_request_check_failed` | A round whose items include a failed check. |
| `pull_request_comment` | A round for a comment, review or review thread. |
| `pull_request_conflict`, `pull_request_behind` | A round for the branch's conflict or staleness condition. |
| `pull_request_head_moved` | A round because someone else pushed to the PR branch. |
| `pull_request_resumed` | An admin granted a round to an escalated PR or asked for a new PR after a closed one. |
| `pull_request_open` | The reminder to open the pull request. |
| `message`, `answer` | A message or an answer to the agent's question. |
| `approval` | A human gate was accepted (`approval.notify`). |

The turn starts in the transaction that records the delivery, so the wait ends
and the turn begins together, and a retried delivery finds the turn open.

Their delivery spans stay where they are: children of the span that queued
them.

Retro requests go to released sessions after the ticket is done. They start no
turn and add no event; their deliveries are children of `retro.request`.

How the review loop and a pull request read with these rules:

```text
ticket.stage implement
├─ agent.turn developer   start=handoff(stage)          end=handed_on      transition → checks → review_request queued
├─ agent.turn reviewer    start=handoff(review_request) end=handed_on      findings, submit → review_response queued
├─ agent.turn developer   start=handoff(review_response) end=handed_on     fixes, transition → review_request queued
├─ agent.turn reviewer    start=handoff(review_request) end=handed_on      submit approved → review_result queued
└─ agent.turn developer   start=handoff(review_result)  end=stage_ended    transition, checks reused, stage moves
ticket.stage pull-request
├─ agent.turn developer   start=stage                   end=waiting_for_pull_request   opens the PR, yields
├─ ticket.wait            waiting_for=pull_request      end=wakeup                     CI fails
├─ agent.turn developer   start=wakeup(pull_request_check_failed) end=waiting_for_pull_request   fixes, submits the round
└─ ticket.wait            waiting_for=pull_request      end=done                       the merge ends stage and wait
```

An escalated review ends the reviewer's turn with `waiting_for_review_decision`
and opens a `ticket.wait review_decision` under the stage, which ends with
`end=decided` when the last escalated finding is decided. The decision that
closes the escalation queues the handoff to the stage agent, which starts its
turn as before. A message or answer to the stage agent during that wait starts
no turn: the ticket waits for the admin, not for the agent.

### Wait spans

A `ticket.wait` span shows the ticket waiting for a person.

- **Name** `ticket.wait`, kind `internal`, durable (a row in
  `ticket_trace_spans` with kind `wait`; the kind column has no constraint, so
  no migration), child of the open `ticket.stage`. Attributes: `agency.stage`,
  `agency.wait.for` (`pull_request`, `approval` or `review_decision`) and what it
  waits for: `agency.wait.pull_request` (the PR number), `agency.wait.gates` (the
  pending gate names) or `agency.wait.review_id`. It ends `ok` with
  `agency.wait.end_reason`.
- **Opens** in the same transaction that ends the turn at a human hand-off
  (the three waiting end reasons above), also when the request came from an
  admin or an agent without the open turn. At most one is open: a waiting
  outcome while one is open (an agent asking again with no round to submit)
  opens nothing.
- **Ends** at the first of: a turn starting (`wakeup`), the gate being accepted
  (`approved`), the last escalated finding being decided (`decided`), the stage
  ending (the stage's end reason: `merged`, `transition`, `done`) or the ticket
  being archived (`archived`). A PR closed without a merge keeps the wait
  running until an admin moves the ticket on, archives it, or the PR is reopened
  and Agency wakes the agent.
- **Restarts.** The wait and the turns are rows in the main database and every
  change reads them, so a wait opened before a restart is still open afterwards
  and ends like any other; the trace file is repaired from the rows
  (`repairTraceSpans`) as for turns.
- **Parenting.** An agent's request is a child of its open turn, else of the
  open wait, else of the stage. Pull request polls and reminders run while the
  ticket waits and hang under the open wait.

### Agent state on turns

Observed agent state changes become `agent.state` events on the open turn of
the observed session (see [Agent state](#agent-state) under Traced
operations). An observation of a session that has no open turn on a ticket with
a root is not recorded: the monitor observes only current ticket agents, and
the gap is the moment between a handoff and the next turn. Tickets without a
root keep ticket 35's `agent.state` root spans.

### Parenting of operations

The request middleware asks the store for the parent of each recorded request
(`Store.TraceParent`, one indexed read of the ticket's durable span rows) and
starts the request span with `Recorder.Continue` under it:

| Caller | Parent |
| --- | --- |
| A ticket agent (`project_agent` token) | Its open turn: the open turn of the ticket whose `agency.agent.name` and auth session match the token's agent name and session. |
| A ticket agent without a matching open turn (a released retro session, a session that already handed on, a reviewer token used after its turn) | The open wait while the ticket waits for a human, else the open stage span. |
| The admin or the project lead (messages, answers, gate approvals, review decisions, edits, archive, dispatch) | The open wait while the ticket waits for a human, else the open stage span. A gate approval or an answer does not belong to the agent's turn: the agent did not make it, and the wake-up it causes starts a `wakeup` turn, or shows on an open turn as a `turn.wake` event. |
| Anyone, when no stage span is open (the root ended) | The root. |
| Anyone, when the ticket has no root (before dispatch, or dispatched before this revision) | None: the request starts its own trace, as in ticket 35. |

Background operations that ticket 35 started as roots use the same lookup with
the agent they act for:

| Operation | Parent |
| --- | --- |
| `pull_request.poll` (recorded polls only, see [Pull-request stage](#pull-request-stage)) | The open turn if its agent is the watch's stage agent, else the open wait, else the open stage, else the root, else its own trace. |
| `pull_request.remind` | The same, for the stage agent it reminds. |
| `agent.state` | An event on the session's open turn (above), not a span. |
| `dispatch.reconcile` | Unchanged: it continues the `dispatch` span stored on the dispatch row, which is now inside the root. |

Every child created inside an operation keeps following its parent, as
before: a transition, its attempt and its checks sit under the agent's turn;
a reviewer's findings and submission under the reviewer's turn.

The parent is chosen when the request starts. A request that ends its own turn
or stage (a transition) stays under the turn it was made in, and the attempt it
starts stays under it even when the attempt passes minutes later and opens the
next stage.

### Before dispatch and old tickets

- Operations on a ticket without a root (create, edit, attachment upload on a
  backlog ticket) keep their own small traces keyed by the ticket, as in
  ticket 35. Readers show them as earlier roots next to the ticket root.
- Tickets dispatched before this revision never get a root: they are past the
  backlog, and nothing opens a root later. Their operations keep starting
  their own traces until they are done. Readers handle both shapes, because
  both are a flat list of spans with parent IDs. There is no backfill.

### Queued work and delivery retries

Work queued in a durable row continues the trace of the span that queued it,
unchanged from ticket 35. Because that span is now inside the ticket's trace,
so is the work:

```text
agent.turn developer
└─ POST /api/v1/tickets/35/transitions        (server)
   └─ ticket.transition                        implement → review
      └─ transition.attempt                    attempt 6NH2…  (outlives the request)
         ├─ git.snapshot
         ├─ transition.check  test             exit 0
         └─ review.plan       open
            └─ handoff.queue  → reviewer       (producer; context stored on agent_handoffs.trace_parent)
               ├─ handoff.deliver attempt 1    error: Paseo is unavailable   (consumer, minutes later)
               └─ handoff.deliver attempt 2    sent
                  ├─ paseo.agent.create
                  └─ paseo.agent.message
agent.turn reviewer                            link started_by → handoff.deliver attempt 2
```

The queued row stores the producer span's context as a W3C `traceparent`
string (`00-<trace>-<span>-01`). The consumer reads it with the row. Its span
becomes a child of the producer span through
`trace.ContextWithRemoteSpanContext`. That is the pattern OpenTelemetry's
messaging conventions describe for single-message processing. A child that
starts after its parent ended is valid OTel and common for asynchronous work.

Ticket 35 started the eleventh and later attempts of a delivery as their own
traces, so that work retrying forever (questions, messages and approval
wake-ups retry with backoff capped at 64 s) did not grow one trace forever.
With one trace per ticket, separate roots would break the hierarchy, so the
rule is now:

- **Attempts 1 to 10** are recorded, as before.
- **Attempt 11 and later** are deferred spans (see
  [Deferred spans](#deferred-spans)) in the producer's subtree. Each is
  recorded only when it differs from the previous attempt: its outcome is not
  `retry`, or its error message differs from the row's `last_error` before the
  attempt. An attempt that repeats the previous failure is discarded. Each
  recorded attempt keeps `agency.delivery.attempt`, so a jump from attempt 11 to
  attempt 48 shows how many identical failures were left out.

The rule depends only on the row (`attempts`, `last_error`), so it holds across
restarts. A delivery failing the same way for an hour adds one span instead of
about fifty.

## Recording API

A new package `internal/tracing` holds the API, the processor and the
storage. It depends only on the OTel packages and the SQLite driver.
`tickets`, `server`, `agentruntime`, `agentstate` and `github` call it.

```go
package tracing

// Recorder owns the trace database, its writer and the TracerProvider that
// feeds it. A nil or disabled Recorder records nothing.
type Recorder struct { /* provider, writer, db, open error */ }

// Open opens (creating or migrating) the trace database and starts the writer.
// It marks spans left running by a previous process as interrupted.
func Open(path string) (*Recorder, error)

// Disabled returns a Recorder that records nothing and whose reads fail with
// ErrUnavailable wrapping reason. serve uses it when Open fails.
func Disabled(reason error) *Recorder

// Close ends the provider (flushing queued records) and closes the database.
func (r *Recorder) Close(ctx context.Context) error

// Root starts a new trace for a ticket. Children started from the returned
// context inherit the ticket.
func (r *Recorder) Root(ctx context.Context, ticketID int64, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span)

// Continue starts a span as a child of a stored traceparent, or a new root
// when parent is empty or invalid.
func (r *Recorder) Continue(ctx context.Context, ticketID int64, parent, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span)

// Start starts a child of the span in ctx, using that span's provider. With no
// recording span in ctx it returns a non-recording span: nothing is stored.
func Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span)

// Traceparent is the W3C traceparent of the span in ctx, for storing on a
// queued row; empty when ctx has no recording span.
func Traceparent(ctx context.Context) string

// SetTicket assigns the ticket to the span in ctx after it started; used by
// ticket creation, whose ID is known only after the insert.
func SetTicket(ctx context.Context, ticketID int64)

// End ends span with status ok, or error with err's message and error.type.
func End(span trace.Span, err error, opts ...trace.SpanEndOption)

// Spans reads a ticket's spans in start order (see the API section).
func (r *Recorder) Spans(ctx context.Context, ticketID int64, q Query) (Page, error)

// Flush waits until every record queued before the call is written, or ctx ends.
func (r *Recorder) Flush(ctx context.Context) error

// DeleteTicket removes a ticket's spans and drops later spans for it.
func (r *Recorder) DeleteTicket(ticketID int64)

// KeepTickets deletes spans of tickets that no longer exist.
func (r *Recorder) KeepTickets(ctx context.Context, exists func(ids []int64) (map[int64]bool, error)) error
```

There are also attribute key helpers (`tracing.Ticket(id)`, `tracing.Actor(...)`,
`tracing.PaseoAgent(host, workspace, agent)` and so on) so names are defined
once. `End` derives `error.type` from `context.DeadlineExceeded` (`timeout`),
`context.Canceled` (`canceled`) and a `tracing.ErrorType(err, class)` wrapper
that callers use where they know the class. Otherwise it uses `_OTHER`.

How the pieces fit:

- **TracerProvider.** One per Recorder, never the global provider, so parallel
  tests with several stores stay independent. Options:
  - `AlwaysSample`;
  - resource `service.name=agency`;
  - span limits: 128 attributes, 128 events, 4096 characters per attribute
    value;
  - one processor, the SQLite processor.

  `Start` uses `trace.SpanFromContext(ctx).TracerProvider()`, the OTel idiom
  for libraries. Code without a Recorder (for example `agentruntime`) records
  children whenever its caller passed a recording span, and records nothing
  otherwise.
- **Ticket propagation.** `Root` and `Continue` put the ticket ID in the
  context. `OnStart(parent ctx, span)` reads it from the context. When the
  context has no ticket, it reads the span's initial `agency.ticket.id`
  attribute. A span without a ticket at start is not written at start.
  `OnEnd` writes it if it has an `agency.ticket.id` attribute by then (set
  through `SetTicket` or by the request middleware from the created ticket),
  and drops it otherwise. Only `POST /api/v1/tickets` and `ticket.create`
  start without a ticket.
- **Processor.** `OnStart` enqueues a `start` record and `OnEnd` enqueues an
  `end` record. Both are non-blocking sends on a buffered channel of 16,384
  records. If the channel is full, the record is dropped and a counter
  increases. The writer logs `trace records dropped` with the count at most
  once a minute. `ForceFlush` and `Shutdown` send a barrier.
- **Writer.** One goroutine. It blocks for the first record, then takes
  whatever else is queued, up to 512 records. It writes them in one
  transaction and repeats, so batches grow with load and latency stays low
  when idle. A `start` is an `INSERT ... ON CONFLICT DO NOTHING`. An `end` is
  an `INSERT ... ON CONFLICT(trace_id, span_id) DO UPDATE` of every field, so
  a lost `start` still yields a complete row. A failed batch is logged
  (`record ticket trace`, rate-limited like drops) and discarded. The writer
  recovers from panics in its own code. Nothing it does is visible to
  callers.
- **Never failing the caller.** No function in the API returns an error to a
  traced operation. `Start`, `End`, `SetTicket` and `Traceparent` only touch
  memory. A disabled or broken Recorder behaves like the OTel no-op tracer.
  The `traceparent` written into queued rows is a plain string in the
  caller's own transaction, so it cannot fail independently.

The `Store` gets the Recorder with `store.SetTrace(rec)`, like
`SetAgentObserver`. `SetTrace` also runs `KeepTickets` against `tickets`.
The server handler gets it with `server.WithTrace(rec)`. `tickets.Open` does
not change, so existing tests keep working without tracing.

### Durable spans

(Ticket 40.) The `ticket`, `ticket.stage` and `agent.turn` spans are not SDK
spans. An SDK span lives in one process: after a restart its start time and
attributes are gone, and nothing could end it. These spans are values written
through the storage layer, with the same model as every other span, so the
recording API stays one package and the reader sees one kind of row:

```go
package tracing

// DurableSpan is a long-lived span whose identity the caller keeps in its own
// database, so that another process can end it. The fields are those of Span.
type DurableSpan struct {
	TraceID, SpanID, ParentSpanID string
	TicketID                      int64
	Name                          string
	StartTime                     int64  // Unix ns
	EndTime                       *int64 // nil while open
	Status, StatusMessage         string
	Attributes                    []Attr
	Links                         []Link
}

// NewTicketTrace returns the root of a new trace for a ticket, with random IDs.
func NewTicketTrace(ticketID int64, name string, start time.Time, kv ...attribute.KeyValue) DurableSpan

// Child returns a durable child of d with a new random span ID.
func (d DurableSpan) Child(name string, start time.Time, kv ...attribute.KeyValue) DurableSpan

// Traceparent is d's W3C traceparent, for Continue and for queued rows.
func (d DurableSpan) Traceparent() string

// Publish writes the current state of durable spans to the trace: running
// ones as started (an insert that keeps an existing row), ended ones as ended
// (an upsert of everything but the events). It never blocks or fails.
func (r *Recorder) Publish(spans ...DurableSpan)

// AddEvent appends an event to a durable span. It is dropped when the span
// ended before the event's time or already holds 512 events.
func (r *Recorder) AddEvent(ticketID int64, traceID, spanID string, ev Event)

// SpanRef identifies a stored span.
type SpanRef struct {
	TicketID        int64
	TraceID, SpanID string
}

// RunningDurable lists the durable spans the trace file still shows as running.
func (r *Recorder) RunningDurable(ctx context.Context) ([]SpanRef, error)

// Interrupt ends running durable spans that no longer exist in the caller's
// database, as interrupted.
func (r *Recorder) Interrupt(refs ...SpanRef)
```

- **Children** of a durable span are ordinary SDK spans:
  `Continue(ctx, ticketID, d.Traceparent(), name)` starts them with a remote
  parent, which the SDK supports. Nothing else changes for callers below the
  request middleware.
- **Who owns the truth.** The `tickets` package keeps each durable span as a
  row of `ticket_trace_spans` in the main database (see
  [Durable span rows](#durable-span-rows-main-database-version-20)). The row is
  written in the transaction that changes the ticket state that opens or ends
  the span. After that transaction commits, the store passes the changed spans
  to `Publish`. A transaction that rolls back publishes nothing.
  - The store collects the changes of one transaction in a span log carried by
    the context (`withSpanLog(ctx)`); the functions that open and end durable
    spans append to it, and the function that owns the transaction publishes
    the log after `Commit`. Durable span changes made in a transaction whose
    owner never publishes would be repaired at the next start (below).
- **Writer records.** `Publish` and `AddEvent` enqueue records on the same
  queue as SDK spans, numbered for `Flush` and dropped when it is full, so
  they keep their order with the SDK records:
  - a running durable span: `INSERT ... (durable = 1) ON CONFLICT DO NOTHING`;
  - an ended one: `INSERT ... ON CONFLICT(trace_id, span_id) DO UPDATE SET
    end_time, status, status_message, attributes, links`, leaving `events` as
    they are, so a lost start still yields a complete row and events survive
    the end;
  - an event: `UPDATE spans SET events = json_insert(events, '$[#]', json(?))
    WHERE trace_id = ? AND span_id = ? AND (end_time IS NULL OR end_time >= ?)
    AND json_array_length(events) < 512`, with the event's time as the last
    argument. An event is accepted while the span runs and, after it ended, if
    it happened before the end. The ticket transaction that ends a turn and an
    observation that happened just before it are independent, so the end
    record can reach the writer first. Without the time condition an agent
    state observed a moment before a handoff would be lost. Events that happened
    after the end are refused.
  Records for a deleted ticket are dropped, as for SDK spans.
- **Status.** Durable spans end `ok`. Why they ended is in their
  `end_reason` attribute; they are never interrupted (see
  [Restarts](#restarts)).
- **Events** are written to the trace file only. The main database row has no
  events, so the end upsert leaves them alone, and an event lost with a full
  queue stays lost, like any other record.

### Deferred spans

(Ticket 40.) Some operations are worth recording only when they turn out to
matter: a GitHub poll that finds nothing, or a delivery attempt that fails
exactly like the previous one. Their children (a queued wake-up, a ticket
move) need a parent while the operation runs, so the span must exist from the
start:

```go
// StartDeferred starts a span like Start (or under parent like Continue when
// parent is not empty) whose start is not written. Its end is written unless
// Discard was called first.
func (r *Recorder) StartDeferred(ctx context.Context, ticketID int64, parent, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span)

// Discard marks a deferred span so that ending it writes nothing.
func Discard(span trace.Span)
```

The processor keeps the IDs of deferred spans in memory: `OnStart` skips
them, and `OnEnd` writes the whole span unless it was discarded. A deferred
span is short (a poll, one delivery attempt), so not seeing it as running
costs nothing. Callers discard a span only when nothing below it happened,
so no stored child refers to a discarded parent.

## Storage

### File and configuration

- New environment variable `AGENCY_SERVER_TRACE_DB_PATH`. Default: the
  `AGENCY_SERVER_DB_PATH` value with a trailing `.db` replaced by `-trace.db`, or
  `-trace.db` appended when there is no `.db` suffix (`agency.db` →
  `agency-trace.db`, `/data/agency.db` → `/data/agency-trace.db`). The trace lands on
  the same volume as the database in every documented setup: the Compose dev
  stack's `/state`, the integration and e2e containers' `/tmp`, and the
  persistent installation's XDG data directory.
- If `tracing.Open` fails, `serve` logs `slog.Error("ticket trace disabled",
  "path", ..., "error", ...)` and runs with `tracing.Disabled(err)`. Tickets
  keep working, and the trace endpoint answers 503. The server does not
  refuse to start: tracing must not take ticket work down.

### Schema

The trace database has its own `PRAGMA user_version`. Version 1:

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;
CREATE TABLE spans (
  trace_id TEXT NOT NULL,
  span_id TEXT NOT NULL,
  parent_span_id TEXT NOT NULL DEFAULT '',
  ticket_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  start_time INTEGER NOT NULL,          -- Unix ns
  end_time INTEGER,                     -- Unix ns; NULL while running
  status TEXT NOT NULL DEFAULT 'unset', -- unset | ok | error
  status_message TEXT NOT NULL DEFAULT '',
  attributes TEXT NOT NULL DEFAULT '[]',
  events TEXT NOT NULL DEFAULT '[]',
  links TEXT NOT NULL DEFAULT '[]',
  PRIMARY KEY (trace_id, span_id)
);
CREATE INDEX spans_ticket_start ON spans(ticket_id, start_time, trace_id, span_id);
CREATE INDEX spans_running ON spans(end_time) WHERE end_time IS NULL;
PRAGMA user_version = 1;
```

Column notes:

- **Times** are integer nanoseconds, so they sort correctly and keep full
  precision. RFC 3339 text with trimmed fractions does not sort correctly.
- **`attributes`** is a JSON array of `{"key": ..., "type": ..., "value": ...}`
  in recording order. `type` is one of `string`, `int`, `double`, `bool`,
  `string_array`, `int_array`, `double_array`, `bool_array`. It keeps
  `int` and `double` apart, which plain JSON numbers cannot. `agency.ticket.id`
  is not repeated there, because it lives in `ticket_id`.
- **`events`** is `[{"name", "time", "attributes"}]`.
- **`links`** is `[{"trace_id", "span_id", "attributes"}]`.
- **`synchronous = NORMAL`** with WAL cannot corrupt the database. It may lose
  the last batches on power loss, which is acceptable for a trace.

The read path uses `spans_ticket_start`. `spans_running` keeps the startup
interrupt sweep cheap. Later migrations follow the main store's pattern (a
`version > N` guard, one branch per version).

**Version 2 (ticket 40)** marks durable spans, so the interrupt sweep can skip
them:

```sql
ALTER TABLE spans ADD COLUMN durable INTEGER NOT NULL DEFAULT 0;
PRAGMA user_version = 2;
```

The guard becomes `version > 2`, the `version == 0` branch ends at version 1
and assigns it, and a `version == 1` branch adds the column. Existing rows are
SDK spans and keep `durable = 0`. The API does not return the column: readers
recognize the durable spans by name.

### Span row states

```text
            OnStart (ticket known)              OnEnd
 (none) ─────────────────────────────▶ running ─────────▶ ended (ok | error | unset)
   │                                      │
   │ OnEnd only (start dropped, or        │ process stops before OnEnd
   │ ticket assigned after start)         ▼
   └──────────────────────────────▶ ended   interrupted on next Open:
                                             end_time = open time, status error,
                                             "Agency stopped before the operation finished",
                                             agency.interrupted = true
```

- **Running.** `end_time IS NULL`. The API returns no `end_time`, and the CLI
  shows the span as running with its elapsed time.
- **Ended.** Written once by the end upsert. Ended rows are never modified
  again, except by deletion.
- **Interrupted.** `tracing.Open` runs `UPDATE spans SET end_time = ?,
  status = 'error', status_message = 'Agency stopped before the operation
  finished', attributes = json_insert(attributes, '$[#]',
  json('{"key":"agency.interrupted","type":"bool","value":true}')) WHERE end_time
  IS NULL` before the writer starts.
  - This is safe because a span lives in one process, and one Agency server owns
    the file, as with the main database.
  - The interrupted span's duration includes the downtime. The attempt and
    delivery records in the main database say what happened next: an
    attempt left running is failed by `interruptedAttempts`, and a delivery
    is retried after its lease expires.
- **A span whose end record was dropped** (queue full) stays running until the
  next restart interrupts it. Drops are logged, and the queue is sized so they
  should not happen in normal operation.
- **Durable spans (ticket 40)** are never interrupted. The sweep becomes
  `... WHERE end_time IS NULL AND durable = 0`: it still closes every ordinary
  operation span left running by the stopped process, and leaves the open
  ticket, stage and turn spans running, because the next process ends them
  when their end condition happens. A durable row is ended by its end upsert,
  by the startup repair (see [Restarts](#restarts)), or deleted with its
  ticket. Once ended, a durable row accepts only events from before its end
  (see [Durable spans](#durable-spans)).

### Concurrency

- Only the writer goroutine writes. Reads use other connections of the same
  `*sql.DB` (WAL readers do not block the writer, nor the writer them).
- The main database is never touched by tracing, except for the
  `trace_parent` strings below and the durable span rows (ticket 40), both
  written in the caller's own transactions.
- Records of one span are ordered: `OnStart` happens before `OnEnd` in the
  span's own control flow, and the channel is FIFO. Records of different
  spans may interleave freely.

### Reading your own writes

`GET /api/v1/tickets/{id}/trace` calls `Flush` with a 2 s budget before it
reads. The trace then includes every span started or ended before the
request, including the request that just transitioned the ticket. If the
budget runs out, the read proceeds with what is written.

`Flush` costs nothing when the writer has caught up:

- The processor numbers every record it enqueues (`queued`, an atomic
  counter).
- The writer publishes the number of the last record it finished, written
  or discarded (`done`).
- `Flush` reads `queued`. If it equals `done`, it returns at once. Otherwise
  it waits until `done` reaches that value, or until its context ends.

A worker polling its trace during a long check then pays no flush latency.
The wait happens only while records are actually queued. Records dropped
because the queue was full are never numbered, so they cannot make `Flush`
wait.

### Deletion and archiving

- `Store.Delete` calls `trace.DeleteTicket(id)` after its transaction commits.
  The writer runs `DELETE FROM spans WHERE ticket_id = ?` in queue order and
  remembers the ID in an in-process set. Later records for that ticket are
  dropped, for example the `DELETE` request span itself or a background step
  that was in flight. Ticket IDs are `AUTOINCREMENT` and never reused, so the
  set never needs to forget an ID.
- Records queued before the delete are written and then deleted. Records
  queued after it are dropped.
- If the process stops between the ticket delete and the trace delete, the
  spans stay as orphans. `SetTrace` at startup deletes them: it reads the
  distinct `ticket_id`s from `spans`, checks them against `tickets`, and
  deletes the missing ones through the writer. Until then they are invisible,
  because the endpoint returns 404 for a ticket that does not exist.
- Archiving keeps the trace readable. Since ticket 40 it ends the ticket's
  open root, stage and turn spans (`end_reason=archived`).
- `Store.Delete` also deletes the ticket's `ticket_trace_spans` rows in its
  transaction (ticket 40). The trace file's copies need nothing new:
  `DeleteTicket`'s `DELETE FROM spans WHERE ticket_id = ?` removes every span
  of the ticket, durable ones included, whether running or ended. `Publish`
  and `AddEvent` records queued after it are dropped like any other record of
  a deleted ticket. So a deleted ticket never shows a running root, and if the
  process stops before the delete is written, `KeepTickets` removes the
  ticket's spans at the next start, before the durable span repair.

### Main database migration (version 18)

Queued rows carry their producer's context:

```sql
ALTER TABLE agent_handoffs ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
ALTER TABLE approval_notifications ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
ALTER TABLE lead_notifications ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
ALTER TABLE ticket_dispatches ADD COLUMN trace_parent TEXT NOT NULL DEFAULT '';
PRAGMA user_version = 18;
```

Following "Schema migrations" in `AGENTS.md`, the migration needs four
changes:

- raise the guard to `version > 18`;
- end the `version == 16` branch with `version = 17` (today it does not
  assign the variable);
- add a `version == 17` branch;
- update the migration tests that rebuild older schemas.

A row's `trace_parent` is written in the insert that queues it, from
`tracing.Traceparent(ctx)`:

- `agent_handoffs`: `queueHandoff`, `queueReviewHandoff`, `queueCollaboration`,
  `insertRetroRequest`, `wake` and `remindPullRequest`.
- `approval_notifications`: `Accept`.
- `lead_notifications`: `AskQuestion`, `AnswerQuestion` (the `admin_answer`
  notice) and `SendMessage`.
- `ticket_dispatches`: `BeginDispatchWithBase`.

Updates that reset a row for another round, such as `retryHandoff`,
`RequestRetros` and re-accepting a failed wake-up, set it to the resetting
span's context, so the new deliveries hang under the operation that asked for
them. Rows written before the migration keep `''`, and their deliveries
start their own traces. `ActivateLead` re-queues notifications under a lead
operation, which is out of scope, and writes `''`.

### Durable span rows (main database version 20)

(Ticket 40.) The main database keeps one row per durable span:

```sql
CREATE TABLE ticket_trace_spans (
  span_id TEXT PRIMARY KEY,            -- 16 hex
  ticket_id INTEGER NOT NULL,
  kind TEXT NOT NULL,                  -- ticket | stage | turn | wait (ticket 43)
  trace_id TEXT NOT NULL,              -- the ticket's trace, the same on every row
  parent_span_id TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL,                  -- ticket | ticket.stage | agent.turn | ticket.wait
  stage TEXT NOT NULL DEFAULT '',      -- stage and turn rows
  agent_name TEXT NOT NULL DEFAULT '', -- turn rows
  agent_id TEXT NOT NULL DEFAULT '',   -- turn rows: Paseo agent ID
  auth_session_id TEXT NOT NULL DEFAULT '', -- turn rows: the session the agent's token names
  start_time INTEGER NOT NULL,         -- Unix ns
  end_time INTEGER,                    -- NULL while open
  attributes TEXT NOT NULL DEFAULT '[]', -- tracing.Attr JSON, start and end attributes
  links TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX ticket_trace_spans_ticket ON ticket_trace_spans(ticket_id, kind, end_time);
PRAGMA user_version = 20;
```

Following "Schema migrations" in `AGENTS.md`:

- raise the guard to `version > 20` (today `version > 19`);
- end the `version == 18` branch with the Go assignment `version = 19`.
  Today that branch runs `PRAGMA user_version = 19` but does not assign the
  `version` variable, so without the assignment a fresh or version 18
  database would skip the new `version == 19` branch;
- add a `version == 19` branch with the statements above;
- update the migration tests that drop and re-add columns or rebuild older
  schemas, so they still end at version 20.

The columns `stage`, `agent_name`, `agent_id` and `auth_session_id` repeat
attributes so that the lookups below are plain indexed reads. `status` is not
stored: durable spans always end `ok`.

**Row states.** A row is open (`end_time IS NULL`) or ended. An ended row is
never reopened or changed again, except by deletion with its ticket.

```text
             open (in the transaction that changes the ticket)      end
  (none) ──────────────────────────────────────────────▶ open ──────────▶ ended
                                                            │
                                                            └── ticket deleted: row deleted
```

| Change | Transaction | Rows |
| --- | --- | --- |
| Open the ticket trace | `OpenTicketTrace` | Insert the root and a `backlog` stage, if the ticket is in the backlog with a project, not archived and has no root row. |
| Dispatch or claim | `Claim` | A claim with the dispatch's reservation on a backlog ticket first moves it into the workflow's first stage (ticket 43: the stage change below, with `end_reason=dispatched`). Then end the open turn (`replaced`), insert a turn (`dispatch` or `claim`) under the open stage. |
| Handoff delivered | `executeHandoff` | A wake-up of the current agent (answer, message, pull-request wake-up, reminder) with no open turn: end the open wait (`wakeup`) and insert a turn (`wakeup`, with `wake_reason`). Otherwise, if the open turn is not this session's in the open stage: end it (`replaced`) and insert one (`handoff`). Otherwise nothing; the `turn.wake` event goes to the trace file only. |
| Approval wake-up | `DeliverApprovalNotifications` | The same wake-up rule (`wakeup`, reason `approval`), in the transaction that marks the delivery `sending`. |
| Human hand-off | `finishPullRequestAttempt`, pull-request quick answers, `runVerification`'s finish transaction (gate pending), `SubmitReview` (escalated) | End the open turn (`waiting_for_pull_request`, `waiting_for_human`, `waiting_for_review_decision`) if the requesting agent holds it, and insert a `wait` row under the open stage unless one is open. |
| Wait ended | `Accept`, the last `DecideFinding`, a turn start, a stage change, archive | End the open wait (`approved`, `decided`, `wakeup`, the stage's end reason, `archived`). |
| Handoff queued away | `queueHandoff`, `queueReviewHandoff` (when the recipient differs from the sender) | End the open turn (`handed_on`). |
| Stage change | direct transition, passed attempt, `moveTicket` | End the open turn (`stage_ended` or `done`), end the open wait, end the open stage, then either end the root (terminal stage) or insert the next stage and, if the current agent keeps the ticket, a turn (`stage`). |
| Archive | `archive` | End the open turn, wait, stage and root (`archived`). |
| Delete | `Delete` | Delete the ticket's rows. |

Every change does nothing when the ticket has no root row, so tickets
dispatched before this revision never gain rows.

**Concurrency.** Every change runs inside a main database transaction that
also changes the ticket, and the store's single connection serializes them.
Opening a row of a kind always ends the open row of that kind first, in the
same transaction, so at most one root, stage and turn is open per ticket.
There is no unique index enforcing this, on purpose: a constraint violation
would fail the ticket operation, and recording must never do that. Readers
take the most recently started open row of a kind if a bug ever left two.

**Failure.** A statement on `ticket_trace_spans` that fails is logged
(`record ticket trace`) and ignored; the ticket operation commits without it.
The trace then misses that change; parenting falls back to the next open
ancestor.

**Writing without a working trace file.** Rows are written whenever the store
has a recorder, enabled or not, so the next start with a working trace file
publishes the spans that are still open. A store without a recorder (most unit
tests) writes no rows.

**Lookups.**

- `TraceParent(ctx, ticketID, who)` reads the ticket's root, open stage and
  open turn rows (one indexed query) and applies the
  [parenting rules](#parenting-of-operations). It returns a traceparent, or
  `''` for a ticket without a root.
- `RecordAgentStates` finds open turn rows by `agent_id`.

### Restarts

(Ticket 40.) Durable spans keep their IDs because the IDs are in the main
database. A restart in the middle of a stage changes nothing a reader can see:

1. `tracing.Open` interrupts the running ordinary spans and leaves running
   durable spans alone (`durable = 0` in the sweep).
2. `store.SetTrace(rec)`, after `KeepTickets`, repairs durable spans whose
   records the stopped process had queued but not written:
   - every open row in `ticket_trace_spans` is published as running (an insert
     that keeps an existing row), so a root, stage or turn whose start record
     was lost appears;
   - every span from `rec.RunningDurable` whose row is ended is published as
     ended, with the row's end time, so a span whose end record was lost ends
     at the right time;
   - every running durable span without a row (its ticket was deleted, or the
     main database was restored from an older backup) is interrupted like an
     ordinary span.
   The repair reads at most the open rows plus the running durable spans, a
   few per open ticket.
3. Requests after the restart find the same open turn and stage through
   `TraceParent`, and the transactions that end them run in the new process,
   so the spans end when their end condition happens.

The agent session keeps running across the restart. Its state events continue
on the same turn once the monitor observes it again.

## Volume

(Updated by ticket 40.) Estimated rows, at roughly 0.5–0.7 KB per row
including the index:

| Source | Spans |
| --- | --- |
| Ticket, stages and turns | 1 root, one span per stage visit (about 3–10) and one per turn (about 5–20): 10–30 per ticket. Each is also a row of about 0.3 KB in the main database. |
| API mutations | About 40–100 per ticket. Each transition, finding, reply, submit, question, message and upload is one request span with 1–5 children. |
| Verification | Per attempt: 1 attempt + 1 snapshot + one per check + review and gate spans. About 10–60 per ticket. |
| Handoffs and deliveries | 2–3 per handoff (queue, delivery, Paseo calls). About 20–60 per ticket. Attempts after the tenth only when their outcome changes. |
| Agent state changes | No spans: events on the turn, typically 2–6 per turn, 50–300 per ticket (about 0.1 KB each, at most 512 per turn). |
| Dispatch | About 10 per dispatch, plus reconciler steps while a launch is unconfirmed (at most one per 5 s, backing off to 2 min). |
| GitHub polls | Only polls that find something Agency acts on (a round opens, an item opens or is resolved, the PR merges, closes, reopens or escalates) and failed polls: a handful per PR round, plus at most one per backoff step while GitHub fails (the backoff reaches 15 min, so at most about 100 a day). |

A ticket, with or without a PR stage, is about 150–500 spans, 0.1–0.4 MB, in
one trace. A PR open for a day adds a few spans instead of 1,440. For a
project finishing 10 tickets a day, the trace file grows by about 2–4 MB a
day, about 1 GB a year. Nothing is pruned in this change: retention is a
separate ticket, and the separate file makes it a self-contained `DELETE` and
`VACUUM` later. `docs/operations.md` states the growth and that the trace
file can be deleted while Agency is stopped without affecting tickets (the main
database's durable span rows then publish the open spans again at the next
start; ended spans of deleted history stay gone).

## Traced operations

Conventions in the tables:

- **Parent** is the span or trace the operation hangs under.
- **R** marks a root (new trace).
- **P** (ticket 40) marks a parent chosen by the
  [parenting rules](#parenting-of-operations): the caller's turn, the stage,
  the root, or a new trace for a ticket without a root.
- **Durable** (ticket 40) marks a durable span (see
  [Durable spans](#durable-spans)).
- **C(row)** marks a continuation of the context stored on that row.
- Kinds are `internal` unless stated otherwise.
- Every span ends `error` with the error message when its operation fails.

### API requests

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `ticket` | internal | Durable root of the ticket's trace (ticket 40) | `agency.ticket.title`, `agency.project`, `agency.workflow`, `agency.ticket.end_reason`. |
| `ticket.stage` | internal | Durable, child of `ticket` | `agency.stage`, `agency.stage.agent`, `agency.stage.end_reason`, `agency.transition.to`. |
| `agent.turn` | internal | Durable, child of `ticket.stage` | `agency.agent.name`, `agency.paseo.*`, `agency.stage`, `agency.turn.start_reason`, `agency.turn.wake_reason`, `agency.turn.end_reason`, `agency.handoff.id`, `agency.handoff.purpose`; link `started_by`; events `agent.state` and `turn.wake`. |
| `ticket.wait` | internal | Durable, child of `ticket.stage` (ticket 43) | `agency.stage`, `agency.wait.for`, `agency.wait.pull_request`, `agency.wait.gates`, `agency.wait.review_id`, `agency.wait.end_reason`. |
| `{METHOD} {route}`, for example `POST /api/v1/tickets/{id}/transitions` | server | P (ticket 35: R) | `http.request.method`, `http.route`, `url.path`, `http.response.status_code`, `agency.operation`, `agency.actor`, `agency.actor.role`; for a worker also `agency.agent.name`. |

What is recorded:

- Every authorized request with a method other than GET or HEAD whose route
  is under `/api/v1/tickets/{id}`, plus `POST /api/v1/tickets`.
- Denied requests (401, 403 or 404 from authorization) are not recorded. They
  changed nothing, and recording them would let anyone write into any
  ticket's trace.
- Requests outside the ticket scope (`applyProject`, `startLead`, `stopLead`)
  are not recorded.

How the span is built:

- A thin `net/http` middleware inside `authenticate` notes the arrival time
  and wraps the `ResponseWriter` to capture the status code.
- The strict middleware, after `authorize`, starts the span with that
  timestamp, and the handler runs in its context. (Ticket 40) For
  `launchDispatch`, `beginDispatch`, `claimTicket` and `transitionTicket` it
  first calls `Store.OpenTicketTrace` (see [Ticket root](#ticket-root)). It
  then asks `Store.TraceParent` for the parent, passing the role and, for a
  ticket agent, the agent name and the token's session ID, and starts the span
  with `Recorder.Continue`, which starts a new trace when the parent is empty.
- The outer middleware ends the span with the status code and, for an error,
  the handler's error message.
- For `createTicket` the outer middleware sets `agency.ticket.id` from the
  created ticket.

The existing `slog.Info("authorized API mutation", ...)` line stays.

### Tickets and attachments

| Span | Parent | Attributes and notes |
| --- | --- | --- |
| `ticket.create` | request | `agency.project`, `agency.workflow`, `agency.stage`; `SetTicket` after the insert. |
| `ticket.edit` | request | Changed fields as `agency.ticket.changed` (string array of field names, not values). |
| `ticket.archive` | request | `agency.archive.forced`, `agency.retro.pending`. Children: `dispatch.abandon` for each abandoned dispatch (Paseo calls below), `paseo.workspace.archive`. The workspace archive result is `agency.workspace_archive.status`, and a failure is a child span error even when the archive succeeds overall. |
| `ticket.delete` | request | Recorded but deleted with the trace: listed for completeness. |
| `ticket.claim` | request, `dispatch`, `dispatch.reconcile`, `handoff.deliver` | `agency.agent.name`, `agency.paseo.*`, `agency.dispatch.id`, released previous agent as `agency.agent.released`. |
| `attachment.upload`, `attachment.delete` | request | `agency.attachment.id`, `agency.attachment.size`, `agency.attachment.mime`, `agency.stage`. |

### Dispatch and the reconciler

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `dispatch` | internal | `launchDispatch` request | `agency.dispatch.id`, `agency.agent.name`, `agency.dispatch.status` (`launched`, `failed`, `unconfirmed`), `agency.paseo.*` once known. Its context is stored on `ticket_dispatches.trace_parent`. |
| `paseo.project.list`, `paseo.workspace.create`, `paseo.workspace.list`, `paseo.agent.create`, `paseo.agent.fetch`, `paseo.agent.message`, `paseo.agent.cancel`, `paseo.agent.list`, `paseo.agent.archive`, `paseo.workspace.archive` | client | the operation that makes the call | `server.address`, `agency.paseo.host.id`, `agency.paseo.workspace.id`, `agency.paseo.agent.id` as known before or learned from the call, `agency.agent.name`. `paseo.agent.message` adds `agency.paseo.message.behavior` (`steer`, `queue`). |
| `paseo.connect` | client | the operation | Only recorded when dialing the daemon fails (`withPaseo`); success is part of the call span. |
| `dispatch.reconcile` | internal | C(`ticket_dispatches`) | `agency.dispatch.id`, `agency.dispatch.status` before and `agency.dispatch.outcome` after: `adopted`, `waiting`, `unconfirmed`, `abandoned`, `failed`. Children: Paseo calls, `ticket.claim`, and the previously dropped `Notify` call as `paseo.agent.message`, with its error. |
| `dispatch.abandon` | internal | `ticket.archive` or `dispatch.reconcile` | `agency.dispatch.id`. Children: `paseo.agent.list`, `paseo.agent.archive`, `paseo.workspace.archive`. |

The Paseo spans are created in `internal/agentruntime` around each SDK
request with `tracing.Start`. The ticket-scoped `ctx` reaches them through
the existing call chains. Calls made for lead sessions, and the monitor's
`FetchAgent` ticks, have no recording span in their context and record
nothing. Terminal requests inside a check (create, send, capture polls every
50–500 ms, kill) are covered by the check span and get no spans of their own.

### Transitions, checks, reviews and gates

| Span | Parent | Attributes and notes |
| --- | --- | --- |
| `ticket.transition` | `transitionTicket` request | `agency.transition.from`, `agency.transition.to`, `agency.actor`, `agency.agent.name`. For a direct move (no verification), its children are the queued handoff, retro requests and question cancellation. A 409 "verification is already running" ends it `error` with `error.type=conflict`. Attaching to a running attempt adds a link. |
| `transition.attempt` | `ticket.transition`, or `pull_request.round.submit` | `agency.attempt.id`, from, to, `agency.attempt.status` (`passed`, `failed`, `waiting_for_review`, `waiting_for_human`, `waiting_for_pull_request`), `agency.paseo.*` of the worker. Ends `error` only for `failed`. Waiting outcomes end `ok`. It runs in the detached goroutine, so it may outlive the request span. Event `checks.reused` with `agency.attempt.checks_from` when checks were skipped. |
| `git.snapshot` | attempt, `review.submit`, `pull_request.watch.start` | `agency.git.head`, `agency.git.clean`, `agency.paseo.*`. |
| `transition.check` | attempt (or `pull_request.round.submit`'s update checks) | `agency.check.name`, `agency.check.index`, `agency.check.timeout_ms`, `process.command_line`, `process.working_directory` (resolved), `process.exit.code`, `agency.check.status`, `agency.attempt.id`, `agency.paseo.*`. Started in `agentruntime.runTerminalCheck` when the check starts, so a running check is stored and shown as running. Ends `error` unless passed, with the check's error or `exit code N`, and `error.type` set to the check status (`failed` → `exit_code`). |
| `review.plan` | attempt | `agency.review.plan` (`open`, `round`, `replace`, `pass`), `agency.review.id`, `agency.review.round`. `open`, `round` and `replace` have the `handoff.queue` to the reviewer as a child. |
| `transition.gate` | attempt | `agency.gate.name`, `agency.approval.id`, `agency.gate.status` (`accepted`, `waiting`). One per human gate evaluated. |
| `gate.accept` | `acceptTicket` request | `agency.approval.id`, `agency.gate.name`, `agency.actor` (who accepted, which `human_approvals` does not store), `agency.gate.renotify` when re-accepting a failed wake-up. Its context is stored on `approval_notifications.trace_parent`. |
| `approval.notify` | consumer, C(`approval_notifications`) | `agency.approval.id`, `agency.delivery.*`, `agency.agent.name`, `agency.paseo.*`. Outcome `canceled` when the gate is no longer current. Child `paseo.agent.message`. |

Agency has no rejection of a human gate: a gate is accepted or stays waiting
until the stage visit ends. The trace shows waiting gates in each attempt's
`transition.gate` spans and acceptances in `gate.accept`.

### Reviews

| Span | Parent | Attributes |
| --- | --- | --- |
| `review.finding.create`, `review.finding.update`, `review.finding.delete` | request | `agency.review.id`, `agency.review.round`, `agency.finding.number`, `agency.finding.severity`. |
| `review.finding.reply` | request | `agency.finding.number`, `agency.finding.action` (`fixed`, `disputed`, `applied`, `declined`, `comment`, `resolved`, `reopened`), `agency.actor.review_role` (`reviewer`, `stage_agent`, `admin`). |
| `review.submit` | request | `agency.review.round`, `agency.review.verdict` (`approved`, `changes_requested`, `escalated`), `agency.review.findings.blocking`, `agency.review.findings.open`. Children: `git.snapshot`, `handoff.queue`. |
| `review.finding.decide` | request | `agency.finding.number`, `agency.finding.decision` (`dismissed`, `upheld`), and when the last decision closes the escalation, `agency.review.verdict` with the queued handoff as a child. |
| `review.cancel` | the operation that cancels (`ticket.transition`, `ticket.claim`, `ticket.archive`) | `agency.review.id`, `agency.review.cancel_reason`. Project apply cancels reviews too, but it is outside the ticket scope and not traced. |

### Handoffs

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `handoff.queue` | producer | the queueing operation | `agency.handoff.id`, `agency.handoff.purpose`, `agency.handoff.from`, `agency.handoff.to`, `agency.stage`, `agency.handoff.behavior`. Ends at once; its context goes to `agent_handoffs.trace_parent`. |
| `handoff.deliver` | consumer | C(`agent_handoffs`) | One per delivery attempt (each lease). Attributes: `agency.handoff.id`, `agency.handoff.purpose`, `agency.agent.name`, `agency.paseo.*`, `agency.delivery.attempt`, `agency.delivery.outcome`. On `retry`, also `agency.delivery.next_attempt_at` and `agency.delivery.backoff_ms` (2^min(n,6) s). `failed` after the third attempt for non-collaboration purposes. `canceled` with `agency.delivery.cancel_reason` when the claim finds the handoff stale. Children: `paseo.agent.list` (find by label), `paseo.agent.create` (launch), `ticket.claim`, `paseo.agent.message`. |
| `handoff.retry` | internal | `ticket.transition` (no-op transition) or `retro.request` | `agency.handoff.id`; resets the row's `trace_parent` to itself. |

Delivery errors go to the span as well as `last_error`. These go to both the
span and `slog`:

- errors after the row was selected: reading the ticket or project, decoding
  the source agent;
- outcome write failures (`handoffs.go:704`, `:716`). An outcome write that
  matches no row because the lease was lost (today unchecked) is recorded as
  `agency.delivery.outcome=lease_lost`.

Database errors before a row is selected have no ticket, so they stay in
`slog` only. A delivery skipped because the recipient is busy or the ticket
already has a delivery running is not traced. That check repeats every
200 ms, and the eventual delivery's start time shows the wait.

### Questions, messages and lead notifications

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `question.ask` | internal | request | `agency.question.number`, `agency.question.routed` (`lead`, `admin`). Child `lead_notification.queue` when routed to the lead. |
| `question.answer` | internal | request | `agency.question.number`, `agency.actor`. Children: `handoff.queue` (purpose `question`), `lead_notification.queue` for an `admin_answer`. |
| `question.escalate` | internal | request | `agency.question.number`. |
| `question.cancel` | internal | the canceling operation | `agency.question.number`, `agency.question.cancel_reason`. |
| `message.send` | internal | request | `agency.message.number`, `agency.message.direction` (`to_worker`, `to_lead`), `agency.message.interrupt`, `agency.message.routed` (`worker`, `lead`, `unrouted`). Child `handoff.queue` or `lead_notification.queue`. |
| `lead_notification.queue` | producer | the operation | `agency.lead_notification.id`, `agency.lead_notification.kind` (`question`, `message`, `admin_answer`). Context goes to `lead_notifications.trace_parent`. |
| `lead_notification.deliver` | consumer | C(`lead_notifications`) | `agency.lead_notification.id`, `agency.delivery.*`, `agency.lead.session.id`, `agency.paseo.*` of the lead. Outcomes include `canceled`, with the reason, and `unrouted`. Child `paseo.agent.message`. |

Retro notices (`kind = 'retro'`) belong to a project, not a ticket, and are
not traced.

### Pull-request stage

| Span | Parent | Attributes and notes |
| --- | --- | --- |
| `pull_request.watch.start` | `ticket.transition` | Children `git.snapshot` and `github.find_pull_request`. Attributes `agency.pull_request.id`, repository, number. |
| `github.find_pull_request` | `pull_request.watch.start` | Client kind. `server.address=api.github.com`, `graphql.operation.type=query`, `process.exit.code` of `gh`, `agency.github.requests`. |
| `pull_request.poll` | P for the stage agent (ticket 35: R) | (Ticket 40) A deferred span per watched PR per poll pass, recorded only when the poll matters (below). All PRs of a batch share the start time, taken before `Observe`. Attributes:<br>• `agency.pull_request.id`, repository, number;<br>• `server.address`, `graphql.operation.type`;<br>• `agency.github.batch_size`, `agency.github.requests`, `agency.github.rate_limit.*`;<br>• `agency.pull_request.outcome`: `items_changed`, `round_opened`, `escalated`, `closed`, `reopened`, `merged`, `abandoned`.<br>Events, one per finding: `pull_request.item` (`agency.pull_request.item.kind`, `.label`, `.status`) for each item that opened, reopened or was resolved; `pull_request.round_opened` (`agency.pull_request.round`, `agency.pull_request.items`, `agency.pull_request.conditions` such as `conflict`, `behind`, `head_moved`); `pull_request.merged`, `pull_request.closed`, `pull_request.reopened`, `pull_request.escalated`.<br>On failure, status `error` with the message, `error.type` (`rate_limited`, `not_found`, `gh_failed`, `no_repository`), `agency.pull_request.poll_failures`, `agency.pull_request.next_poll_at` and `agency.pull_request.backoff_ms`.<br>Children only when the poll changed something: the `handoff.queue` of a round's wake-up, and on a merge the stage change's `handoff.queue` and `retro.request`. |
| `pull_request.merged` | poll | `agency.pull_request.merged_by`, `agency.git.merge_commit`. Children: `ticket.move` (stage change with actor `agency/pull-request`), `handoff.queue`, `retro.request`. |
| `pull_request.round.submit` | `ticket.transition` | `agency.pull_request.round`. Children: `github.observe` (the re-observation of this PR, client kind, the same attributes as a poll), `transition.attempt` for update checks. |
| `pull_request.escalate` | request (agent) or poll (round limit) | `agency.pull_request.escalation`. |
| `pull_request.resume` | request (admin) | `agency.pull_request.resume_action` (`resumed`, `abandoned`). Child `handoff.queue`. |
| `pull_request.remind` | P for the stage agent (ticket 35: R) | One per ticket that the reminder pass reminds. `agency.stage`, `agency.agent.name`. Child `handoff.queue` (purpose `pull_request_open`). The pass's per-ticket errors are recorded on a `pull_request.remind` span with status error, not only the first one in `slog`. |

`github.Result` gains `Requests int` (the `gh` invocations of the batch and
of this PR's pages) and `RateLimit *RateLimit` (`Limit`, `Remaining`, `Cost`,
`ResetAt`). The batch query requests `rateLimit { limit cost remaining
resetAt }`, a free field in GitHub GraphQL. On a rate-limit error,
`RateLimitError.Reset` fills `agency.github.rate_limit.reset`. The poll records
every per-PR error on its span. The loop still returns the first one to
`slog` as today.

**Which polls are recorded (ticket 40).** Routine polls are not recorded: a
poll whose observation changes nothing Agency acts on is a discarded deferred
span. A poll is recorded when:

- `Observe` returned an error for the PR, or the watch has no repository
  (status `error`): request failures, rate limiting, a PR that cannot be
  found. While GitHub keeps failing, the poll backoff (up to 15 minutes)
  bounds how many are recorded;
- applying the observation failed (status `error`);
- its outcome is not `unchanged`: a round opened (a failing check, a review
  comment or thread needing an answer, a conflict, the base moving under
  `requireUpToDate`, someone else pushing), the watch escalated, the PR
  closed, reopened or merged, or the watch was abandoned;
- an item opened, reopened or was resolved, which `syncItems` now reports
  (`items_changed` when nothing else happened), so a check that fails while a
  round is already open is recorded too.

The merge's stage change shows as the stage span ending with
`end_reason=merged` and the root ending when the next stage is terminal. The
spans ticket 35 planned but never recorded (`pull_request.merged`,
`pull_request.round.open`, `ticket.move`) are not added: the poll's events
carry the same facts.

`pull_request.round.submit`'s re-observation (`github.observe`) is part of an
agent's request and stays recorded as before.

### Agent state

| Span | Parent | Attributes |
| --- | --- | --- |
| Event `agent.state` on the open `agent.turn` (ticket 40; ticket 35: root span) | The turn of the observed session | `agency.agent.state`, `agency.agent.previous_state` (absent for the first observation after a restart or after the agent became a target), `agency.agent.permissions_pending`, `agency.agent.state_detail` (for `unknown`, `error` and `missing`). The event time is the observation time. The agent name and Paseo IDs are on the turn. |
| `agent.state` span (legacy) | R | Only for tickets without a root: as in ticket 35, a zero-length span with the attributes above plus `agency.agent.name` and `agency.paseo.*`, status `error` for `error` and `missing`. |

How changes reach the trace:

- `agentstate.Monitor.Refresh` collects changes where `sameState` is false or
  there was no previous observation.
- After releasing its lock, it calls an `OnChange(ctx, []Change)` callback
  set with `Monitor.OnChange`.
- `Store.RecordAgentStates` finds the open turns whose `agent_id` is the
  observed agent and appends one `agent.state` event to each through
  `Recorder.AddEvent`. For tickets without a root that have the agent in
  `ticket_agents`, it records the legacy root span. Observations of a session
  without an open turn on a ticket with a root are not recorded. Lead agents
  map to no ticket and record nothing.
- A time-axis view draws each state from its event to the next event or the
  turn's end; a turn without events was not observed in a state change.
- Monitor ticks that see no change record nothing.
- `slog.Error("agent state targets")` has no ticket and stays as it is.

### Retros

| Span | Parent | Attributes |
| --- | --- | --- |
| `retro.request` | the transition, merge or move into done, or the `requestRetros` request | `agency.retro.recipients`. One `handoff.queue` (purpose `retro`) child per recipient, or `handoff.retry` for reset requests. Deliveries are `handoff.deliver` spans. |
| `retro.submit` | request | `agency.retro.number`, `agency.actor`, `agency.agent.name`, `agency.retro.notice` (`queued`, `none`). |

## OTLP mapping for a future exporter

An exporter (out of scope) turns rows into OTLP without changing what is
recorded.

**Resource:**

- `service.name=agency`;
- `service.version` (the build version);
- `service.instance.id` (the advertised server URL or a host name);
- `agency.trace.database` (the trace file's path), so two Agency servers stay
  distinguishable.

**Scope:** `agency` with the build version.

**Span fields:**

| Stored | OTLP `Span` |
| --- | --- |
| `trace_id`, `span_id`, `parent_span_id` | Hex-decoded to 16 and 8 bytes; empty parent becomes no parent. |
| `name`, `kind` | `name`, `SPAN_KIND_*`. |
| `start_time`, `end_time` | `start_time_unix_nano`, `end_time_unix_nano`. |
| `status`, `status_message` | `Status{code: UNSET/OK/ERROR, message}`. |
| `attributes` | `KeyValue` list with `AnyValue` by `type`. `agency.ticket.id` is added from `ticket_id` to every span, so backends can query a ticket's spans across its traces. |
| `events`, `links` | `Span.Event`, `Span.Link`. |

**Running spans.** OTLP has no running span. An exporter sends a span once,
after it ends. A row that is still running is held back and picked up when
`end_time` is set (an export cursor on `end_time`, or the live processor's
`OnEnd`).

**Durable spans (ticket 40)** export like any other row, once they end: a
turn when its agent hands on, a stage when the ticket leaves it, the root when
the ticket is done or archived. Their children end earlier and are exported
earlier, so a backend receives a ticket's trace bottom-up over minutes to
hours: Jaeger shows it with missing parents and Tempo as an incomplete trace
until the root arrives. The admin accepted that. The `durable` column is not
exported. Events (agent states, wake-ups) export as `Span.Event` with the
turn.

**Interrupted spans** export as ended errors with `agency.interrupted=true`.

**Live and backfill paths.**

- The live path adds an OTLP `BatchSpanProcessor` next to the SQLite one in
  `tracing.Open`. It sees `agency.ticket.id` only if `Start` also sets the
  attribute on each span when an exporter is configured, which is a
  one-line choice in `tracing.Start`. Durable spans never pass through the
  SDK, so the live path also hands each ended durable span from `Publish` to
  the exporter as a `tracetest.SpanStub` snapshot (with the events read back
  from the trace file), or leaves durable spans to the backfill cursor.
- Deferred spans reach the live processor only when they are recorded, like
  the SQLite processor: a discarded poll is exported nowhere.
- The backfill path reads rows ordered by `end_time`, converts them to
  `tracetest.SpanStub` and calls an `sdktrace.SpanExporter`.

**Trace length and size in a backend (ticket 40).** One trace per ticket from
dispatch to done or archive: usually ten minutes to a few hours, longer for a
ticket left open. About 150–500 spans, 0.1–0.4 MB of OTLP protobuf, which is
far below the per-trace limits of Jaeger and Tempo (Tempo's default
`max_bytes_per_trace` is 5 MB). Spans of one trace arriving over hours are
merged by trace ID at query time. Operations before dispatch, and tickets
dispatched before ticket 40, are separate short traces of the same ticket;
the backend query `agency.ticket.id = N` still finds everything for a ticket.

## OpenAPI

A new operation:

```yaml
  /api/v1/tickets/{id}/trace:
    get:
      operationId: getTicketTrace
      summary: Read the trace of everything Agency did for a ticket
      description: >-
        Spans of the ticket ordered by start time, oldest first, as a flat list
        with parent span IDs. Running spans have no end_time. Admins
        (tickets:read), the ticket's project lead and the ticket's own agent
        (ticket:read) may read it; archived tickets keep their trace.
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}   # as every ticket route
        - name: since
          in: query
          schema: {type: string, format: date-time}
          description: Only spans that were running at or after this time (running now, or ended at or after it).
        - name: limit
          in: query
          schema: {type: integer, minimum: 1, maximum: 5000, default: 1000}
        - name: trace_id
          in: query
          schema: {type: string, pattern: '^[0-9a-f]{32}$'}
          description: >-
            Only spans of this trace (of this ticket). Combined with since, both
            apply. The CLI uses it without since to fetch the ancestors of
            spans whose parents a since window excluded.
        - name: page_token
          in: query
          schema: {type: string}
          description: next_page_token of the previous page; other parameters must repeat.
      responses:
        '200': {content: {application/json: {schema: {$ref: '#/components/schemas/TicketTrace'}}}}
        '400': invalid since, limit or page token
        '401', '403', '404': as for getTicket
        '503': the trace database is unavailable; ticket operations are unaffected
```

Schemas:

```yaml
    TicketTrace:
      type: object
      required: [ticket_id, spans]
      properties:
        ticket_id: {type: integer, format: int64}
        spans: {type: array, items: {$ref: '#/components/schemas/TraceSpan'}}
        next_page_token: {type: string, description: Present when more spans follow.}
    TraceSpan:
      type: object
      required: [trace_id, span_id, name, kind, start_time, status, attributes]
      properties:
        trace_id: {type: string, pattern: '^[0-9a-f]{32}$'}
        span_id: {type: string, pattern: '^[0-9a-f]{16}$'}
        parent_span_id: {type: string, pattern: '^[0-9a-f]{16}$'}
        name: {type: string}
        kind: {type: string, enum: [internal, server, client, producer, consumer]}
        start_time: {type: string, format: date-time, description: Nanosecond precision.}
        end_time: {type: string, format: date-time, description: Absent while the span is running.}
        status: {type: string, enum: [unset, ok, error]}
        status_message: {type: string}
        attributes: {type: array, items: {$ref: '#/components/schemas/TraceAttribute'}}
        events: {type: array, items: {$ref: '#/components/schemas/TraceEvent'}}
        links: {type: array, items: {$ref: '#/components/schemas/TraceLink'}}
    TraceAttribute:
      type: object
      required: [key, type, value]
      properties:
        key: {type: string}
        type: {type: string, enum: [string, int, double, bool, string_array, int_array, double_array, bool_array]}
        value: {description: 'JSON string, number, boolean or array matching type.'}
    TraceEvent:
      type: object
      required: [name, time]
      properties:
        name: {type: string}
        time: {type: string, format: date-time}
        attributes: {type: array, items: {$ref: '#/components/schemas/TraceAttribute'}}
    TraceLink:
      type: object
      required: [trace_id, span_id]
      properties:
        trace_id: {type: string}
        span_id: {type: string}
        attributes: {type: array, items: {$ref: '#/components/schemas/TraceAttribute'}}
```

Notes on the contract:

- **Times** are RFC 3339 with nanoseconds (`time.RFC3339Nano`).
- **Paging.**
  - Order is `(start_time, trace_id, span_id)`. A page token encodes the last
    row's key; it is opaque base64.
  - `since` filters with `end_time IS NULL OR end_time >= since`. A span that
    started earlier but was still running at `since` is included, so a client
    polling with `since` sees running spans end.
  - A page boundary may fall between a parent and its children, and
    `since` may exclude a parent. Clients treat a missing parent as a root.
- **Integers in `value`** are JSON numbers. Agency's int attributes (IDs,
  counts, exit codes, milliseconds) stay far below 2^53.
- **Generated code.** `mise run generate` regenerates `internal/api` and the
  board's client. `internal/apimapping` gains `ToTraceSpan`. The board does
  not use the operation yet.

## Authorization

`internal/server/auth.go` maps the operation:

| Caller | Rule |
| --- | --- |
| Admin | `"GetTicketTrace": "tickets:read"`. |
| Project lead | `"GetTicketTrace": "tickets:read"` in `leadScopes`. `authorizeLead` resolves the ticket's project from the route; another project's ticket is 404, as for every lead read. |
| Ticket agent | `"GetTicketTrace": "ticket:read"`. The route's ticket must match the token's subject, so another ticket is 403. A released retro session has no access, as for every read but `submitRetro`. |

The handler calls `store.Trace(ctx, id, query)`:

1. It reads the ticket, archived or not, and returns `ErrNotFound` for a
   missing one.
2. It applies `checkProjectScope`.
3. It flushes the recorder (2 s budget, immediate when nothing is queued)
   and reads the spans.

A disabled recorder returns `tracing.ErrUnavailable`, which `storeError`
maps to 503. The worker sees spans of other actors on its own ticket (the
reviewer's findings, the lead's messages): their IDs and outcomes, never
bodies. Workers can already read the questions, messages and reviews of
their ticket.

## CLI

```text
agency ticket trace [--since TIME] [--errors] [--all] [--server URL] [-o json] ID
```

**Fetching.** The CLI fetches every page (`limit=5000`) and builds the tree
from `parent_span_id`. Spans whose parent is not in the result are shown as
roots, marked `(parent outside the selection)`.

**Flags:**

- `--since` takes an RFC 3339 time or a duration such as `2h` or `7d`. It
  reuses `parseSince` from `project retro list` and is passed to the server.
- `--errors` shows only spans with status `error`, plus their ancestors for
  context. With `--since`, an error span's ancestors may lie outside the
  window: the server's filter (`end_time IS NULL OR end_time >= since`)
  drops a parent that ended before `since`. For each error span whose
  parent is missing, the CLI fetches that span's whole trace with
  `trace_id=...` and no `since`, and takes the ancestors from it.
  - Each trace is fetched once.
  - Since ticket 40 that trace is usually the whole ticket's, a few hundred
    spans; for older tickets it is one short operation.
  - Without `--errors`, spans whose parent is missing are shown as roots,
    as described above.
- `--all` disables folding (below). Flags do not change in ticket 40;
  `docs/cli.md` is regenerated only if the help text changes.
- `-o json` prints one `TicketTrace` with every page's spans and no
  `next_page_token`. Markdown is the default, as for other commands.

**Markdown output.** YAML front matter (`kind: ticket_trace`, `ticket_id`,
`spans`, `running`, `errors`), then a heading and one fenced `text` block with
the tree. Lines are grouped under a date line when the UTC day changes.
Ticket 35's example, one trace per operation (still what tickets dispatched
before ticket 40 print):

```text
## 2026-11-13
20:06:56.045      14ms  ok   POST /api/v1/tickets · createTicket · project/agency/lead/lead (project_lead) · 201
20:06:56.047       9ms  ok   └─ ticket.create · project=agency workflow=feature stage=backlog
20:07:02.310     38.2s  ok   POST /api/v1/tickets/35/dispatch · launchDispatch · project/agency/lead/lead (project_lead) · 201
20:07:02.312     37.9s  ok   └─ dispatch · dispatch=6NH2KQ agent=ticket-owner status=launched
20:07:02.400      1.2s  ok      ├─ paseo.workspace.create · host=srv_N9Ki workspace=wks_fc74
20:07:03.650     35.1s  ok      ├─ paseo.agent.create · agent=619ca22d
20:07:38.800      40ms  ok      ├─ ticket.claim · agent=ticket-owner
20:07:38.850     1.41s  ok      └─ paseo.agent.message · agent=619ca22d behavior=steer
20:09:10.002        0s  ok   agent.state · ticket-owner running (was initializing)
20:31:40.120    4m02s   err  POST /api/v1/tickets/35/transitions · transitionTicket · project/agency/ticket/35/agent/ticket-owner (project_agent) · 422
20:31:40.125    4m02s   err  └─ ticket.transition · implement → review
20:31:40.130    4m02s   err     └─ transition.attempt · attempt=6NH2KQ status=failed
20:31:41.020     3.40s  ok         ├─ transition.check · test · exit 0
20:31:44.420    3m58s   err        └─ transition.check · integration · exit 1
                                       ✗ check "integration" failed: exit code 1
20:40:00.000      ×58   ok   pull_request.poll · example/repo#7 unchanged (20:40–21:37, 58 polls)
21:38:00.010      1.9s  ▶    transition.check · integration · running for 1.9s
```

With one trace per ticket (ticket 40), the same ticket prints as the
ticket, its stages and turns, with each turn's agent states on one line under
it:

```text
## 2026-11-13
20:06:56.045      14ms  ok   POST /api/v1/tickets · createTicket · project/agency/lead/lead (project_lead) · 201
20:06:56.047       9ms  ok   └─ ticket.create · project=agency workflow=feature stage=backlog
20:07:02.300  ▶ 1h31m   ▶    ticket · #35 Record a trace of everything Agency does for a ticket
20:07:02.300     51.4s  ok   ├─ ticket.stage · stage=backlog end=transition to=implement
20:07:02.310     38.2s  ok   │  ├─ POST /api/v1/tickets/{id}/dispatch · launchDispatch · project/agency/lead/lead (project_lead) · 200
20:07:02.312     37.9s  ok   │  │  └─ dispatch · dispatch=6NH2KQ agent=ticket-owner status=launched
20:07:02.400      1.2s  ok   │  │     ├─ paseo.workspace.create · host=srv_N9Ki workspace=wks_fc74
20:07:03.650     35.1s  ok   │  │     ├─ paseo.agent.create · agent=619ca22d
20:07:38.800      40ms  ok   │  │     ├─ ticket.claim · agent=ticket-owner
20:07:38.850     1.41s  ok   │  │     └─ paseo.agent.message · agent=619ca22d behavior=steer
20:07:38.810     14.9s  ok   │  └─ agent.turn · agent=ticket-owner start=dispatch end=stage_ended
20:07:38.810                 │     │  states: initializing 2.1s · running 12.8s
20:07:53.600      30ms  ok   │     └─ POST /api/v1/tickets/{id}/transitions · transitionTicket · …/agent/ticket-owner (project_agent) · 200
20:07:53.700  ▶ 1h30m   ▶    └─ ticket.stage · stage=implement
20:07:53.700  ▶ 1h30m   ▶       └─ agent.turn · agent=ticket-owner start=stage
20:07:53.700                       │  states: running 23m40s · idle 5s · running ▶ 1h06m
20:31:40.120    4m02s   err        ├─ POST /api/v1/tickets/{id}/transitions · transitionTicket · …/agent/ticket-owner (project_agent) · 422
20:31:40.125    4m02s   err        │  └─ ticket.transition · implement → review
20:31:40.130    4m02s   err        │     └─ transition.attempt · attempt=6NH2KQ status=failed
20:31:41.020     3.40s  ok         │        ├─ transition.check · test · exit 0
20:31:44.420    3m58s   err        │        └─ transition.check · integration · exit 1
                                   │           ✗ check "integration" failed: exit code 1
21:38:00.010      1.9s  ▶          └─ transition.check · integration · running for 1.9s
```

How each line is built:

- The duration column shows `▶` and the elapsed time for running spans. A
  failed span shows its message on the next line, prefixed `✗`.
- After the name come the span's key attributes, chosen per span name from a
  fixed display list, with long IDs shortened. JSON output has everything.
  (Ticket 40) The display list gains `ticket` (`#ID` and the title),
  `ticket.stage` (`stage`, `end`, `to`) and `agent.turn` (`agent`, `start`,
  `end`, and the handoff purpose when a handoff started it).
- (Ticket 40) **Agent states.** A turn with `agent.state` events prints one
  `states:` line under it: each state with how long it lasted until the next
  event (or the turn's end; `▶` for the current state of a running turn).
  `turn.wake` events print as `woken: question, pull_request` on the same
  line. JSON output has each event.
- (Ticket 40) **`--errors`** keeps error spans with all their ancestors, which
  are now the ticket, the stage and the turn. A turn with an `agent.state`
  event in state `error` or `missing` counts as an error line: it is kept,
  with its `states:` line.
- **Folding.** (Adapted by ticket 40.) Consecutive sibling `pull_request.poll`
  spans of the same PR, under the same parent (roots, or one turn or stage),
  with the same status, the same outcome or error message and no children,
  fold into one `×N` line with their time range. That folds ticket 35's
  routine polls of old tickets, and repeated failed polls under a turn while
  GitHub is down. `--all` prints each.

`agency ticket show` does not change. The stage guidance agents receive does not
mention the trace: the CLI reference and the docs do. Changing what agents
are told would need the real-model E2E suite. A later ticket can add the
mention if workers turn out to need it.

## Board

(Ticket 40.) The board's Trace section
([board-ticket-trace-design.md](board-ticket-trace-design.md),
`plugins/paseo-agency-ui/client/trace.tsx`, `shared/trace.ts`) already builds
the tree from parent IDs, so nested data needs no new data path. Small changes
keep it usable when a ticket is one root instead of one row per operation:

- **Expansion.** `autoExpanded` also opens every `ticket` and `ticket.stage`
  span, so the section shows the ticket, its stages and their turns at once
  instead of a single collapsed row. Turns stay collapsed unless an error or a
  running span lies below them, as before. The reader's own choice still wins.
- **Key details.** The key attribute list gains the same entries as the CLI
  (`ticket`, `ticket.stage`, `agent.turn`).
- **Bars** are already scaled to the root's extent, which is now the ticket's
  lifetime from dispatch: a turn's bar shows where it lies in the ticket.
- **Events.** Turn events (agent states, wake-ups) appear in the span details,
  which already list events. Drawing them as segments of the turn's bar is the
  time-axis view of ticket 41.
- **Folding** of routine polls stays for old tickets' root polls; new traces
  have none. Repeated failed polls under a turn are not folded on the board
  (follow-up).
- **Agent thread links** already match spans that carry a ticket agent's
  Paseo IDs, which turn spans do.

## Affected components

| Component | Change |
| --- | --- |
| `go.mod` | Direct `go.opentelemetry.io/otel`, `otel/trace`, `otel/sdk` v1.44.0. |
| `internal/tracing` (new) | Recorder, processor, writer, schema, reads, helpers, attribute keys, unit tests. |
| `internal/cli/cli.go` (`serve`) | Open the recorder from `AGENCY_SERVER_TRACE_DB_PATH` (or disable it), `store.SetTrace`, `server.WithTrace`, `monitor.OnChange(store.RecordAgentStates)`, and close the recorder after the store. |
| `internal/cli` | `ticket trace` command, usage and help text. |
| `internal/ticketoutput` | `PrintTrace`: tree, folding, error filter. |
| `internal/server` | Request span middleware, `GetTicketTrace` handler, auth maps, `ErrUnavailable` → 503. |
| `internal/tickets` | `SetTrace` and `Trace`. Spans in create, edit, archive, delete, claim, attachments, transitions, verification, gates, approvals, reviews, handoffs, questions, messages, lead delivery, retros, PR flow, observe and reminders, and dispatch. `RecordAgentStates`. Migration 18 and `trace_parent` writes and reads. |
| `internal/server/dispatch.go`, `dispatch_reconcile.go` | `dispatch` and `dispatch.reconcile` spans. Record the errors that are dropped today. |
| `internal/agentruntime` | Client spans around Paseo SDK requests; `transition.check` spans in `runTerminalCheck`. |
| `internal/agentstate` | `Change`, `OnChange`, change collection in `Refresh`. |
| `internal/github` | `rateLimit` in the batch query; `Result.Requests` and `Result.RateLimit`. |
| `openapi/openapi.yaml`, `internal/api`, board client | `getTicketTrace` and schemas; regenerated. |
| `internal/apimapping` | Span mapping. |
| `integration/testdata/fake-gh` | Answer `rateLimit` when asked. |

Ticket 40 changes:

| Component | Change |
| --- | --- |
| `internal/tracing` | Trace schema version 2 (`durable`); the interrupt sweep skips durable spans; `DurableSpan`, `NewTicketTrace`, `Child`, `Publish`, `AddEvent`, `RunningDurable`, `Interrupt`; `StartDeferred` and `Discard` in the processor; writer records for durable starts, ends and events. Unit tests. |
| `internal/tickets` (new `trace_spans.go`) | Migration 20 (`ticket_trace_spans`); the span log carried in the context and published after commit; `OpenTicketTrace`, `TraceParent`; durable span changes in `Claim`, `executeHandoff`, `queueHandoff`, `queueReviewHandoff`, the three stage-change sites, `archive` and `Delete`; `turn.wake` events in collaboration, approval and pull-request deliveries; `RecordAgentStates` writes events; the startup repair in `SetTrace`; deferred delivery spans after the tenth attempt; `pull_request.poll` as a deferred span under the stage agent's turn with item and round events (`syncItems` reports item changes); `pull_request.remind` under the turn. |
| `internal/server/trace.go` | The middleware opens the ticket trace for the four operations and starts request spans under `TraceParent` with `Continue`. Merged with ticket 39's status rule. |
| `internal/ticketoutput/trace.go` | Display list for the new spans, the `states:` line, `--errors` with turn error states, sibling folding of polls. |
| `plugins/paseo-agency-ui/shared/trace.ts` | `autoExpanded` opens `ticket` and `ticket.stage`; key details for the new spans. |
| `openapi/openapi.yaml` | No change: the trace stays a flat list with parent IDs, and the new spans and events use the existing schema. |
| Project YAML, environment variables, CLI flags | No change. |

## Documentation

- `docs/ticket-traces.md` (new guide, added to `docs/site/build.mjs` under
  Guides): what is traced, how to read `agency ticket trace`, who can read it,
  errors and running spans, storage, and the volume and absence of pruning.
- `docs/features.md`: a "Ticket trace" section, and the boundary that the
  trace starts with this version and has no retention yet.
- `docs/index.md` (the capabilities table and "Start here") and `README.md`
  (if it lists guides).
- `docs/environment.md`: `AGENCY_SERVER_TRACE_DB_PATH`.
- `cmd/agency-docs/main.go`: the environment table, then `docs/cli.md` via
  `mise run docs:generate`.
- `docs/operations.md`: back up both files; the trace file can be removed
  while Agency is stopped; expected growth.
- `docs/api.md`: the endpoint index is generated from the spec; check that
  the build picks it up.
- `docs/workflows.md`: a short "Inspect what Agency did" pointer.

Ticket 40 updates:

- `docs/ticket-traces.md`: the hierarchy (ticket, stages, turns, operations)
  with an example tree, turn start and end in plain words, agent states on
  turns, which polls are recorded, parenting of the admin's and lead's
  operations, restarts, old tickets, and the new growth numbers; the board
  paragraph on expansion and folding.
- `docs/operations.md`: the growth numbers (about 150–500 spans per ticket,
  no daily poll growth) and that deleting the trace file loses history but
  the open spans reappear from the main database.
- `docs/features.md`: the "Ticket trace" paragraph (one tree per ticket, no
  routine polls, about 1 MB per open PR per day removed).
- `docs/board-ticket-trace-design.md`: a note that ticket 40 expands the
  ticket and its stages by default.
- `docs/cli.md`: regenerated with `mise run docs:generate` only if the help
  text of `agency ticket trace` changes (for example its mention of folding).

`mise run docs:check` validates links.

## Test plan

### Unit tests: `internal/tracing`

- **Running span.** A started span is stored with `end_time` NULL after
  `Flush`. Ending it fills `end_time`, status, attributes added after the
  start, and events.
- **Round trip.** Nanosecond times; every attribute type including arrays;
  events and links.
- **Ticket propagation.**
  - Children of `Root` inherit the ticket.
  - A span started without a ticket and given one by `SetTicket` is written
    at end.
  - A span that never gets a ticket is not written.
- **Continue.** A valid `traceparent` produces a child with the same trace
  ID. An empty or invalid one produces a root.
- **Reads.**
  - Ordering by start time, with a deterministic tie-break.
  - `since` includes spans running at or ended after `since`.
  - Paging covers every span exactly once, including ties on `start_time`.
  - `trace_id` restricts a read to one trace of the ticket, with and without
    `since`.
- **Flush.** `Flush` returns at once when nothing is queued, even with a
  stalled writer. It waits only for records queued before the call.
- **Deletion.** `DeleteTicket` removes the spans; records queued afterwards
  for that ticket are dropped. `KeepTickets` removes orphans.
- **Restart.** Reopening marks running spans interrupted, with
  `agency.interrupted` and status error.
- **Back-pressure.** A full queue drops records without blocking: `Start`
  and `End` return immediately with a stalled writer.
- **Storage errors.** With a trigger that raises on insert or a closed
  database, recording returns no error, logs, and later batches still try.
- **Disabled.** `Disabled(err)` records nothing, and `Spans` returns
  `ErrUnavailable`.
- **Concurrency.** Spans from many goroutines, run with `-race`.

### Unit tests: `internal/tickets`

These use a recorder in the test's temp directory and the existing fakes
(check runner, handoff executor, GitHub host).

- **Store operations.**
  - Create, edit, archive and delete produce their spans.
  - Delete removes the trace.
  - A transition with verification records `ticket.transition` →
    `transition.attempt` → review plan and gates.
  - `handoff.queue` stores `trace_parent`, and a failing then succeeding
    executor records two `handoff.deliver` spans under it: `error` with
    `retry` and the backoff, then `ok` `sent`.
- **Approval wake-up, lead notification and PR poll.**
  - Approval wake-up and lead notification deliveries continue their
    producer's trace.
  - The eleventh attempt of a failing question delivery starts a new root
    linked to the producer span with `agency.link.reason=retry`.
  - A PR poll with a failing fake host records `pull_request.poll` with
    status error, `poll_failures` and `next_poll_at`.
  - A poll that changes nothing records an `ok` span with outcome
    `unchanged`.
- **Agent state.** `RecordAgentStates` maps agent IDs to tickets and ignores
  leads.
- **Storage failure.** With the recorder's database broken (a trigger that
  aborts every insert), `Create`, `TransitionAs` and handoff delivery still
  succeed.
- **Migration.** Version 17 → 18 adds `trace_parent` with `''`, and the
  migration tests that rebuild older schemas still reach 18.

### Unit tests: `internal/agentstate`, `internal/github`, `internal/server`, `internal/cli` and `internal/ticketoutput`

- **`internal/agentstate`.** `OnChange` receives first observations and
  changes, not unchanged ticks, and runs outside the lock.
- **`internal/github`.** The batch query asks for `rateLimit`. `Requests`
  counts pagination calls. A rate-limit error fills `RateLimit.ResetAt`.
- **`internal/server`.**
  - A mutation records a server span with actor, role, operation, status
    code and error message.
  - GET requests and denied requests record nothing.
  - `createTicket` gets the new ticket ID.
- **`internal/server` authorization.**
  - The admin reads any ticket's trace.
  - A lead reads its own project's tickets and gets 404 for another
    project's.
  - A worker reads its own ticket and gets 403 for another.
  - A disabled recorder gives 503.
- **`internal/cli` and `internal/ticketoutput`.**
  - Tree rendering: nesting, ordering, running spans, error lines.
  - Orphan marking, poll folding and `--all`, `--errors` with ancestors.
  - `--since` parsing, paging through several pages, and `-o json`.
  - `--errors --since` with an error whose parent ended before the window:
    the CLI fetches that trace once by `trace_id` and prints the ancestors.

### Integration specs (`integration/`)

1. **End-to-end trace.** A lead-free project, with these steps:
   - create;
   - dispatch;
   - a transition with a passing check and an agent review: review round,
     reviewer approval, then a second transition that reuses the checks;
   - a worker question answered by the admin;
   - archive.

   `agency ticket trace ID -o json` asserts the following:
   - **Each operation's span and parent:**
     - API request spans, with actor and role;
     - `ticket.create`, `dispatch` with `paseo.workspace.create`,
       `paseo.agent.create` and `paseo.agent.message`;
     - `transition.attempt` with `transition.check`, `review.plan` and
       `handoff.queue`;
     - `handoff.deliver` under the queue span;
     - `review.submit`;
     - `question.ask` and `question.answer` with the answer's
       `handoff.deliver`;
     - `ticket.archive` with `paseo.workspace.archive`;
     - `agent.state` changes.
   - **Start-time order** of the roots.
   - **Durations:** every ended span has `end_time >= start_time`.
   - **Statuses** of all spans.
   - **Paseo IDs:** agent spans carry `agency.paseo.host.id`,
     `agency.paseo.workspace.id` and `agency.paseo.agent.id` matching the
     ticket's agent.

   The Markdown output also contains the tree lines.
2. **Error spans.**
   - A failing check gives a `transition.check` with status error and
     `exit code`.
   - A handoff delivery fails while the Paseo proxy is in `drop-down` mode
     (`Label("paseo-proxy")`) and succeeds after the mode returns to `pass`:
     two `handoff.deliver` spans, the first `error` with outcome `retry`.
   - A GitHub poll of a PR missing from the fake `gh` state gives
     `pull_request.poll` with status error and the `gh` message.
3. **Running check.** A check that waits for a marker file shows as a
   `transition.check` without `end_time` (and `▶` in Markdown) while it
   waits. It ends after the spec writes the file.
4. **Authorization.**
   - The worker token reads its own ticket's trace.
   - The worker gets 403 for another ticket.
   - The lead of another project gets 404.
   - The admin reads both.
5. **Restart** (`Label("restart")`).
   - Spans recorded before an Agency restart are still returned after it.
   - A check running across the restart shows as interrupted.
   - Deleting the ticket makes `GET .../trace` 404.
6. **Storage failure** (`Label("restart")`).
   - The spec replaces the trace file with a directory (`rm -f
     /tmp/agency-trace.db*; mkdir /tmp/agency-trace.db`) and restarts Agency.
   - Creating, dispatching and transitioning a ticket work.
   - `GET .../trace` returns 503.
   - Runtime write errors are covered by the unit tests: they cannot be
     injected into a running container without a test hook.

Board: `mise run ui:test:e2e` runs because the regenerated client
changes, though no board code changes.

### Ticket 40 tests

Unit tests, `internal/tracing`:

- **Durable spans.** `Publish` of an open span stores a running row with
  `durable = 1`; publishing it ended fills `end_time`, status and end
  attributes and keeps its events; an end published without a stored start
  creates the complete row; publishing the same state twice is harmless.
- **Events.** `AddEvent` appends in order to a running durable span; an event
  enqueued after the end record but timed before the end is kept, one timed
  after it is refused; events beyond 512 and events for a deleted ticket are
  dropped.
- **Restart.** Reopening the file interrupts running ordinary spans and leaves
  running durable spans running. `RunningDurable` lists them; `Interrupt`
  ends one as interrupted.
- **Deferred spans.** A deferred span is not stored while running; ending it
  stores the whole span; a discarded one stores nothing; children of a
  recorded deferred span keep their parent ID.
- **Migration.** A version 1 file gains `durable` with 0 on existing rows; a
  version 3 file is refused.
- **Concurrency.** Durable records, events and SDK spans from many goroutines
  under `-race`, and `Flush` covers durable records.

Unit tests, `internal/tickets` (recorder in a temp directory, existing fakes):

- **Migration 19 → 20** creates `ticket_trace_spans`; the tests that rebuild
  older schemas still reach 20; a version 21 database is refused.
- **Opening.** `OpenTicketTrace` opens a root and a backlog stage for an
  undispatched backlog ticket once; it does nothing for a ticket with a root,
  past the backlog, archived or without a project.
- **Turn rules**, each asserting rows and published spans:
  - a dispatch claim moves the ticket into its first stage (the backlog stage
    ends `dispatched`) and opens a `dispatch` turn under that stage, linked to
    `ticket.claim`;
  - a transition to a stage with the same agent ends the turn
    (`stage_ended`) and the stage (`transition`, `to`), and opens the next
    stage and a `stage` turn for the same session;
  - a transition to a stage with another agent opens the stage without a
    turn; delivering the handoff opens a `handoff` turn linked to the
    `handoff.deliver` span; a failed then retried delivery opens one turn;
  - a `review_request` queued by the stage agent's attempt ends its turn
    (`handed_on`); the reviewer's delivery opens the reviewer's turn; its
    submission ends it; the `review_result` delivery opens the developer's
    next turn;
  - a pull-request wake-up, an answer, a message and an approval wake-up to
    the agent of an open turn add `turn.wake` and open no turn;
  - a waiting outcome (the PR watch or a round, a pending human gate, an
    escalated review) ends the requesting agent's turn with
    `waiting_for_pull_request`, `waiting_for_human` or
    `waiting_for_review_decision` and opens one `ticket.wait`; a repeated
    outcome opens none; an admin's request ends no turn;
  - the next wake-up (check failure, message, approval) ends the wait
    (`wakeup`) and opens a `wakeup` turn with its reason; the gate decision
    ends an approval wait (`approved`), the last finding decision a review wait
    (`decided`); the merge, a transition and archiving end the wait with the
    stage or ticket;
  - a claim replacement ends the turn with `replaced`;
  - a transition into the terminal stage ends turn, stage and root (`done`);
    archiving ends them (`archived`); deleting removes the rows.
- **Parenting.** `TraceParent` returns the turn for the agent with a matching
  name and session, the stage for a stale session, the admin and the lead,
  the root after done, and `''` for a ticket without a root.
- **Agent state.** `RecordAgentStates` adds an `agent.state` event to the open
  turn of the agent, records nothing for a session without a turn on a rooted
  ticket, and records the legacy root span for a ticket without a root.
- **Polls.** With the fake GitHub host: an unchanged poll stores nothing; a
  failing check stores a `pull_request.poll` under the open wait with
  a `pull_request.item` event and, when the round opens, a
  `pull_request.round_opened` event and the wake-up's `handoff.queue` child;
  a failing host stores an error poll; a merge stores a poll with
  `pull_request.merged` and ends the stage (`merged`) and the root.
- **Delivery retries.** Attempts 11 and later of a failing question delivery
  are stored only when the error message changes, under the producer.
- **Restart repair.** With a recorder whose writer is stopped before the end
  records of a stage change are written: after reopening, the old stage and
  turn end with the row's end time and the new ones are running. A running
  durable span without a row is interrupted.
- **Failure.** With a trigger that aborts inserts into `ticket_trace_spans`,
  dispatch claims, transitions and archives still succeed.

Unit tests, `internal/server`: the middleware opens the ticket trace for
`launchDispatch` on an undispatched backlog ticket and parents the request
under the backlog stage; an agent's request is a child of its turn, an admin's
and a lead's of the stage; a ticket without a root still gets a root request
span.

Unit tests, `internal/ticketoutput` and `internal/cli`: the tree of a ticket
with stages and turns, the `states:` line with durations and a running state,
`turn.wake` on it, `--errors` keeping the ticket, stage and turn above an
error and a turn with an `error` state, sibling folding of repeated failed
polls under a turn, and a mixed trace (pre-dispatch roots and the ticket root)
in start order.

Board unit tests (`shared/trace.test.ts`): `autoExpanded` opens `ticket` and
`ticket.stage` spans; key details of the new spans; folding still works on
old root polls.

Integration specs (`integration/`):

1. **One hierarchy from dispatch to done.** A project whose workflow has a
   stage with a command check and an agent reviewer, then a pull-request
   stage (the setup of "looks after a pull request through failed CI …",
   extended with the reviewed stage), then done. The ticket is dispatched,
   the developer transitions with the check passing, the reviewer files a
   finding and submits changes requested, the developer replies and
   transitions again, the reviewer approves, the developer transitions into
   the pull-request stage, opens the PR, the fake `gh` reports a failing CI
   check, the developer pushes a fix and submits the round, and the fake `gh`
   merges the PR. `agency ticket trace ID -o json` asserts:
   - exactly one span named `ticket`, with no parent, and every span from the
     dispatch request on in its trace; the create request is an earlier,
     separate trace;
   - `ticket.stage` children of the root for `backlog`, the reviewed stage and
     the pull-request stage, in order, all ended, with `end_reason` and `to`;
     no stage span for done;
   - `agent.turn` children of each stage with the agent names and
     `start_reason`s of the rules (`dispatch`, `stage` or `handoff`,
     `review_request`, …) and the Paseo IDs of the ticket's agents;
   - the developer's `POST …/transitions`, its `ticket.transition`,
     `transition.attempt` and `transition.check` under the developer's turn;
     the reviewer's finding and submit requests under the reviewer's turn;
   - the admin's or lead's requests (the dispatch, and an answer to a question
     the developer asks during the pull-request stage) under the stage span;
   - no `pull_request.poll` with outcome `unchanged`, and no root
     `pull_request.poll` or `agent.state` spans; a `pull_request.poll` under
     the developer's pull-request turn with a `pull_request.item` event for the
     failing check, and one with `pull_request.merged`;
   - `agent.state` events on turns;
   - the root, every stage and every turn ended, the root with
     `end_reason=done`.
   The Markdown output contains the `ticket`, `ticket.stage` and `agent.turn`
   lines and a `states:` line.
2. **Restart in the middle of a stage** (`Label("restart")`). Dispatch a
   ticket, transition into a stage, read the trace and note the root, stage
   and turn span IDs (running). Restart Agency. The same IDs are still running and
   not interrupted. The agent's next request is a child of the same turn.
   Transition on: the old stage and turn end with `stage_ended` and
   `transition`, a new stage opens under the same root. Take the ticket to done:
   the root ends.
3. **Existing trace specs**, updated: "traces a ticket from creation through
   dispatch, a check, a question and the archive" now asserts the root, the
   stages and the turn, the question under the agent's turn and the admin's
   answer under the stage, `agent.state` events instead of roots, and the
   archive ending the root (`archived`); "traces a failed GitHub poll" finds
   the error poll under the stage agent's turn; "keeps the trace across a
   server restart …" also checks that the open durable spans are not
   interrupted while a running check is.

Board browser tests (`mise run ui:test:e2e`): the folded-polls spec is
replaced by one that opens a dispatched ticket's trace and sees the ticket,
its stage and the agent's turn expanded without clicking; the existing trace
spec still finds the failed check and the running check through the deeper
nesting.

## Known gaps

- Busy-recipient skips of deliveries and agent-state monitor ticks without a
  change are not traced.
- Operations outside the ticket scope are not traced: project apply (which
  also cancels reviews and queues handoffs), lead sessions, retro notices,
  and database errors that occur before a row identifies the ticket.
- Spans dropped because the queue was full are lost. A dropped end leaves a
  span running until the next restart interrupts it.
- An interrupted span's duration includes the downtime.
- There is no backfill for activity before this change, and no retention.
- (Ticket 40) A durable span change whose trace record is dropped (full queue)
  is repaired only at the next start. A ticket whose root could not be opened
  keeps per-operation traces for its life. Observations of an agent between
  its handoff and the next turn are not recorded. Operations after the root
  ended are children of an ended root.
- (Ticket 43) Only a transition's waiting outcome or an escalated review ends
  a turn at a human hand-off. An agent that asks a question keeps its turn
  open while the question waits, also when it is escalated to the admin; no
  `ticket.wait` opens, and the answer is a `turn.wake` event on that turn.
  Wait spans whose trace record was dropped are repaired only at the next
  start, like the other durable spans.
