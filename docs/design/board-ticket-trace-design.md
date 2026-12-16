# Board ticket trace design

Status: implemented. Differences from the proposal: the section reuses the
stage panel's verification and review queries through `client/queries.ts`; the
folded-polls browser spec asserts that the expanded rows match the folded
count (at least 2) instead of at least 3, because the poll outcomes of the first
cycles vary. This document describes how the board's ticket details show
the trace Agency records for a ticket ([ticket traces](../content/features/ticket-traces.md),
[design](ticket-trace-design.md)), so the admin can follow every operation Agency
performed for a ticket without the CLI.

## Problem

Ticket 35 records a span for every API mutation, dispatch and Paseo call,
transition and check, delivery attempt, review step, GitHub poll and agent
state change. Only `agency ticket trace ID` shows them. An admin who works from
the board has to switch to a terminal, with a token, to see why a handoff was
retried, which check of an attempt failed or how long dispatch took.

The board already reads `listVerifications`, `listReviews`, the conversation
and retros for an open ticket through its server-side RPC layer. The
generated client has `getTicketTrace`, but nothing calls it.

## Goals and boundaries

- A **Trace** section in the ticket details lists the ticket's traces in start
  order as a tree with collapsible children. Each row has the start time, name,
  key attributes, status (ok, error, running), duration and a duration bar.
- Selecting a span shows all its attributes, events, links and error message.
  A check span links to its output in the stage's Checks section. Review,
  pull request and agent spans link to the review, the pull request and the
  agent thread the board already shows.
- Large traces stay usable:
  - consecutive unchanged GitHub polls fold into one row that expands;
  - an errors-only filter keeps the ancestors of error spans;
  - a time window narrows what is loaded;
  - spans are loaded in pages, never unbounded.
- Running spans update while the section is open, with the board's existing
  five-second refresh.
- API errors appear as in other sections. A `503` says tracing is disabled on
  the server.
- The board's server exposes the trace as an RPC, like `listVerifications`.

Out of scope:

