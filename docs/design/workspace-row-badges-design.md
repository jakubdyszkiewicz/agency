# Workspace row badges design

Status: implemented (ticket 52). This document describes how the Agency UI
plugin shows a ticket's ID, stage and state on its Paseo workspace's sidebar row,
so the admin can see in the sidebar which ticket a workspace belongs to,
where it is and whether it needs them, without opening the board.

## Problem

Every dispatched ticket runs in its own Paseo workspace. Dispatch creates it
(`workspace.workspace_id` in the receipt), and the ticket's agents share it.
The sidebar row of that workspace shows its title (`Agency #51: …`), branch and
Paseo's own items (host, pull request, checks, services, labels). Nothing says
what Agency thinks of the ticket. To find out whether `#47` is waiting for an
acceptance, or `#49` is still in review, the admin opens the Agency UI and
looks the ticket up.

Paseo 0.16.0 added workspace row badge items: `client.addWorkspaceRowBadgeItem`
adds an item to the meta line under each workspace's title, and the item's
component renders `WorkspaceRowBadge`s for the row's `workspaceId`, or nothing.
The pinned 0.18.1 has the same contract (`@getpaseo/plugin`
`dist/client/contracts.d.ts` and `dist/client/ui.d.ts`; checked against the
published 0.15.4, which does not have it, and 0.16.0, 0.17.x and 0.18.x, which
do).

## Goals and boundaries

- A workspace that belongs to a ticket on the configured Agency server shows two
  badges: the ticket and its stage (`#51 design`), and its state (`working`,
  `needs you`, …) with a tone. Other workspaces show nothing.
- The badges change within the board's normal refresh (five seconds) when the
  ticket moves stage or starts needing the admin.
- Rows do not make a request each. With the board open or closed, the sidebar
  costs one board read per refresh, shared with the board.
- An Agency server that is unreachable, unconfigured or rejects the token shows
  no badges and no errors. The board still shows the connection error when
  opened.

Out of scope:

