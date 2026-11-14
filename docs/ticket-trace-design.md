# Ticket trace design

Status: implemented. This document describes how AWF records a trace of
everything it does for a ticket, in an OpenTelemetry-compatible span model
stored in SQLite. The admin, the ticket's project lead and the ticket's own
worker read it as one ordered tree with `awf ticket trace ID`.

## Implementation notes

Differences between this design and what shipped:

- **Ticket propagation.** `tracing.Start` copies `awf.ticket.id` from the parent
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
  to `slog`). The poll span's `awf.pull_request.outcome` shows what a poll did
  (`merged`, `round_opened`, a new watch status or `unchanged`).
- **Canceled deliveries.** A handoff, lead notification or approval wake-up that
  is canceled as stale records a span only for the approval wake-up.

## Problem

What AWF did for a ticket, who asked for it, when, how long it took and what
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

- Every operation AWF performs for a ticket is a span with trace ID, span ID,
  parent span ID, name, kind, start and end time, status and message, typed
  attributes, events and links. Spans in progress are stored and shown as
  running.
- The model is the OpenTelemetry span model (W3C IDs, nanosecond times,
  semantic convention attribute names), so a later OTLP exporter maps stored
  rows without changing what is recorded.
- One small Go API (`internal/tracing`) records spans for every caller.
- Recording never fails, blocks or rolls back the traced operation.
- `GET /api/v1/tickets/{id}/trace` and `awf ticket trace ID` show the trace
  to the admin, the project's lead and the ticket's worker.
- Deleting a ticket deletes its trace. Archiving keeps it.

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
2. **One trace per operation, keyed by ticket.** Every span belongs to exactly
   one ticket (`ticket_id` column, `awf.ticket.id` attribute). Each API
   request, background delivery, poll or state change starts a trace. Work
   queued in a durable row (a handoff, an approval wake-up, a lead
   notification, a dispatch) stores the W3C `traceparent` of the span that
   queued it. Its later deliveries continue that trace as children, so a
   transition and the handoff deliveries it caused stay one subtree. The
   ticket's trace is all its spans, ordered by start time.
3. **Read API and CLI.** A flat, paged list of spans with parent IDs, ordered
   by start time. The CLI builds the tree, folds repetitive GitHub polls, and
   can filter by time and errors.

### Alternatives considered