- Agent tool calls from Paseo's timeline (ticket 37).
- API, CLI, Project YAML and environment changes. The existing endpoint is
  enough (see [API](#api)).
- A trace view outside the ticket details, for example per project.

## Approach

1. **RPC.** A new `ticket.trace` RPC returns one page of
   `GET /api/v1/tickets/{id}/trace`, passing `since`, `trace_id`, `limit` and
   `page_token` through. It maps a `503` to `{ disabled: true }` instead of an
   error, because the board's RPC errors carry only a message.
2. **Pure trace logic in `shared/trace.ts`.** Parsing, merging pages, building
   the tree, folding polls, the errors-only filter, key attributes, durations
   and bar geometry are plain functions, unit tested like `shared/board.ts`.
   Where the CLI has the same rule (`internal/ticketoutput/trace.go`), the
   board follows it, including the attribute list, so both read the same.
3. **One react-query query per open section** accumulates the loaded spans.
   Its first run pages from the start; later runs (every 5 s) fetch only what
   changed since the latest time already seen. **Load more** and **Load
   whole trace** add pages to the same cached state.
4. **A `Trace` component in `client/trace.tsx`** renders the section below the
   stage panel. It is collapsed by default and loads nothing until expanded,
   like the project view's Retros section.

### Alternatives considered

- **A tab that replaces the details' main column (Overview | Trace).** It
  gives the waterfall the side panel's width too. But it is a new navigation
  concept in a dialog whose header already has the stage tabs, and a check
  link would have to switch tabs and stages at once. Every other part of the
  details is a collapsible section. The main column on a wide layout is about
  740 px wide, enough for the time, name, attributes, duration and a bar
  column.
- **One waterfall on a ticket-wide time axis.** A ticket lives for hours or
  days, and most operations take milliseconds, so nearly every bar would be a
  dot. Each trace (one operation and what it caused) is short, so bars are
  scaled to their own root's extent, as trace viewers such as Jaeger do. Roots
  are listed in start order with their start time; day separators mark date
  changes, like the CLI.
- **Load every page on open, like the CLI.** A pull request open for a week
  adds about 10,000 polls, about 10 MB of JSON through the Paseo RPC. The
  board loads at most 5,000 spans per step and lets the admin load more or
  narrow the window.
- **Newest first.** The API pages oldest first with no reverse order or
  "before" cursor. Adding one is an API change the ticket asks to avoid. The
  time window (`since`) covers "what happened recently" with the existing
  parameters.
- **Reload the whole trace every 5 s.** Simple, but it re-reads up to
  thousands of spans every five seconds while the section is open. The
  incremental refresh reads only spans that ended or are running since the
  last refresh, usually none or a handful.
- **Show the check's output inside the span details.** The verification
  history is already cached for the stage panel, so it would be cheap. But the
  Checks section already renders output, truncation notes and errors. A link
  that opens the check where it is already shown keeps one rendering.

## Affected components

| Component | Change |
| --- | --- |
| `plugins/paseo-agency-ui/shared/trace.ts` (new) | Zod schema for spans and the RPC output, and pure functions: time parsing, page merge, tree, folding, errors filter, key attributes, durations, bar geometry, default expansion, refresh cursor, check, review and pull request targets. |
| `plugins/paseo-agency-ui/shared/trace.test.ts` (new) | Unit tests (below). |
| `plugins/paseo-agency-ui/shared/board.ts` | `getTicketTrace` RPC definition (`ticket.trace`). |
| `plugins/paseo-agency-ui/server/api-client.ts` | Errors carry the HTTP status (`AgencyHttpError`, a subclass of `Error` with `status`); the message is unchanged. |
| `plugins/paseo-agency-ui/server/tickets.ts`, `tickets.test.ts` | `readTicketTrace`; tests. |
| `plugins/paseo-agency-ui/index.server.ts` | `server.handle(getTicketTrace, …)` with the saved connection, like every ticket read. |
| `plugins/paseo-agency-ui/client/trace.tsx` (new) | `Trace` section, `useTicketTrace` hook, rows, span details. |
| `plugins/paseo-agency-ui/client/ticket-details.tsx` | Renders `Trace` below the stage panel. Takes `onViewStage` and a `focus` target so trace links can switch the stage and open a check, review or pull request. |
| `plugins/paseo-agency-ui/client/board.tsx` | Passes `setViewStage` to `TicketDetails`. |
| `plugins/paseo-agency-ui/e2e/fixture.ts`, `board.spec.ts` | A helper to publish fake GitHub state in the Agency container; two specs. |
| Docs | See [Documentation](#documentation). |

No Go, OpenAPI, CLI, Project YAML, environment or database changes.

## API

The board uses `GET /api/v1/tickets/{id}/trace` as it is:

- `limit=1000` per request. A page of polls is about 1 MB of JSON, well within
  an RPC response, and stays within the 8 s request timeout of the board's
  HTTP client, including the server's flush (at most 2 s).
- `page_token` continues a page. The other parameters repeat, as the API
  requires.
- `since` implements the time window and the incremental refresh. The server
  returns spans with `end_time IS NULL OR end_time >= since`, so running spans
  always come back and a span that ended since the last refresh is returned
  once more with its end.
- `trace_id` loads the whole trace of a span whose parent is outside the
  loaded spans.

The board's admin credential has `tickets:read`, so it may read any ticket's
trace.

### RPC

```ts
/** One page of a ticket's trace, oldest first. */
export const getTicketTrace = defineRpc({
  name: "ticket.trace",
  input: z.object({
    serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(),
    since: z.string().datetime({ offset: true }).optional(),
    traceId: z.string().regex(/^[0-9a-f]{32}$/).optional(),
    pageToken: z.string().min(1).max(4096).optional(),
  }),
  output: z.object({
    disabled: z.boolean(),               // true when Agency answered 503
    spans: z.array(traceSpanSchema),
    next_page_token: z.string().optional(),
  }),
});
```

`traceSpanSchema` mirrors the OpenAPI `TraceSpan`: `trace_id`, `span_id`,
optional `parent_span_id`, `name`, `kind`, `start_time`, optional
`end_time`, `status` (`unset`, `ok`, `error`), optional `status_message`,
`attributes` (`key`, `type`, `value: unknown`), optional `events` and
`links`. `readTicketTrace` in `server/tickets.ts`:

1. Calls `getTicketTrace({ id, since, traceId, pageToken, limit: 1000 })`.
2. On `AgencyHttpError` with status `503`, returns
   `{ disabled: true, spans: [] }`.
3. On status `404`, throws "Agency has no trace for this ticket: it was deleted,
   or the server predates ticket traces (GET /api/v1/tickets/{id}/trace)."
4. Other errors keep the client's message (`Agency server returned HTTP 400:
   …`), as the other reads do.
5. A response that fails the schema throws "Agency returned an incompatible
   trace. Update the Agency server to one with GET /api/v1/tickets/{id}/trace."

`AgencyHttpRequest` throws `AgencyHttpError(status, message)` instead of a plain
`Error`. Every existing caller only reads `message`, which does not change.

## Loading and refresh

### Section state

The `useTicketTrace(serverUrl, ticketId, window, enabled)` hook keeps one
react-query entry under
`["agency-trace", serverUrl, ticketId, window.key]`:

```ts
type TraceState = {
  disabled: boolean;
  spans: TraceSpan[];          // merged, deduplicated by (trace_id, span_id), start order
  nextPageToken?: string;      // set while the forward load stopped at the cap
  windowSince?: string;        // the window's since, fixed when it was chosen
  fetchedTraces: string[];     // trace IDs loaded whole with trace_id
};
```

The entry is enabled only while the section is open (`enabled`), with
`refetchInterval: 5000`, `retry: false` and `placeholderData: previous =>
previous`, as the verification query. Closing the section or the ticket stops
the polling. Reopening the section within react-query's cache time shows the
cached spans at once and refreshes them.

```text
                   expand section
   (no entry) ─────────────────────▶ loading ──first pages──▶ complete ◀─┐
                                        │                  │  │          │ refresh every 5 s
                                        │ 503              │  └──────────┘ (since = cursor − 60 s)
                                        ▼                  │
                                     disabled              │ cap reached
                                                           ▼
                                                       truncated ──Load more──▶ complete | truncated
```

- **Loading.** The first run fetches pages from the window's `since` (or the
  start) until there is no `next_page_token` or 5,000 spans are loaded.
- **Truncated.** The cap was reached: `nextPageToken` is kept. The section
  shows "Showing the first N spans, up to HH:MM. **Load more**", and suggests
  a shorter window. **Load more** fetches up to 5,000 more spans from
  `nextPageToken` with the same `since`. A truncated state does not refresh:
  new spans would appear after a gap of unloaded ones. Running spans that are
  loaded show their elapsed time, which keeps growing on the client.
- **Complete.** Everything up to now is loaded. Each refresh fetches
  `since = cursor − 60 s`, every page, and merges the result. The cursor is
  the latest `start_time` or `end_time` among the loaded spans, so it is the
  server's clock, never the board's. The 60 s margin covers a span that ended
  just before a refresh but was written after the server's flush. Without
  spans, the refresh repeats the first load (empty, cheap).
- **Disabled.** Agency answered `503`. The section shows "Tracing is disabled on
  the Agency server. Ticket operations are unaffected; the server log says why
  (`ticket trace disabled`)." in muted text, not as an alert. The refresh
  keeps asking, so the section recovers once Agency is restarted with a working
  trace file.
- **Error.** A failed request shows its message in red above the spans, as the
  Checks and Reviews sections do, and keeps the spans already loaded. The next
  refresh tries again.

### Merging and concurrent updates

A refresh, **Load more** and **Load whole trace** can run at the same time and
all write the same cache entry. Each one fetches first and merges into the
entry's current value (`queryClient.getQueryData`) only at the end, never into
the value it started from. The query function returns the merged value for
the same reason. Merging is:

- **Union by `(trace_id, span_id)`**, the trace store's primary key. Span
  IDs of different traces are independent random values, so the span ID
  alone is not a key. A span with `end_time` replaces one without it (an
  ended span is never modified again). Otherwise the later response replaces
  the earlier.
- **Sorted** by `(start_time, trace_id, span_id)`, the API's order.

Merging is idempotent and the ended-wins rule is monotonic, so results that
arrive out of order never turn an ended span back into a running one. Only
**Load more** changes `nextPageToken`. The refresh and **Load whole trace**
never touch it.

### Time window

Window chips above the tree: **All** (default), **Last 24 hours**, **Last
hour**. Choosing one fixes `windowSince` at that moment (board clock minus the
duration) and starts a new query entry. Refreshes use
`max(windowSince, cursor − 60 s)`. Spans that later fall out of the window
stay until the window is chosen again.

A window can exclude a span's parent: the server drops spans that ended
before `since`. Such a span is a root marked "parent not loaded" with a
**Load whole trace** action that fetches its trace by `trace_id` (all pages,
without `since`) and merges it. With **Errors only**, the board does this by
itself, like `agency ticket trace --errors --since`: each error span whose parent
is missing has its trace fetched once (`fetchedTraces`).

A forward page boundary cannot separate a span from its parent, because a
parent starts before its children. Spans left without a parent by a window or
a missing parent record are shown the same way.

## Layout

The section sits in the main column after the stage panel, because it covers
the whole ticket, like Retros. The stage selection does not filter it.

```text
▾ TRACE  412 spans · 1 error · 1 running                [All] [24 h] [1 h]  [Errors only]
  ── Thu, 13 Nov 2026 ─────────────────────────────────────────────────────────────────
  21:06:56.045  ▸ ● POST /api/v1/tickets · createTicket · admin board (admin) · 201    14ms ███████████
  21:07:02.310  ▾ ● POST /api/v1/tickets/{id}/dispatch · launchDispatch · …            38.2s ███████████
  21:07:02.312     ▾ ● dispatch · dispatch=6NH2KQ agent=developer status=launched     37.9s ██████████▌
  21:07:02.400        ● paseo.workspace.create · host=srv_N9Kirp-b workspace=wks_…     1.2s █
  21:07:03.650        ● paseo.agent.create · paseo_agent=619ca22d-…                    35.1s  █████████
  21:31:40.120  ▾ ✕ POST /api/v1/tickets/{id}/transitions · transitionTicket · … · 422  4m2s ███████████
  21:31:40.125     ▾ ✕ ticket.transition · from=implement to=review                   4m2s ███████████
  21:31:40.130        ▾ ✕ transition.attempt · from=implement to=review                4m2s ███████████
  21:31:41.020           ● transition.check · check=test exit=0 status=passed          3.4s ▏
  21:31:44.420           ✕ transition.check · check=integration exit=1 status=failed   3m58s ██████████
                           check "integration" failed: exit code 1
  21:40:00.000  ▸ ● pull_request.poll ×58 · repo=example/repo pr=7 outcome=unchanged   21:40–22:37
  22:38:00.010  ▾ ◐ transition.check · check=integration · running                    ▶ 1.9s  ██████▶
```

**Header.** The title, the number of loaded spans and, once loaded, the
error and running counts (as chips in danger and accent tones). Then the
window chips and the **Errors only** toggle, which shows its count and is
disabled without errors. The section is collapsed by default. The header
button is labelled "Trace" like the other `Collapsible` sections.

**Rows.** One line per span on layouts at least 600 px wide:

| Column | Content |
| --- | --- |
| Time | Local `HH:MM:SS.mmm`, with the full UTC time as the accessibility hint. A separator row with the local date starts each new day, as `## date` does in the CLI. |
| Tree | Indented 16 px per level. A chevron when the span has children (pressing it expands or collapses them), otherwise a spacer. |
| Status | Icon and color: ok (check, success), error (cross, danger), running (dashed circle, accent), ended without a status (dot, muted). |
| Name and key attributes | The span name, then the key attributes in muted text, truncated to one line. Same list, order, labels and 12-character shortening of long IDs as the CLI (`traceKeys` in `internal/ticketoutput/trace.go`). An orphan adds "parent not loaded". |
| Duration | The CLI's format: `0s`, `850µs`, `14ms`, `3.4s`, then Go's duration format of the value rounded to a second (`4m2s`, `1h0m3s`). Running spans show `▶` and the elapsed time against the board's clock, ticking every second while running spans are visible. |
| Bar | 120 px wide. Scaled to the row's root: from the root's start to the latest end of the root's loaded subtree, or now when one of them is running. A root's bar fills the column. At least 2 px wide. Error bars use the danger tone, running bars the accent tone with an open right end. |

A failed span shows its `status_message` on a second line in the danger tone,
like the CLI's `✗` line. Below 600 px the row wraps: time, status, name and
duration on the first line, key attributes on the second, no bar.

**Expansion.** Roots start collapsed, so a ticket reads as one row per
operation. The board expands, by itself, the ancestors of every error span
and every running span, like the Checks section opens failed checks. A span
stays expanded once it was expanded automatically, so a check that finishes
does not collapse under the reader. The reader's own choices override and
are kept per span key across refreshes.

**Span keys.** Everything that identifies a span on the board (merging,
expansion, selection, folded runs, links) uses the key
`trace_id/span_id`. A span's parent is the span with key
`trace_id/parent_span_id`: a parent is always in its child's trace, and a
link to another trace is a link, not a parent. **Errors only** expands every span it
keeps.

**Folded polls.** Consecutive root `pull_request.poll` spans of one pull
request fold into one row when each ended `ok`, has no children, is not an
orphan and has the same key attributes as the first (repository, number,
outcome, failures). This is the CLI's rule. The row reads
"pull_request.poll ×N", the first poll's key attributes and the local time
range "HH:MM–HH:MM" instead of a duration and bar. Its chevron (labelled
"Expand N polls of example/repo#7") replaces it with the individual rows,
each selectable. The expanded state is kept by the first poll's span key, so
a refresh that adds a poll to an expanded run keeps it expanded.

A run can hold thousands of polls (about 10,000 for a pull request open a
week), and rendering them all would freeze the web board. An expanded run
shows its first 100 polls, then a row "N more polls · **Show 100 more**"
that renders the next 100 each time it is pressed. The number shown is kept
with the run's expanded state, and collapsing the run resets it. The polls
are already loaded, so this only limits rendering; loading stays as described
in [Loading and refresh](#loading-and-refresh). Errors only
removes successful polls, so it never shows a folded row.

**Errors only.** Keeps spans with status `error` and their ancestors, and
drops everything else (`keepErrors` in the CLI). The counts in the header stay
those of the whole loaded trace.

**Empty states.** "No spans recorded. The trace starts with the Agency version
that introduced it." when the loaded trace is empty, and "No errors in the
loaded spans." when **Errors only** leaves nothing.

## Span details

Pressing a row selects it. The details open inline below the row, in a framed
panel, so they work on narrow layouts too. Pressing the row again, or another
row, moves or closes them. One span is selected at a time, kept by span key
across refreshes.

The panel, labelled "Span details" for assistive technology, shows:

- Name, kind, status and the error message in full.
- Start and end in local time with milliseconds, and the UTC time with
  nanoseconds as the API returned it. Running spans show "running for 1m3s".
- Trace ID and span ID (selectable text), and the parent span ID.
- Every attribute in a two-column table: key, then the value. Arrays are
  joined with commas, booleans and numbers printed as JSON. The full value is
  shown, without shortening.
- Events: name, local time and attributes.
- Links: trace and span ID and `agency.link.reason`. When the linked span is
  loaded, **Show linked span** selects it and expands its ancestors. When it
  is not, **Load linked trace** fetches it by `trace_id`.
- Board links, below.

### Board links

| Span | Link | Target |
| --- | --- | --- |
| `transition.check` | **Show output** | The check in the Checks section of the attempt's stage. |
| Spans with `agency.review.id` (`review.*`, `review.finding.*`) | **Show review** | The review in the stage panel of the review's stage. |
| Spans with `agency.pull_request.id`, or `pull_request.*` with a repository and number | **Show pull request** and **Open on GitHub** | The pull request panel of the watch's stage, and the PR URL. |
| Spans with `agency.paseo.agent.id` of an agent in `ticket.agents` | **Open agent thread** | The existing `openAgent` action, disabled with its label when it is unavailable. |

**Check output.** The check span carries `agency.check.name` and
`agency.check.index`. The attempt ID (`agency.attempt.id`) is on its
`transition.attempt` ancestor, not on the check span itself, so the board
takes it from the nearest ancestor that has it. (The user guide's statement
that the check span carries it is corrected.) The board looks the attempt up
in the verification history, which the stage panel already loads under
`["agency-verifications", serverUrl, ticketId, …]`. A check matches when its
index in the attempt's `checks` holds a check with the same name, or else the
first check with that name. Then:

- **Found:** **Show output** sets the details' stage to the attempt's `from`
  stage and a focus target `{ kind: "check", attemptId, index, seq }`. The
  stage panel opens the Checks section, opens that check's row and scrolls it
  into view. `seq` increments on every press, so pressing it again scrolls
  again.
- **The attempt is still running:** its record has no check results until it
  finishes. The link is replaced by "Output appears in Checks when the
  attempt finishes". It becomes a link on the next refresh after the attempt
  finishes.
- **No attempt ancestor or record** (the parent is not loaded, or the record
  is not in the history): no link. **Load whole trace** may supply the
  ancestor.

The update checks of a pull request round work the same way. `submitRound`
records the round's attempt in `transition_attempts`
(`beginPullRequestAttempt`, with `from` the pull request stage) and runs the
checks under a `transition.attempt` span with its `agency.attempt.id`, so
**Show output** opens them in the pull request stage's Checks section.

**Review and pull request.** **Show review** finds the review in the reviews
query (`listReviews`) by ID and shows its stage, then scrolls to the REVIEW
card or the "Earlier reviews" entry. **Show pull request** applies when
`ticket.pull_request` is the span's watch (by `agency.pull_request.id`, or by
repository and number). It shows the watch's stage and scrolls to the PULL
REQUEST panel. **Open on GitHub** opens the summary's URL, or
`https://github.com/{repository}/pull/{number}` built from the span's
attributes.

**Scrolling.** On the web, the target's view is a DOM element, and
`scrollIntoView({ block: "start", behavior: "smooth" })` scrolls the dialog's
scroll view. On native platforms the row opens without scrolling. The Trace
section is outside the stage panel, which is keyed by stage, so switching
stages keeps the trace's state.

## Accessibility and test hooks

- A row is a button labelled "`name` · `key attributes`, `status`,
  `duration`", for example
  "transition.check · check=tests exit=1 status=failed, error, 1.2s".
  Running rows say "running for 3.0s".
- Chevrons are buttons labelled "Expand `name`" and "Collapse `name`". The
  folded row's chevron is "Expand N polls of `repo`#`number`" or "Collapse N
  polls of `repo`#`number`".
- Window chips and **Errors only** are buttons with `accessibilityState`
  `selected`.
- Tests assert visibility. react-native-web does not render
  `aria-expanded="false"`, as for every other section.

## Documentation

- `docs/ticket-traces.md`: an "On the board" section: where the Trace section
  is, rows and statuses, expansion, folded polls, Errors only, the time
  window, loading more, refresh, span details and board links, and the
  disabled message. Correct "A check span refers to its verification record
  (`agency.attempt.id`, `agency.check.index`)": the attempt ID is on the parent
  `transition.attempt` span.
- `plugins/paseo-agency-ui/OVERVIEW.md`: a paragraph on the Trace section, in
  the style of the Retros paragraph.
- `docs/features.md`: the Ticket trace and Board sections mention the board's
  trace view.
- `README.md`: the Ticket trace section mentions the board.
- `plugins/paseo-agency-ui/e2e/README.md`: coverage lists the trace specs.
- `docs/ticket-trace-design.md`: its out-of-scope note on the board points to
  this design.
- This design: status set to implemented, with any differences noted.

No diagrams show the board's sections, and no CLI reference, API reference,
Project YAML or environment documentation changes.

## Test plan

### Unit tests: `shared/trace.test.ts`

- **Times.** RFC 3339 with nanoseconds, a `Z` or offset suffix and fewer
  fraction digits parse to exact epoch microseconds. Durations below a
  millisecond survive.
- **Merge.** Duplicates collapse. Two spans with the same span ID in
  different traces both stay. An ended copy replaces a running one in
  either arrival order. A newer running copy replaces an older running copy.
  The result is in `(start, trace, span)` order.
- **Tree.** Children nest under their parent and are sorted by start. A
  parent with the child's `parent_span_id` in another trace is not its
  parent. A span
  whose parent is missing is a root marked as an orphan. A span listing
  itself as its parent is a root. Roots are in start order.
- **Folding.** With the CLI's cases: a run of ok, ended, childless, same-key
  root polls folds with the right count and time range; an error poll, a
  different outcome, a poll with children, an orphan poll or another PR ends
  the run; a single poll is not folded; a run interrupted by another root
  splits. The expanded-run key is the first poll's span key. An expanded
  run of 10,000 polls yields 100 rows and a "9,900 more polls" row, then
  200 rows after one **Show 100 more**.
- **Errors only.** Error spans keep their ancestors; ok siblings and ok
  subtrees are dropped; an error root without children stays.
- **Key attributes.** API spans read "operation · actor (role) · status";
  other spans `label=value` in the CLI's order; long IDs are cut to 12
  characters; empty values are skipped. Shared cases are taken from
  `internal/ticketoutput` tests so both stay aligned.
- **Durations.** `0s`, `µs`, `ms`, one decimal below a minute, Go format above
  it (`4m2s`, `1h0m3s`), and running elapsed time against a given now, never
  negative.
- **Bars.** Offset and width within a root's extent. A running descendant
  extends the extent to now. A zero-length extent gives full width. The
  minimum width applies.
- **Expansion.** The ancestors of error and running spans are expanded by
  default. The sticky set keeps a span expanded after its descendant stops
  running. A user choice overrides both.
- **Refresh cursor.** The latest start or end minus 60 s, as RFC 3339. None
  without spans. Never before the window's `since`.
- **Missing-parent traces.** With Errors only, the trace IDs to fetch are
  those of error spans whose parent is missing, each once, excluding traces
  already fetched.
- **Board targets.** The check target takes the attempt ID from the nearest
  ancestor and finds the check by index and name in a verification list,
  including a pull request round's attempt. It
  falls back to the name on an index mismatch, reports a running attempt, and
  returns none without an ancestor. Review and pull request targets match by
  ID, and a pull request also by repository and number. The GitHub URL is
  built from the attributes.

### Unit tests: `server/tickets.test.ts`

Against a local HTTP server, as the existing tests do:

- `readTicketTrace` sends `since`, `trace_id`, `page_token` and `limit=1000`
  to `/api/v1/tickets/9/trace` and returns the spans and
  `next_page_token`.
- `503` returns `{ disabled: true, spans: [] }`.
- `404` throws the update hint. `400` keeps the server's message.
- A response missing `spans`, or with a span without `span_id`, throws the
  incompatible-trace message.
- `AgencyHttpError` carries the status and the unchanged message for an existing
  read (for example `listTicketVerifications`).

### Browser specs: `e2e/board.spec.ts`

`mise run ui:test:e2e` on the Compose stack. Checks run in the worker's
Paseo workspace (`execution: worker-workspace`), as in the integration suite.

1. **"shows a ticket's trace with nesting, a failed check linked to its
   output and a running check that finishes"**
   - Apply a project `trace-e2e` whose `design` stage has one command check
     `tests`:
     `echo checking; while [ -f check-hold ]; do sleep 0.2; done; test -f check-pass || { echo missing check-pass >&2; exit 1; }`.
   - Create the ticket and dispatch it with the CLI.
   - Transition it: the check fails (exit 1).
   - Open the ticket and expand **Trace**. Assert:
     - **Nesting.** Rows for `POST /api/v1/tickets/{id}/dispatch` and,
       after expanding it, `dispatch` with `paseo.workspace.create` and
       `paseo.agent.create` indented below it.
     - **Errors.** The transition's path is already expanded down to
       `transition.check · check=tests exit=1 …`, with status error and the
       message `check "tests" failed: exit code 1` visible.
     - **Durations.** The check row shows a duration that matches the CLI
       format.
   - Select the check row. The span details show `process.exit.code` and
     `agency.check.index`. **Show output** opens the design stage's Checks with
     the `tests` check expanded and `missing check-pass` visible.
   - **Errors only** hides the dispatch row and keeps the transition's path.
     Turn it off again.
   - Write `check-hold` and `check-pass` in the workspace. Start a transition
     without awaiting it. The board shows a second `transition.check` row as
     running, with a running elapsed time.
   - Remove `check-hold`. Within the refresh, the same row shows ok with a
     duration, without reopening the ticket. Await the transition.
2. **"folds unchanged pull request polls into one row that expands"**
   - Apply a project with a `pull-request` stage (`pullRequest:
     {maxRounds: 3}`) and repository `github.com/acme/trace-pr`. Dispatch a
     ticket.
   - In the Paseo container: create a bare `origin`, commit and push the
     ticket branch.
   - Publish an open, mergeable pull request #7 with a passing check to the
     fake `gh` state in the Agency container. A new fixture helper,
     `publishPullRequest`, writes `/tmp/fake-gh/acme__trace-pr.json` (paths
     outside `/tmp/fake-gh/` are refused) with the node shape the
     integration suite's `ghPR.node` uses.
   - Transition as the developer agent. Agency starts watching (status
     `waiting_for_pull_request`). The stack polls every second
     (`AGENCY_SERVER_GITHUB_POLL_INTERVAL=1s`).
   - Wait until the API trace has at least four `pull_request.poll` spans with
     outcome `unchanged`.
   - Open the ticket and expand **Trace**. A row reads `pull_request.poll ×N`
     with `repo=acme/trace-pr pr=7 outcome=unchanged` and N ≥ 3, and no
     individual poll rows are visible.
   - **Expand N polls of acme/trace-pr#7**: N individual `pull_request.poll`
     rows are visible.
   - Select one: **Open on GitHub** and **Show pull request** are present.
     **Show pull request** shows the pull request panel with
     `acme/trace-pr#7`.

The fixture's new helper is the only harness change. Its stack and isolation
are unchanged.

Not covered in the browser: the disabled message. Disabling tracing needs an
Agency restart with a broken trace file, which would affect the worker's other
specs that share the stack. The `503` mapping is covered by the server unit
test, and the message is a fixed string chosen from the RPC result.

### Other checks

`mise run ui:check`, `mise run ui:test` and `mise run ui:test:e2e`.
`mise run docs:check` for the documentation. No Go code changes, so `mise run
integration` and `mise run generate` are not affected. They run anyway if the
implementation touches anything outside the board.

## Known gaps

- A truncated trace (more than the loaded 5,000-span steps) does not refresh
  until the rest is loaded or a shorter window is chosen.
- A span whose end is written more than 60 s after it ended, for example after
  the server's flush budget ran out under load, stays shown as running until
  the section's query is recreated (window change, or the ticket reopened
  after the cache expired).
- The elapsed time of running spans uses the board's clock against the
  server's start time, as the CLI does, so clock skew shows.
- Scrolling to a linked check, review or pull request works on the web board;
  native platforms open the target without scrolling.
- The trace cannot be searched; the board's search filters tickets only.

## Update: one trace per ticket (ticket 40)

From dispatch on, a ticket's spans form one trace: a `ticket` root, a
`ticket.stage` span per stage visit and an `agent.turn` span per agent turn,
with the operations below them. The section needs no new data path, because it
already builds the tree from parent IDs. Two small changes keep it usable:

- `autoExpanded` also opens every `ticket` root and `ticket.stage` span that has
  children, so the section shows the ticket, its stages and their turns at once.
  Turns stay collapsed unless a running span or an error lies below them.
- The key details gain the same entries as the CLI: the ticket's title, a
  stage's end reason and a turn's agent and start and end reasons.

Bars are scaled to the root's extent, which is now the ticket's lifetime. Turn
events (agent states, wake-ups) are listed in the span details; drawing them as
segments of the turn's bar is the time-axis view of ticket 41. Folding of routine
polls stays for tickets traced per operation.