- API, CLI, Project YAML, environment and database changes. The board snapshot
  already has the data (see [Mapping](#mapping-a-workspace-to-a-ticket)).
- Clicking a badge. `WorkspaceRowBadgeProps` has no press handler, and pressing
  the row opens the workspace (see [Interaction](#interaction)).
- A badge for a project lead's workspace (`leads[].session.workspace_id` in the
  snapshot). This could be added later in the same way.
- Archived tickets (see [Old workspaces](#old-workspaces)).

## Approach

1. **One contribution.** `index.client.tsx` registers
   `addWorkspaceRowBadgeItem({ id: "ticket", title: "Agency ticket", icon: "Columns3", Component: TicketBadges })`,
   if the app has the method. The item is one toggle in the sidebar's **Show**
   menu.
2. **Shared board query.** `TicketBadges` reads the board snapshot with the
   same React Query key and query function as the board's default view
   (`["agency-ui", host.id, serverUrl, settings.revision, false]`). Paseo shares
   one React Query client between all of a plugin's components on a host, so
   every row and the board use one cached query (see
   [Freshness and cost](#freshness-and-cost)).
3. **Pure mapping and text in `shared/workspace-badges.ts`.** Finding a
   workspace's ticket and turning a ticket into badge labels, tones, icons and
   accessibility labels are plain functions, unit tested like `shared/board.ts`.
   They reuse `ticketStatus`, `attentionReason`, `reviewBadge`, `checksBadge`
   and `openItemsLabel`, so the sidebar agrees with the board.
4. **Raise the minimum Paseo version** in `paseo-plugin.json` to
   `>=0.16.0 <0.19.0`. The registration still checks that
   `addWorkspaceRowBadgeItem` exists, as Paseo's docs ask, because the app
   that loads the client bundle can be older than the daemon.

### Alternatives considered

- **A new API filter, `GET /api/v1/tickets?workspace_id=…`.** Each row would
  make its own request: N requests per refresh for N workspaces, plus an API
  change with integration tests. Rejected: the snapshot already carries
  `workspace_id` for every ticket agent.
- **A compact endpoint mapping workspace IDs to ticket summaries.** It would
  shrink the payload for sidebars that do not need the whole board, but the
  status labels would have to be computed on the server as well as in the
  board's client code, and it is an API change. Not needed while the board
  snapshot is small enough to poll; this is the fallback if its size becomes a
  problem.
- **Workspace labels set by Agency.** The server could write `agency: #51 design`
  into the Paseo workspace's labels at dispatch and on every change. Every
  status change would then need a Paseo write, labels would go stale when Agency
  is down, and the admin could not hide them from the plugin's Show menu.
  Rejected.
- **A plugin server subscription** that polls Agency once per daemon and pushes
  the mapping to every client. It saves requests when several apps are connected
  to one daemon, but the board polls through RPCs today and would not share it.
  Rejected for now.
- **One badge with everything** (`#51 · design · working`). The tone would
  color the ticket number and stage too, and the label would be too long for a
  narrow row. Two badges keep the ticket muted and put the tone on the state.
- **Two contributions** (ticket and state, toggled separately). A state badge
  without the ticket number is meaningless, so one toggle is enough.

## Affected components

New files, so the change stays clear of tickets 47 and 51:

| File | Change |
| --- | --- |
| `plugins/paseo-agency-ui/shared/workspace-badges.ts` | `workspaceTickets(snapshot)` index, `workspaceTicket(index, workspaceId)` and `ticketBadges(ticket)` |
| `plugins/paseo-agency-ui/shared/workspace-badges.test.ts` | Unit tests for the mapping and badge text, tone and icons |
| `plugins/paseo-agency-ui/client/workspace-badges.tsx` | `TicketBadges` component |
| `plugins/paseo-agency-ui/client/queries.test.ts` | Unit test that many row observers make one request |
| `plugins/paseo-agency-ui/e2e/workspace-badges.spec.ts` | Browser spec |
| `plugins/paseo-agency-ui/e2e/qa/workspace-badges.qa.ts` | QA recording of the badges for the ticket's visual evidence |

Small changes to existing files:

| File | Change |
| --- | --- |
| `index.client.tsx` | Register the item when `client.addWorkspaceRowBadgeItem` exists |
| `client/queries.ts` | `boardQuery(rpc, hostId, serverUrl, revision, includeArchived)` returns the shared key, query function, `refetchInterval: 5000`, `staleTime: 2000` and `retry: false` |
| `client/board.tsx` | Build its board query with `boardQuery` (same key and options as today, plus its `placeholderData`); no behavior change |
| `package.json` | The `test` script also runs `client/*.test.ts` |
| `paseo-plugin.json` | `requirements.paseo: ">=0.16.0 <0.19.0"` |
| `OVERVIEW.md` | Describe the badges; "Requires Paseo 0.16 or later" |

No Go, OpenAPI, CLI, Project YAML or environment changes. No stored state is
added or changed.

## Mapping a workspace to a ticket

The board snapshot (`GET /api/v1/board`, active tickets) has, for every ticket,
`agent` (the current session) and `agents` (the latest session of each named
agent), each with an optional `workspace_id`. Dispatch claims the ticket with
the workspace it created; handoffs, review turns and pull request rounds keep
`j.Source.WorkspaceID` (`internal/tickets/handoffs.go`), so a ticket keeps its
workspace for its whole life. A different workspace appears only when someone
claims the ticket by hand with `agency ticket claim --workspace-id`.

`workspaceTickets(snapshot)` builds, once per snapshot (memoized in a
`WeakMap` keyed by the snapshot object, so N rows share it), a map from
workspace ID to the tickets whose current agent (`agent.workspace_id`) works
there. `workspaceTicket(index, workspaceId)` returns one of them, or nothing.

The mapping uses only the current agent, not `agents`. `agents` is the newest
session per agent name, not a history (`loadExecution` in
`internal/tickets/handoffs.go`), and a claim releases the previous session of
the same name before inserting the new one (`internal/tickets/agents.go`). So
after a manual claim into another workspace the old workspace's session is
usually gone from the snapshot. It survives only when an agent with another name
last worked there, which is rare because stage handoffs keep the workspace.
A "moved" state built on `agents` would show on some old workspaces and not
others, so old workspaces show nothing.

When several tickets share a workspace (hand-made claims, for example
an agent in the main checkout claiming two tickets), it takes the one that is
not done, then the most recently updated, then the highest ID. A ticket whose
`workspace_id` is empty (dispatches recorded before Agency stored it) matches
no workspace.

The workspace ID is enough. Paseo workspace IDs are random (`wks_` and 16 hex
digits), the badge renders only on the plugin's host, and that host's settings
choose the Agency server, so a ticket on another host cannot collide. The
mapping does not compare `host_id`.

### Old workspaces

| Ticket | Its workspace shows |
| --- | --- |
| Active, current agent in this workspace | ticket, stage and state |
| Moved to another workspace by a manual claim | nothing (see above) |
| Done, not archived | `#51` and `done` |
| Archived | nothing |
| Deleted, or on another Agency server | nothing |

Archived tickets get no badge. Archiving a ticket archives its workspace, so
its row leaves the sidebar. Showing `archived` would need the snapshot with
archived tickets, which grows with the project's history, polled for every
sidebar. A workspace whose cleanup failed keeps its row without a badge until
`agency ticket archive ID` is retried.

## What the badges say

### Ticket badge

Label `#<id> <stage>`, for example `#51 design`, tone `muted`, icon `Ticket`.
Done tickets show `#51` only, because the state badge already says `done`. The
accessibility label is `Agency ticket 51, stage design`. Stage names are shown
as the workflow defines them (`pull-request`); the host truncates the line when
the row is narrow.

### State badge

The first matching row wins. Labels are lowercase and at most 15 characters. The
accessibility label carries the detail.

| Ticket | Label | Tone | Icon | Accessibility label |
| --- | --- | --- | --- | --- |
| `done` | `done` | success | `CircleCheck` | `Done` |
| `failed` | `failed` | danger | `TriangleAlert` | `attentionReason`, for example `Handoff failed` |
| `awaiting_gate`, `awaiting_input` | `needs you` | warning | `CircleAlert` | `attentionReason`: `Waiting for your acceptance`, `Review needs your decision`, `Question needs your answer`, `Agent needs permission`, `Waiting for merge`, … |
| `awaiting_lead` | `asked lead` | muted | `MessageCircleQuestion` | `Waiting for the project lead` |
| `awaiting_external`, PR checks pending | `CI 5/7` (`checksBadge`) | muted | `GitPullRequest` | `PR #49: waiting for CI` |
| `awaiting_external`, otherwise | `watching PR` | muted | `GitPullRequest` | `PR #49: waiting for reviewers` |
| `working`, verification running from the current stage | `checks running` | info | `RotateCw` | `Agency is running the checks for design → implement` |
| `working`, review in progress (`reviewBadge`) | `review 2/3` | info | `Eye` | `Review round 2 of 3` |
| `working`, PR round open in this stage | `round 2/5` | info | `GitPullRequest` | `PR #49 round 2 of 5: 2 threads, 1 failed check` (`openItemsLabel`) |
| `working`, otherwise | `working` | info | `Play` | `Agent working` |
| `backlog` (claimed, not started) | `backlog` | muted | `Inbox` | `Backlog` |

Notes:

- `needs you` is `warning` and `failed` is `danger`, like the board's attention
  chips. Escalated reviews and escalated or ready pull requests are
  `awaiting_gate` on the server, so they show `needs you`.
- The state comes from the server's `status` through `ticketStatus`, the same
  value that sorts the board into Needs your attention, Agents working and
  Waiting for CI or reviewers. The sub-cases only refine `working` and
  `awaiting_external` from fields the snapshot already has
  (`verification.status`, `review`, `pull_request`).
- Icons are Lucide names the plugin already renders (`board.tsx`,
  `ticket-details.tsx`), plus `Ticket`; the e2e spec renders every state that
  is cheap to reach, and an unknown name fails it.

Examples: `#51 design` `▷ working`, `#49 pull-request` `round 2/5`,
`#47 implement` `⚠ needs you`, `#45` `✓ done`.

## Component

```tsx
function TicketBadges({ host, workspaceId }: PluginWorkspaceRowBadgeItemProps) {
  const settings = useSettings(preferences);
  const read = useRpc(getBoard);
  const ready = settings.status === "ready";
  const board = useQuery({
    ...boardQuery(read, host.id, ready ? settings.values.serverUrl : "", ready ? settings.revision : "", false),
    enabled: ready,
    staleTime: 4000,
    // Slow down while the server cannot be reached; the board shows that error.
    refetchInterval: query => query.state.status === "error" ? 30_000 : 5_000,
  });
  const ticket = board.data && workspaceTicket(workspaceTickets(board.data), workspaceId);
  if (!ticket) return null;
  return <>{ticketBadges(ticket).map(b => <WorkspaceRowBadge key={b.key} {...b} />)}</>;
}
```

- Settings still loading or failing, a query that has not loaded, and a failed
  query all render `null`. A query that failed after loading keeps
  `board.data`, so the badges stay at their last known values instead of
  flickering away; React Query does not log query errors, and the component
  shows none.
- The component holds no state of its own.

## Freshness and cost

**One request per refresh.** All rows and the board's default view observe the
same query. React Query resets every observer's refetch interval when the query
updates (`QueryObserver.onQueryUpdate` → `#updateTimers` in
`@tanstack/query-core`), so after the first load the rows' timers fire
together. The first timer starts the fetch and the rest join it, because
`Query.fetch` returns the running fetch. Rows that mount later with data newer
than four seconds do not fetch. A window focus refetches once. `client/queries.test.ts` checks this with
twenty observers on one `QueryClient` and fake timers: one fetch per interval.

**Same rate as the board.** While the Paseo app is focused, the sidebar reads the
board every five seconds, whether the board is open or not, from every
connected Paseo app window. React Query pauses intervals while the app is not
focused and refetches when it regains focus, as the board does today. With the
board's Archived section expanded, the board reads its archived snapshot
(another key) and the rows keep reading the active one, so two requests per
refresh, as now when two board tabs show different views.

**What one request costs.** `GET /api/v1/board` reads the projects, leads and
every non-archived ticket (done ones included) in one transaction, the same
request the board makes. The sidebar does not change its cost per call; it makes
it continuous while the app is focused. Its size grows with tickets that are
done but not archived; archiving keeps it small. If that becomes a problem, the
compact endpoint in [Alternatives](#alternatives-considered) can replace it
without changing the badges.

**Rendering.** The index is built once per snapshot, and each row does two map
lookups, so 100 rows and 500 tickets cost one pass over the tickets per refresh.

**Unreachable or unconfigured server.** The settings default to
`http://127.0.0.1:8080`, so "not configured" and "unreachable" look the same:
the RPC fails, the rows render nothing, and polling slows to every 30 seconds
until a read succeeds. A wrong token (401/403) behaves the same. Changing the
server in Agency settings changes `revision` and the key, so the rows start
over on the new server and never show tickets of the old one.

## Interaction

`WorkspaceRowBadge` takes `icon`, `label`, `tone` and `accessibilityLabel`
only. Paseo owns the row's press, which opens the workspace. So a badge cannot
open the ticket. A follow-up could add a workspace Command Center item, "Open
Agency ticket", that finds the workspace's ticket with the same mapping and
calls `openScreen({ screenId: "board", params: { ticket } })`; it is not part
of this change.

## Documentation

- `docs/content/guides/ui.md`: a **Workspace badges** section after **Views**,
  with a screenshot (`docs/static/images/ui-workspace-badges.png`, from the e2e
  stack or a real Paseo sidebar), the state table in short form, how to hide the
  badges (**Show** menu, "Agency ticket"), and that archived tickets and other
  servers' tickets show nothing. Requirements: Paseo 0.16 or later. If ticket
  49's documentation restructure lands first, the section goes on its Agency
  UI Features page instead.
- `docs/content/contributing/ui-browser-tests.md`: mention the workspace badge
  scenario under Coverage.
- `plugins/paseo-agency-ui/OVERVIEW.md`: a paragraph on the badges and the new
  minimum version.
- No CLI reference, API reference, Project YAML or environment changes.

## Test plan

### Unit tests: `shared/workspace-badges.test.ts`

Mapping:

- A ticket's current agent's workspace maps to it; another workspace maps to
  nothing; a ticket without `workspace_id` matches no workspace.
- A ticket claimed into a second workspace maps the second; the first maps to
  nothing, also when `agents` still lists a session of another name there.
- Two tickets in one workspace: an active one wins over a done one; between two
  active ones, the most recently updated wins, then the higher ID.
- The index is built once for the same snapshot object.

Badges, one case per row of the state table, each asserting the label, tone,
icon and accessibility label of both badges:

- `working` (default), checks running from the current stage (and not from an
  earlier stage), review `2/3`, PR round open with open items;
- `awaiting_gate` for an acceptance, an escalated review and a ready PR;
  `awaiting_input` for a question and a permission; all `needs you` and
  `warning`;
- `failed` as `danger` with its reason;
- `awaiting_lead`, `awaiting_external` with pending checks and without;
- `done` (ticket badge without stage) and `backlog`;
- a ticket without `status` from an older server falls back through
  `ticketStatus`.

### Unit test: `client/queries.test.ts`

- `boardQuery` returns the board's key `["agency-ui", host, url, revision, false]`.
- Twenty `QueryObserver`s on one `QueryClient` with the badge options and fake
  timers: one fetch at mount and one per five seconds, including after an
  observer subscribes late; after a failure, the next fetch is 30 seconds later.
- The same with the board in the mix, as the components compose in the app: one
  observer with the board's options (`refetchInterval: 5000`, `staleTime: 2000`,
  `placeholderData`) and twenty with the badge options on the same key. One
  fetch per five seconds while reads succeed. After a failure the board's
  observer keeps its five-second interval, so fetches continue every five
  seconds, not once per observer, and fall back to every 30 seconds once the
  board's observer unsubscribes.

### Browser spec: `e2e/workspace-badges.spec.ts`

In the e2e stack, with the `board-e2e`-style project and the `feature`
workflow (design → implement → done with a human gate):

1. Create a ticket and dispatch it with the CLI. Open the Paseo app. The
   sidebar row titled `Agency #N: <title>` shows `#N design` and `working`
   (found by accessibility label inside the row).
2. Another workspace on the host, one not linked to a ticket, has no Agency badge.
3. `agency ticket transition N` to implement: within ten seconds, without
   reloading or opening the board, the row shows `#N implement`.
4. Transition to done until it waits for the human gate: the row shows
   `needs you` with the accessibility label `Waiting for your acceptance`.
5. Accept the gate through the API and transition: the row shows `#N` and `done`.
6. Connect Agency settings to a server that fails, `harness.agencyUrl + "/missing"`
   as the connection spec does: the badges disappear and no error is shown in
   the sidebar. Connect to the real URL again; they return.
7. Take a screenshot of the sidebar and attach it to the test report; the docs
   screenshot is taken the same way.

During implementation, check how `WorkspaceRowBadge` renders on web
(`aria-label`, role) and assert through it, as the existing specs do with
react-native-web.

### Visual evidence (required)

The implement stage records the badges on real Paseo sidebar rows and attaches
the recording to the ticket with `agency ticket attachment upload 52 FILE` (PNG,
WebM or MP4). The QA script `e2e/qa/workspace-badges.qa.ts`, run with
`mise run ui:qa:record -- e2e/qa/workspace-badges.qa.ts`, uses the e2e stack
with the real Paseo web app:

1. Set up three tickets: one with a mock agent that streams for a minute
   (`one-minute-stream`), so it stays `working`; one waiting for acceptance
   (`needs you`); one `done`. Screenshot the sidebar with all three states and a
   workspace without a ticket next to them.
2. Transition the working ticket to implement and screenshot its row showing
   `#N implement`, changed without a reload.
3. Transition it again to the human gate and screenshot its row turning to
   `needs you`.
4. Record steps 1–3 as a WebM clip (under a minute, 1280×720), and write the
   how-to-test steps in a Markdown file with the same base name.

Attach the clip, its Markdown steps and the three screenshots. These were
recorded and attached in the pull-request stage, because the request came after
implement: `workspace-badges.webm`, `workspace-badges.md` and
`badges-1-states.png`, `badges-2-implement.png`, `badges-3-needs-you.png`.

### Other checks

`mise run check`, `mise run test`, `mise run docs:check` and
`mise run ui:test:e2e`. The API does not change, so `mise run integration` is
not needed.

## Known gaps

- Archived tickets show no badge (see [Old workspaces](#old-workspaces)).
- Badges cannot be clicked; the Command Center follow-up is described under
  [Interaction](#interaction).
- The sidebar polls the whole board snapshot while the app is focused. That is
  fine at today's sizes; a compact endpoint is the fallback.