- **One trace per ticket under a root ticket span.** The tree would come for
  free: every span would descend from one root. But the root lives for days
  and stays open across restarts. Trace backends expect traces of seconds to
  minutes: Jaeger and Tempo show a trace only once its root arrives, and
  their search and retention windows are per trace. A PR stage open for a
  week would add about 10,000 polls to one trace. The open root would also
  have to survive restarts, which no in-process span does. Grouping by
  `awf.ticket.id`, an indexed column here and a searchable attribute in every
  backend, gives the same "everything for this ticket" view with short
  traces.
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
| `ticket_id` | integer | The ticket the span belongs to. Exported as `awf.ticket.id`. |
| `name` | text | Low-cardinality operation name, `area.operation` (see [Traced operations](#traced-operations)). HTTP server spans use `{method} {route}`. |
| `kind` | `internal`, `server`, `client`, `producer`, `consumer` | OTel `SpanKind`. |
| `start_time`, `end_time` | integer Unix nanoseconds | `end_time` is NULL while the span is running. |
| `status` | `unset`, `ok`, `error` | `ok` once AWF ends a span that succeeded. `unset` only while running, or for spans ended without a verdict. |
| `status_message` | text | The error message for `error`, at most 4 KiB. |
| `attributes` | typed key-values | `string`, `int` (int64), `double`, `bool` and arrays of each. |
| `events` | list of name, time, attributes | Point-in-time facts inside a span, for example `checks.reused`. |
| `links` | list of trace ID, span ID, attributes | See [Links](#links). |

Status rules:

- A span ends with `ok` when its operation succeeded. It ends with `error`
  and the error message only when AWF or something it depends on failed: a
  failing check, a failed verification attempt, a 5xx answer, a failed Paseo
  call, delivery or GitHub request. AWF is the application here, so it sets
  `ok` itself, as the OTel specification allows for applications.
- HTTP server spans follow the HTTP semantic conventions: 5xx answers end with
  `error` and `error.type` set to the status code; 4xx answers leave the
  status unset, set no `error.type` and keep `http.response.status_code`. The
  response message is recorded as `awf.response.message`, so the reason stays
  visible. This covers 400, 403 and 404 too: they are the caller's problem,
  not a failure of AWF. A transition answers 422 while it waits for review, a
  human or a pull request and 409 when it is refused (for example while AWF is
  delivering a message to the agent); these are routine outcomes of the
  workflow, not failures.
- `ticket.transition` records its outcome in `awf.transition.outcome`:
  `passed`, `waiting_for_review`, `waiting_for_human`,
  `waiting_for_pull_request`, `refused` or `failed`. Waiting ends `ok`, a
  refusal (an error the API maps to 4xx) ends with the status unset and
  `awf.response.message`, and `failed` ends `error`.
- A span for any other outcome that is not a failure (a delivery skipped
  because the handoff became stale) ends `ok`, with the outcome in an
  attribute.
- Other request-driven domain spans (`ticket.edit`, `message.send`,
  `question.*`, `review.*`, ...) still end `error` when the store refuses with
  a 4xx error; only transitions use the refusal rule so far.

### Attribute conventions

Where OpenTelemetry has a semantic convention, AWF uses it:

| Attribute | Used on |
| --- | --- |
| `http.request.method`, `http.route`, `url.path`, `http.response.status_code` | API request spans. |
| `process.command_line`, `process.working_directory`, `process.exit.code` | Check spans. |
| `server.address` | Paseo client spans (the configured daemon endpoint), GitHub poll spans (`api.github.com`). |
| `graphql.operation.type` | GitHub poll spans (`query`). |
| `error.type` | Every span with status `error`: a short, low-cardinality class such as `timeout`, `canceled`, `conflict`, `not_found`, `forbidden`, `rate_limited`, `paseo_unavailable`, `exit_code`, the HTTP status code for API spans, or `_OTHER`. |

AWF-specific attributes use the `awf.` prefix:

| Attribute | Type | Meaning |
| --- | --- | --- |
| `awf.ticket.id` | int | The ticket (stored in its own column; see the OTLP mapping). |
| `awf.project`, `awf.workflow`, `awf.stage` | string | Ticket context where relevant; `awf.stage` is the stage when the operation ran. |
| `awf.actor`, `awf.actor.role` | string | Authenticated subject and role (`admin`, `project_lead`, `project_agent`) of an API request. |
| `awf.operation` | string | OpenAPI operation ID of an API request, for example `transitionTicket`. |
| `awf.agent.name` | string | Named agent from the project (`developer`, `reviewer`). |
| `awf.paseo.host.id`, `awf.paseo.workspace.id`, `awf.paseo.agent.id` | string | Paseo identity of the agent session or workspace an operation used. Set on every span that acts on an agent session or workspace. |
| `awf.dispatch.id`, `awf.attempt.id`, `awf.handoff.id`, `awf.approval.id`, `awf.review.id`, `awf.pull_request.id`, `awf.question.number`, `awf.message.number`, `awf.retro.number`, `awf.attachment.id` | string or int | IDs of AWF records, so a span refers to the record instead of copying it. |
| `awf.transition.from`, `awf.transition.to` | string | Stages of a transition. |
| `awf.check.name`, `awf.check.index`, `awf.check.status`, `awf.check.timeout_ms` | string, int | Check identity in the attempt's definition, its result status (`passed`, `failed`, `timed_out`, `canceled`, `error`) and effective timeout. |
| `awf.delivery.attempt`, `awf.delivery.outcome`, `awf.delivery.next_attempt_at`, `awf.delivery.backoff_ms` | int, string | Delivery attempt number (the row's `attempts` after the lease), outcome (`sent`, `retry`, `failed`, `canceled`) and when it is retried. |
| `awf.handoff.purpose`, `awf.handoff.from`, `awf.handoff.to` | string | The handoff's purpose and agent names. |
| `awf.review.round`, `awf.review.verdict`, `awf.review.plan`, `awf.finding.number`, `awf.finding.severity`, `awf.finding.action`, `awf.finding.decision` | | Review details; never finding bodies. |
| `awf.pull_request.repository`, `awf.pull_request.number`, `awf.pull_request.round`, `awf.pull_request.outcome`, `awf.pull_request.poll_failures`, `awf.pull_request.next_poll_at` | | PR watch details. |
| `awf.github.requests`, `awf.github.batch_size`, `awf.github.rate_limit.remaining`, `awf.github.rate_limit.cost`, `awf.github.rate_limit.reset` | int, string | Cost of a poll: `gh` invocations serving this PR's batch, PRs per batch, rate limit after the batch. |
| `awf.agent.state`, `awf.agent.previous_state`, `awf.agent.permissions_pending`, `awf.agent.state_detail` | string, bool | Observed agent state change. |
| `awf.interrupted` | bool | Set when AWF closed a span left running by a stopped process. |

Never recorded: tokens, signing material, message, question, answer, retro
and finding bodies, prompts, check output, attachment content. A check span
refers to its verification record (the attempt ID is on the parent
`transition.attempt` span; the check carries `awf.check.index`)
instead of copying output; `awf ticket verification list` shows that output.

### Links

The model and the API carry links. This change records one kind:

- A transition request that attaches to a verification already running for
  the same agent and session (`attachAttempt`) does not start a new attempt.
  Its `ticket.transition` span links to the running attempt's
  `transition.attempt` span. The `attempt` struct keeps the attempt span's
  `SpanContext` for this, with the link attribute
  `awf.link.reason=attached_to_attempt`.

- A delivery attempt after the tenth (see the next section) starts its own
  trace. It links to the span that queued the work, with
  `awf.link.reason=retry`.

Other queued work continues its producer's trace as a child, so it needs no
link. A future exporter maps links unchanged.

## Ticket-to-trace mapping

A trace is one operation and everything it causes. Each of these starts a
new trace (a root span):

- an API request that changes a ticket;
- a background step that is not a continuation of stored work: a GitHub poll
  of one PR, a PR reminder pass's decision for one ticket, a dispatch
  reconciler step for one dispatch, an observed agent state change;
- a delivery of stored work whose row has no stored trace context (rows
  queued before this change or by an operation outside the ticket scope,
  such as a lead replacement that re-queues open questions);
- the eleventh and every later attempt of a delivery, linked to its producer
  (see below).

Work queued in a durable row continues the trace of the span that queued it:

```text
POST /api/v1/tickets/35/transitions          (trace A, root, server)
└─ ticket.transition                          implement → review
   └─ transition.attempt                      attempt 6NH2…  (outlives the request)
      ├─ git.snapshot
      ├─ transition.check  test               exit 0
      ├─ review.round.open round 1
      └─ handoff.queue     → reviewer         (producer; context stored on agent_handoffs.trace_parent)
         ├─ handoff.deliver attempt 1         error: Paseo is unavailable   (consumer, minutes later)
         └─ handoff.deliver attempt 2         sent
            ├─ paseo.agent.create
            └─ paseo.agent.message
```

The queued row stores the producer span's context as a W3C `traceparent`
string (`00-<trace>-<span>-01`). The consumer reads it with the row. Its span
becomes a child of the producer span through
`trace.ContextWithRemoteSpanContext`. That is the pattern OpenTelemetry's
messaging conventions describe for single-message processing. A child that
starts after its parent ended is valid OTel and common for asynchronous work.
The same holds within one process: a `transition.attempt` ends after the
request span that started it whenever the client disconnects.

The ticket's trace is every span with its `ticket_id`, ordered by start
time. The CLI shows the roots in start order under the ticket, and each
root's subtree below it.

A trace's length is bounded by its work chain: a request, its verification
(at most `workflow.MaxVerificationDuration`), and the deliveries it queued.
Most deliveries end within three attempts. Question, message and approval
wake-up deliveries are the exception: they retry forever, with backoff capped
at 64 s. An `admin_answer` notice that no lead ever reads would add one
attempt about every 64 s, indefinitely. To bound such traces:

- **Attempts 1 to 10** continue the producer's trace as children. With the
  backoff of 2, 4, 8, ... 64 s, that covers about the first six minutes.
- **Attempt 11 and later** each start a new root trace for the same ticket.
  The root links to the producer span with `awf.link.reason=retry`.

The decision depends only on the row's `attempts` counter, so it holds across
restarts. The CLI shows such a root next to its other roots. Its link line
names the operation that queued the delivery.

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
  - resource `service.name=awf`;
  - span limits: 128 attributes, 128 events, 4096 characters per attribute
    value;
  - one processor, the SQLite processor.

  `Start` uses `trace.SpanFromContext(ctx).TracerProvider()`, the OTel idiom
  for libraries. Code without a Recorder (for example `agentruntime`) records
  children whenever its caller passed a recording span, and records nothing
  otherwise.
- **Ticket propagation.** `Root` and `Continue` put the ticket ID in the
  context. `OnStart(parent ctx, span)` reads it from the context. When the
  context has no ticket, it reads the span's initial `awf.ticket.id`
  attribute. A span without a ticket at start is not written at start.
  `OnEnd` writes it if it has an `awf.ticket.id` attribute by then (set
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

## Storage

### File and configuration

- New environment variable `AWF_SERVER_TRACE_DB_PATH`. Default: the
  `AWF_SERVER_DB_PATH` value with a trailing `.db` replaced by `-trace.db`, or
  `-trace.db` appended when there is no `.db` suffix (`awf.db` →
  `awf-trace.db`, `/data/awf.db` → `/data/awf-trace.db`). The trace lands on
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
  `int` and `double` apart, which plain JSON numbers cannot. `awf.ticket.id`
  is not repeated there, because it lives in `ticket_id`.
- **`events`** is `[{"name", "time", "attributes"}]`.
- **`links`** is `[{"trace_id", "span_id", "attributes"}]`.
- **`synchronous = NORMAL`** with WAL cannot corrupt the database. It may lose
  the last batches on power loss, which is acceptable for a trace.

The read path uses `spans_ticket_start`. `spans_running` keeps the startup
interrupt sweep cheap. Later migrations follow the main store's pattern (a
`version > N` guard, one branch per version).

### Span row states

```text
            OnStart (ticket known)              OnEnd
 (none) ─────────────────────────────▶ running ─────────▶ ended (ok | error | unset)
   │                                      │
   │ OnEnd only (start dropped, or        │ process stops before OnEnd
   │ ticket assigned after start)         ▼
   └──────────────────────────────▶ ended   interrupted on next Open:
                                             end_time = open time, status error,
                                             "AWF stopped before the operation finished",
                                             awf.interrupted = true
```

- **Running.** `end_time IS NULL`. The API returns no `end_time`, and the CLI
  shows the span as running with its elapsed time.
- **Ended.** Written once by the end upsert. Ended rows are never modified
  again, except by deletion.
- **Interrupted.** `tracing.Open` runs `UPDATE spans SET end_time = ?,
  status = 'error', status_message = 'AWF stopped before the operation
  finished', attributes = json_insert(attributes, '$[#]',
  json('{"key":"awf.interrupted","type":"bool","value":true}')) WHERE end_time
  IS NULL` before the writer starts.
  - This is safe because a span lives in one process, and one AWF server owns
    the file, as with the main database.
  - The interrupted span's duration includes the downtime. The attempt and
    delivery records in the main database say what happened next: an
    attempt left running is failed by `interruptedAttempts`, and a delivery
    is retried after its lease expires.
- **A span whose end record was dropped** (queue full) stays running until the
  next restart interrupts it. Drops are logged, and the queue is sized so they
  should not happen in normal operation.

### Concurrency

- Only the writer goroutine writes. Reads use other connections of the same
  `*sql.DB` (WAL readers do not block the writer, nor the writer them).
- The main database is never touched by tracing, except for the
  `trace_parent` strings below, written in the caller's own transactions.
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
- Archiving does nothing to the trace. An archived ticket's trace stays
  readable.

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

## Volume

Estimated rows, at roughly 0.5–0.7 KB per row including the index:

| Source | Spans |
| --- | --- |
| API mutations | About 40–100 per ticket. Each transition, finding, reply, submit, question, message and upload is one request span with 1–5 children. |
| Verification | Per attempt: 1 attempt + 1 snapshot + one per check + review and gate spans. About 10–60 per ticket. |
| Handoffs and deliveries | 2–3 per handoff (queue, delivery, Paseo calls). About 20–60 per ticket. |
| Agent state changes | One per change, typically 2 per agent turn (running → idle). 50–300 per ticket. |
| Dispatch | About 10 per dispatch, plus reconciler steps while a launch is unconfirmed (at most one per 5 s, backing off to 2 min). |
| GitHub polls | One per watched PR per poll, plus children only when something changed: about 1,440 a day per open PR at the default 60 s interval. |

A ticket without a PR stage: a few hundred spans, about 0.2–0.5 MB. Each day
a PR stays open adds about 1 MB. For a project finishing 10 tickets a day
with PRs open for a day on average, the trace file grows by about 15 MB a
day, about 5 GB a year. Nothing is pruned in this change: retention is a
separate ticket, and the separate file makes it a self-contained `DELETE` and
`VACUUM` later. `docs/operations.md` states the growth and that the trace
file can be deleted while AWF is stopped without affecting tickets.

## Traced operations

Conventions in the tables:

- **Parent** is the span or trace the operation hangs under.
- **R** marks a root (new trace).
- **C(row)** marks a continuation of the context stored on that row.
- Kinds are `internal` unless stated otherwise.
- Every span ends `error` with the error message when its operation fails.

### API requests

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `{METHOD} {route}`, for example `POST /api/v1/tickets/{id}/transitions` | server | R | `http.request.method`, `http.route`, `url.path`, `http.response.status_code`, `awf.operation`, `awf.actor`, `awf.actor.role`; for a worker also `awf.agent.name`. |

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
  timestamp, and the handler runs in its context.
- The outer middleware ends the span with the status code and, for an error,
  the handler's error message.
- For `createTicket` the outer middleware sets `awf.ticket.id` from the
  created ticket.

The existing `slog.Info("authorized API mutation", ...)` line stays.

### Tickets and attachments

| Span | Parent | Attributes and notes |
| --- | --- | --- |
| `ticket.create` | request | `awf.project`, `awf.workflow`, `awf.stage`; `SetTicket` after the insert. |
| `ticket.edit` | request | Changed fields as `awf.ticket.changed` (string array of field names, not values). |
| `ticket.archive` | request | `awf.archive.forced`, `awf.retro.pending`. Children: `dispatch.abandon` for each abandoned dispatch (Paseo calls below), `paseo.workspace.archive`. The workspace archive result is `awf.workspace_archive.status`, and a failure is a child span error even when the archive succeeds overall. |
| `ticket.delete` | request | Recorded but deleted with the trace: listed for completeness. |
| `ticket.claim` | request, `dispatch`, `dispatch.reconcile`, `handoff.deliver` | `awf.agent.name`, `awf.paseo.*`, `awf.dispatch.id`, released previous agent as `awf.agent.released`. |
| `attachment.upload`, `attachment.delete` | request | `awf.attachment.id`, `awf.attachment.size`, `awf.attachment.mime`, `awf.stage`. |

### Dispatch and the reconciler

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `dispatch` | internal | `launchDispatch` request | `awf.dispatch.id`, `awf.agent.name`, `awf.dispatch.status` (`launched`, `failed`, `unconfirmed`), `awf.paseo.*` once known. Its context is stored on `ticket_dispatches.trace_parent`. |
| `paseo.project.list`, `paseo.workspace.create`, `paseo.workspace.list`, `paseo.agent.create`, `paseo.agent.fetch`, `paseo.agent.message`, `paseo.agent.cancel`, `paseo.agent.list`, `paseo.agent.archive`, `paseo.workspace.archive` | client | the operation that makes the call | `server.address`, `awf.paseo.host.id`, `awf.paseo.workspace.id`, `awf.paseo.agent.id` as known before or learned from the call, `awf.agent.name`. `paseo.agent.message` adds `awf.paseo.message.behavior` (`steer`, `queue`). |
| `paseo.connect` | client | the operation | Only recorded when dialing the daemon fails (`withPaseo`); success is part of the call span. |
| `dispatch.reconcile` | internal | C(`ticket_dispatches`) | `awf.dispatch.id`, `awf.dispatch.status` before and `awf.dispatch.outcome` after: `adopted`, `waiting`, `unconfirmed`, `abandoned`, `failed`. Children: Paseo calls, `ticket.claim`, and the previously dropped `Notify` call as `paseo.agent.message`, with its error. |
| `dispatch.abandon` | internal | `ticket.archive` or `dispatch.reconcile` | `awf.dispatch.id`. Children: `paseo.agent.list`, `paseo.agent.archive`, `paseo.workspace.archive`. |

The Paseo spans are created in `internal/agentruntime` around each SDK
request with `tracing.Start`. The ticket-scoped `ctx` reaches them through
the existing call chains. Calls made for lead sessions, and the monitor's
`FetchAgent` ticks, have no recording span in their context and record
nothing. Terminal requests inside a check (create, send, capture polls every
50–500 ms, kill) are covered by the check span and get no spans of their own.

### Transitions, checks, reviews and gates

| Span | Parent | Attributes and notes |
| --- | --- | --- |
| `ticket.transition` | `transitionTicket` request | `awf.transition.from`, `awf.transition.to`, `awf.actor`, `awf.agent.name`. For a direct move (no verification), its children are the queued handoff, retro requests and question cancellation. A 409 "verification is already running" ends it `error` with `error.type=conflict`. Attaching to a running attempt adds a link. |
| `transition.attempt` | `ticket.transition`, or `pull_request.round.submit` | `awf.attempt.id`, from, to, `awf.attempt.status` (`passed`, `failed`, `waiting_for_review`, `waiting_for_human`, `waiting_for_pull_request`), `awf.paseo.*` of the worker. Ends `error` only for `failed`. Waiting outcomes end `ok`. It runs in the detached goroutine, so it may outlive the request span. Event `checks.reused` with `awf.attempt.checks_from` when checks were skipped. |
| `git.snapshot` | attempt, `review.submit`, `pull_request.watch.start` | `awf.git.head`, `awf.git.clean`, `awf.paseo.*`. |
| `transition.check` | attempt (or `pull_request.round.submit`'s update checks) | `awf.check.name`, `awf.check.index`, `awf.check.timeout_ms`, `process.command_line`, `process.working_directory` (resolved), `process.exit.code`, `awf.check.status`, `awf.attempt.id`, `awf.paseo.*`. Started in `agentruntime.runTerminalCheck` when the check starts, so a running check is stored and shown as running. Ends `error` unless passed, with the check's error or `exit code N`, and `error.type` set to the check status (`failed` → `exit_code`). |
| `review.plan` | attempt | `awf.review.plan` (`open`, `round`, `replace`, `pass`), `awf.review.id`, `awf.review.round`. `open`, `round` and `replace` have the `handoff.queue` to the reviewer as a child. |
| `transition.gate` | attempt | `awf.gate.name`, `awf.approval.id`, `awf.gate.status` (`accepted`, `waiting`). One per human gate evaluated. |
| `gate.accept` | `acceptTicket` request | `awf.approval.id`, `awf.gate.name`, `awf.actor` (who accepted, which `human_approvals` does not store), `awf.gate.renotify` when re-accepting a failed wake-up. Its context is stored on `approval_notifications.trace_parent`. |
| `approval.notify` | consumer, C(`approval_notifications`) | `awf.approval.id`, `awf.delivery.*`, `awf.agent.name`, `awf.paseo.*`. Outcome `canceled` when the gate is no longer current. Child `paseo.agent.message`. |

AWF has no rejection of a human gate: a gate is accepted or stays waiting
until the stage visit ends. The trace shows waiting gates in each attempt's
`transition.gate` spans and acceptances in `gate.accept`.

### Reviews

| Span | Parent | Attributes |
| --- | --- | --- |
| `review.finding.create`, `review.finding.update`, `review.finding.delete` | request | `awf.review.id`, `awf.review.round`, `awf.finding.number`, `awf.finding.severity`. |
| `review.finding.reply` | request | `awf.finding.number`, `awf.finding.action` (`fixed`, `disputed`, `applied`, `declined`, `comment`, `resolved`, `reopened`), `awf.actor.review_role` (`reviewer`, `stage_agent`, `admin`). |
| `review.submit` | request | `awf.review.round`, `awf.review.verdict` (`approved`, `changes_requested`, `escalated`), `awf.review.findings.blocking`, `awf.review.findings.open`. Children: `git.snapshot`, `handoff.queue`. |
| `review.finding.decide` | request | `awf.finding.number`, `awf.finding.decision` (`dismissed`, `upheld`), and when the last decision closes the escalation, `awf.review.verdict` with the queued handoff as a child. |
| `review.cancel` | the operation that cancels (`ticket.transition`, `ticket.claim`, `ticket.archive`) | `awf.review.id`, `awf.review.cancel_reason`. Project apply cancels reviews too, but it is outside the ticket scope and not traced. |

### Handoffs

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `handoff.queue` | producer | the queueing operation | `awf.handoff.id`, `awf.handoff.purpose`, `awf.handoff.from`, `awf.handoff.to`, `awf.stage`, `awf.handoff.behavior`. Ends at once; its context goes to `agent_handoffs.trace_parent`. |
| `handoff.deliver` | consumer | C(`agent_handoffs`) | One per delivery attempt (each lease). Attributes: `awf.handoff.id`, `awf.handoff.purpose`, `awf.agent.name`, `awf.paseo.*`, `awf.delivery.attempt`, `awf.delivery.outcome`. On `retry`, also `awf.delivery.next_attempt_at` and `awf.delivery.backoff_ms` (2^min(n,6) s). `failed` after the third attempt for non-collaboration purposes. `canceled` with `awf.delivery.cancel_reason` when the claim finds the handoff stale. Children: `paseo.agent.list` (find by label), `paseo.agent.create` (launch), `ticket.claim`, `paseo.agent.message`. |
| `handoff.retry` | internal | `ticket.transition` (no-op transition) or `retro.request` | `awf.handoff.id`; resets the row's `trace_parent` to itself. |

Delivery errors go to the span as well as `last_error`. These go to both the
span and `slog`:

- errors after the row was selected: reading the ticket or project, decoding
  the source agent;
- outcome write failures (`handoffs.go:704`, `:716`). An outcome write that
  matches no row because the lease was lost (today unchecked) is recorded as
  `awf.delivery.outcome=lease_lost`.

Database errors before a row is selected have no ticket, so they stay in
`slog` only. A delivery skipped because the recipient is busy or the ticket
already has a delivery running is not traced. That check repeats every
200 ms, and the eventual delivery's start time shows the wait.

### Questions, messages and lead notifications

| Span | Kind | Parent | Attributes |
| --- | --- | --- | --- |
| `question.ask` | internal | request | `awf.question.number`, `awf.question.routed` (`lead`, `admin`). Child `lead_notification.queue` when routed to the lead. |
| `question.answer` | internal | request | `awf.question.number`, `awf.actor`. Children: `handoff.queue` (purpose `question`), `lead_notification.queue` for an `admin_answer`. |
| `question.escalate` | internal | request | `awf.question.number`. |
| `question.cancel` | internal | the canceling operation | `awf.question.number`, `awf.question.cancel_reason`. |
| `message.send` | internal | request | `awf.message.number`, `awf.message.direction` (`to_worker`, `to_lead`), `awf.message.interrupt`, `awf.message.routed` (`worker`, `lead`, `unrouted`). Child `handoff.queue` or `lead_notification.queue`. |
| `lead_notification.queue` | producer | the operation | `awf.lead_notification.id`, `awf.lead_notification.kind` (`question`, `message`, `admin_answer`). Context goes to `lead_notifications.trace_parent`. |
| `lead_notification.deliver` | consumer | C(`lead_notifications`) | `awf.lead_notification.id`, `awf.delivery.*`, `awf.lead.session.id`, `awf.paseo.*` of the lead. Outcomes include `canceled`, with the reason, and `unrouted`. Child `paseo.agent.message`. |

Retro notices (`kind = 'retro'`) belong to a project, not a ticket, and are
not traced.

### Pull-request stage

| Span | Parent | Attributes and notes |
| --- | --- | --- |
| `pull_request.watch.start` | `ticket.transition` | Children `git.snapshot` and `github.find_pull_request`. Attributes `awf.pull_request.id`, repository, number. |
| `github.find_pull_request` | `pull_request.watch.start` | Client kind. `server.address=api.github.com`, `graphql.operation.type=query`, `process.exit.code` of `gh`, `awf.github.requests`. |
| `pull_request.poll` | R | One per watched PR per poll pass. All PRs of a batch share the start time, taken before `Observe`. Attributes:<br>• `awf.pull_request.id`, repository, number;<br>• `server.address`, `graphql.operation.type`;<br>• `awf.github.batch_size`, `awf.github.requests`, `awf.github.rate_limit.*`;<br>• `awf.pull_request.outcome`: `unchanged`, `items_changed`, `round_opened`, `waiting_busy`, `escalated`, `closed`, `reopened`, `merged`, `abandoned`.<br>On failure, status `error` with the message, `error.type` (`rate_limited`, `not_found`, `gh_failed`, `no_repository`), `awf.pull_request.poll_failures`, `awf.pull_request.next_poll_at` and `awf.pull_request.backoff_ms`.<br>Children only when the poll changed something: `pull_request.round.open` (with `handoff.queue`), `pull_request.escalate`, `pull_request.merged`. |
| `pull_request.merged` | poll | `awf.pull_request.merged_by`, `awf.git.merge_commit`. Children: `ticket.move` (stage change with actor `awf/pull-request`), `handoff.queue`, `retro.request`. |
| `pull_request.round.submit` | `ticket.transition` | `awf.pull_request.round`. Children: `github.observe` (the re-observation of this PR, client kind, the same attributes as a poll), `transition.attempt` for update checks. |
| `pull_request.escalate` | request (agent) or poll (round limit) | `awf.pull_request.escalation`. |
| `pull_request.resume` | request (admin) | `awf.pull_request.resume_action` (`resumed`, `abandoned`). Child `handoff.queue`. |
| `pull_request.remind` | R | One per ticket that the reminder pass reminds. `awf.stage`, `awf.agent.name`. Child `handoff.queue` (purpose `pull_request_open`). The pass's per-ticket errors are recorded on a `pull_request.remind` span with status error, not only the first one in `slog`. |

`github.Result` gains `Requests int` (the `gh` invocations of the batch and
of this PR's pages) and `RateLimit *RateLimit` (`Limit`, `Remaining`, `Cost`,
`ResetAt`). The batch query requests `rateLimit { limit cost remaining
resetAt }`, a free field in GitHub GraphQL. On a rate-limit error,
`RateLimitError.Reset` fills `awf.github.rate_limit.reset`. The poll records
every per-PR error on its span. The loop still returns the first one to
`slog` as today.

### Agent state

| Span | Parent | Attributes |
| --- | --- | --- |
| `agent.state` | R | `awf.agent.state`, `awf.agent.previous_state` (absent for the first observation after a restart or after the agent became a target), `awf.agent.permissions_pending`, `awf.agent.state_detail` (for `unknown`), `awf.agent.name`, `awf.paseo.*`. Start time equals end time, the observation time. Status `ok`, or `error` for `error` and `missing` states with the detail. |

How changes reach the trace:

- `agentstate.Monitor.Refresh` collects changes where `sameState` is false or
  there was no previous observation.
- After releasing its lock, it calls an `OnChange(ctx, []Change)` callback
  set with `Monitor.OnChange`.
- `Store.RecordAgentStates` maps each agent ID to the tickets that have that
  agent in `ticket_agents`, released or not, so a released retro recipient
  still counts. It records one span per ticket. Lead agents map to no ticket
  and record nothing.
- Monitor ticks that see no change record nothing.
- `slog.Error("agent state targets")` has no ticket and stays as it is.

### Retros

| Span | Parent | Attributes |
| --- | --- | --- |
| `retro.request` | the transition, merge or move into done, or the `requestRetros` request | `awf.retro.recipients`. One `handoff.queue` (purpose `retro`) child per recipient, or `handoff.retry` for reset requests. Deliveries are `handoff.deliver` spans. |
| `retro.submit` | request | `awf.retro.number`, `awf.actor`, `awf.agent.name`, `awf.retro.notice` (`queued`, `none`). |

## OTLP mapping for a future exporter

An exporter (out of scope) turns rows into OTLP without changing what is
recorded.

**Resource:**

- `service.name=awf`;
- `service.version` (the build version);
- `service.instance.id` (the advertised server URL or a host name);
- `awf.trace.database` (the trace file's path), so two AWF servers stay
  distinguishable.

**Scope:** `awf` with the build version.

**Span fields:**

| Stored | OTLP `Span` |
| --- | --- |
| `trace_id`, `span_id`, `parent_span_id` | Hex-decoded to 16 and 8 bytes; empty parent becomes no parent. |
| `name`, `kind` | `name`, `SPAN_KIND_*`. |
| `start_time`, `end_time` | `start_time_unix_nano`, `end_time_unix_nano`. |
| `status`, `status_message` | `Status{code: UNSET/OK/ERROR, message}`. |
| `attributes` | `KeyValue` list with `AnyValue` by `type`. `awf.ticket.id` is added from `ticket_id` to every span, so backends can query a ticket's spans across its traces. |
| `events`, `links` | `Span.Event`, `Span.Link`. |

**Running spans.** OTLP has no running span. An exporter sends a span once,
after it ends. A row that is still running is held back and picked up when
`end_time` is set (an export cursor on `end_time`, or the live processor's
`OnEnd`).

**Interrupted spans** export as ended errors with `awf.interrupted=true`.

**Live and backfill paths.**

- The live path adds an OTLP `BatchSpanProcessor` next to the SQLite one in
  `tracing.Open`. It sees `awf.ticket.id` only if `Start` also sets the
  attribute on each span when an exporter is configured, which is a
  one-line choice in `tracing.Start`.
- The backfill path reads rows ordered by `end_time`, converts them to
  `tracetest.SpanStub` and calls an `sdktrace.SpanExporter`.

**Trace length in a backend** is one request plus its work chain (see
[Ticket-to-trace mapping](#ticket-to-trace-mapping)). A whole ticket is the
backend query `awf.ticket.id = N`.

## OpenAPI

A new operation:

```yaml
  /api/v1/tickets/{id}/trace:
    get:
      operationId: getTicketTrace
      summary: Read the trace of everything AWF did for a ticket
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
- **Integers in `value`** are JSON numbers. AWF's int attributes (IDs,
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
awf ticket trace [--since TIME] [--errors] [--all] [--server URL] [-o json] ID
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
  - Traces are short (see
    [Ticket-to-trace mapping](#ticket-to-trace-mapping)).
  - Without `--errors`, spans whose parent is missing are shown as roots,
    as described above.
- `--all` disables folding (below).
- `-o json` prints one `TicketTrace` with every page's spans and no
  `next_page_token`. Markdown is the default, as for other commands.

**Markdown output.** YAML front matter (`kind: ticket_trace`, `ticket_id`,
`spans`, `running`, `errors`), then a heading and one fenced `text` block with
the tree. Lines are grouped under a date line when the UTC day changes.
Example:

```text
## 2026-11-13
20:06:56.045      14ms  ok   POST /api/v1/tickets · createTicket · project/awf/lead/lead (project_lead) · 201
20:06:56.047       9ms  ok   └─ ticket.create · project=awf workflow=feature stage=backlog
20:07:02.310     38.2s  ok   POST /api/v1/tickets/35/dispatch · launchDispatch · project/awf/lead/lead (project_lead) · 201
20:07:02.312     37.9s  ok   └─ dispatch · dispatch=6NH2KQ agent=ticket-owner status=launched
20:07:02.400      1.2s  ok      ├─ paseo.workspace.create · host=srv_N9Ki workspace=wks_fc74
20:07:03.650     35.1s  ok      ├─ paseo.agent.create · agent=619ca22d
20:07:38.800      40ms  ok      ├─ ticket.claim · agent=ticket-owner
20:07:38.850     1.41s  ok      └─ paseo.agent.message · agent=619ca22d behavior=steer
20:09:10.002        0s  ok   agent.state · ticket-owner running (was initializing)
20:31:40.120    4m02s   err  POST /api/v1/tickets/35/transitions · transitionTicket · project/awf/ticket/35/agent/ticket-owner (project_agent) · 422
20:31:40.125    4m02s   err  └─ ticket.transition · implement → review
20:31:40.130    4m02s   err     └─ transition.attempt · attempt=6NH2KQ status=failed
20:31:41.020     3.40s  ok         ├─ transition.check · test · exit 0
20:31:44.420    3m58s   err        └─ transition.check · integration · exit 1
                                       ✗ check "integration" failed: exit code 1
20:40:00.000      ×58   ok   pull_request.poll · example/repo#7 unchanged (20:40–21:37, 58 polls)
21:38:00.010      1.9s  ▶    transition.check · integration · running for 1.9s
```

How each line is built:

- The duration column shows `▶` and the elapsed time for running spans. A
  failed span shows its message on the next line, prefixed `✗`.
- After the name come the span's key attributes, chosen per span name from a
  fixed display list, with long IDs shortened. JSON output has everything.
- **Folding.** Consecutive root `pull_request.poll` spans of the same PR, with
  status `ok`, the same outcome and no children, fold into one `×N` line with
  their time range. `--all` prints each.

`awf ticket show` does not change. The stage guidance agents receive does not
mention the trace: the CLI reference and the docs do. Changing what agents
are told would need the real-model E2E suite. A later ticket can add the
mention if workers turn out to need it.

## Affected components

| Component | Change |
| --- | --- |
| `go.mod` | Direct `go.opentelemetry.io/otel`, `otel/trace`, `otel/sdk` v1.44.0. |
| `internal/tracing` (new) | Recorder, processor, writer, schema, reads, helpers, attribute keys, unit tests. |
| `internal/cli/cli.go` (`serve`) | Open the recorder from `AWF_SERVER_TRACE_DB_PATH` (or disable it), `store.SetTrace`, `server.WithTrace`, `monitor.OnChange(store.RecordAgentStates)`, and close the recorder after the store. |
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

## Documentation

- `docs/ticket-traces.md` (new guide, added to `docs/site/build.mjs` under
  Guides): what is traced, how to read `awf ticket trace`, who can read it,
  errors and running spans, storage, and the volume and absence of pruning.
- `docs/features.md`: a "Ticket trace" section, and the boundary that the
  trace starts with this version and has no retention yet.
- `docs/index.md` (the capabilities table and "Start here") and `README.md`
  (if it lists guides).
- `docs/environment.md`: `AWF_SERVER_TRACE_DB_PATH`.
- `cmd/awf-docs/main.go`: the environment table, then `docs/cli.md` via
  `mise run docs:generate`.
- `docs/operations.md`: back up both files; the trace file can be removed
  while AWF is stopped; expected growth.
- `docs/api.md`: the endpoint index is generated from the spec; check that
  the build picks it up.
- `docs/workflows.md`: a short "Inspect what AWF did" pointer.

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
  `awf.interrupted` and status error.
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
    linked to the producer span with `awf.link.reason=retry`.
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

   `awf ticket trace ID -o json` asserts the following:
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
   - **Paseo IDs:** agent spans carry `awf.paseo.host.id`,
     `awf.paseo.workspace.id` and `awf.paseo.agent.id` matching the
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
   - Spans recorded before an AWF restart are still returned after it.
   - A check running across the restart shows as interrupted.
   - Deleting the ticket makes `GET .../trace` 404.
6. **Storage failure** (`Label("restart")`).
   - The spec replaces the trace file with a directory (`rm -f
     /tmp/awf-trace.db*; mkdir /tmp/awf-trace.db`) and restarts AWF.
   - Creating, dispatching and transitioning a ticket work.
   - `GET .../trace` returns 503.
   - Runtime write errors are covered by the unit tests: they cannot be
     injected into a running container without a test hook.

Board: `mise run board:test:e2e` runs because the regenerated client
changes, though no board code changes.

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
