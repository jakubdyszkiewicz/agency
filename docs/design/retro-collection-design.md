# Retro collection design

Status: implemented. This document describes how Agency asks the agents of a ticket
for a retro when the ticket reaches `done`. It builds on
[ticket-retros-design.md](ticket-retros-design.md), which added retro records,
`agency ticket retro submit`, `agency ticket retro list`, their authorization and the
board's Retros section. This is the second of three increments; the third adds
a project-wide view and lead synthesis.

## Problem

Retros help only if agents write them. Today an admin has to put "submit a
retro" into stage prompts. That adds noise to every stage. It also misses the
agents that matter most: by the time a ticket is done, the agents of earlier
stages have been released, and released sessions cannot submit.

The goal is that the admin and the lead learn what went wrong and what would
help, without changing stage prompts. When a ticket reaches `done`, Agency asks
every stage agent that worked on it, once, for a free-text retro. Each agent
keeps its own context, because its Paseo session is idle but resumable.

## Goals and boundaries

- A new Project YAML section `spec.retro` with `enabled` (default `false`) and
  an optional `prompt` appended to Agency's built-in retro prompt. Without it, or
  with `enabled: false`, behavior is unchanged.
- Trigger: the ticket enters `done`. That can happen through a normal or
  verified final transition, through a merged pull request, or through an
  admin's transition out of a PR stage after the PR was closed.
- Recipients: each distinct Paseo session of a stage agent of the ticket. This
  covers the agents named by the workflow's stages, such as `ticket-owner` and
  `developer`. Reviewers are excluded. Each session is asked once.
- Delivery is durable and idempotent, the same as handoffs and wake-ups: it
  survives an Agency restart and never asks a session twice.
- A failed delivery never changes the ticket's stage. It shows in the status
  reason, in `agency ticket show` and on the board. An admin can ask again with
  `agency ticket retro request`.
- Archived tickets are never asked. Archiving cancels outstanding requests.
- The request message includes a short summary of facts Agency already records
  about the ticket.

Out of scope: per-workflow overrides, asking reviewers or the lead, reminders
to agents that do not answer, a project-wide retro view and lead synthesis,
and recording permission or idle waits. See Possible extensions.

## Terminology

| Term | Meaning |
| --- | --- |
| Retro request | Agency's durable request to one session to write a retro, stored as an `agent_handoffs` row with purpose `retro`. |
| Recipient | A Paseo session (named agent + runtime ID) that a retro request goes to. |
| Stage agent | A named agent that a stage of the ticket's workflow names in `agent`. |
| Asked session | A session that has a retro request on the ticket that is not canceled. |

## Approach

When a transaction moves a ticket into `done` and the project has
`spec.retro.enabled: true`, the same transaction inserts one retro request per
recipient into the existing `agent_handoffs` outbox. The handoff runner
delivers them as it delivers handoffs, answers and wake-ups: leased, retried
with backoff, ordered, one delivery per ticket at a time, and recovered after a
restart. A retro request does not move the ticket and does not change its
current agent. It only sends one message to the recipient's existing Paseo
session.

A released session's credential normally stops working at once (see
[auth-design.md](auth-design.md)). There is one narrow exception for the
`submitRetro` operation: a session with a retro request on the ticket may
submit retros while the ticket is not archived. No other operation changes.

### Recipients

Agency selects recipients in the transaction that enters `done`:

1. Stage agent names are the `agent` of every stage in the ticket's workflow,
   from the configuration that is current at that moment. Workflows are
   sequential, so a ticket in `done` has gone through every stage.
2. Recipients are the distinct `(name, agent_id)` pairs in `ticket_agents` for
   the ticket whose `name` is a stage agent name, `runtime` is `paseo` and
   `workspace_id` is set. Released rows count; the current agent counts too.
   The latest row of each pair supplies the host, workspace and auth binding.
3. Rows without a name (tickets claimed without a project agent) and rows of
   other runtimes are skipped.

Agency reuses one session per named agent on a ticket, so the usual result is one
request per stage agent. A named agent with two sessions (for example after an
admin's explicit re-claim) gets one request per session. Both sessions did
work, and each has its own context.

Reviewer agents are excluded by name. Configuration validation already
prevents a reviewer from reviewing its own stage. If one named agent is a
reviewer in one stage and the stage agent of another, its single session did
stage work and is asked. The lead is never a stage agent (validation forbids
it), so it is never asked.

### Idempotency

- A unique partial index on `agent_handoffs(ticket_id, agent_id) WHERE
  purpose = 'retro'` allows at most one request per session on a ticket.
  Inserts use `INSERT OR IGNORE`, so code paths that run again
  (an admin's request, a retried transaction) never create a second request.
- A sent request is never sent again. Like every handoff, delivery is at least
  once: a crash after Paseo accepted the message but before Agency recorded
  `sent` delivers the same request ID again after the lease expires. The
  message carries the request ID and tells the agent to end its turn if it has
  already answered that ID.
- `done` is terminal, so a ticket enters it only once. If an admin moves a
  ticket out of `done` in a later feature, the index still prevents asking the
  same session again.

### Delivery

A retro request row has these values:

| Column | Value |
| --- | --- |
| `purpose` | `retro` |
| `from_agent` | `agency` |
| `to_agent` | the recipient's agent name |
| `stage` | `done` |
| `stage_version`, `workflow_digest` | as for other handoffs, informational |
| `source_agent` | the recipient's `Agent` JSON (runtime, host, workspace, agent ID) |
| `agent_id` | the recipient's runtime ID, set at insert |
| `behavior` | `queue`, except for the combined PR-merge request below (`steer`) |
| `pull_request_id` | set only on the combined PR-merge request |

The handoff runner (`claimHandoff` and `deliver` in `handoffs.go`) handles
`retro` with its own branch:

- **Currency check at claim and before sending:** the ticket exists, is not
  archived, and is in `done`. Otherwise the request is canceled with
  `The ticket was archived or moved before the retro request was delivered`.
  Configuration changes do not cancel retro requests (no digest check), and
  turning `spec.retro` off later does not cancel requests that are already
  queued. Archiving stops them.
- **No session lookup or launch:** `agent_id` is set, so `Find` and `Create`
  are never called. Agency never creates a session for a retro. If the session no
  longer exists, the send fails.
- **No reassignment:** the ticket's `ticket_agents` rows are not changed, and
  collaboration is not canceled.
- **Send** goes to the recipient from `source_agent`, not to `t.Agent`.
- **Queued behavior:** `nextHandoff` already skips a `queue` delivery while its
  recipient is observed running, initializing or waiting for a permission. The
  final stage agent is usually still in the turn that requested the last
  transition, so its request waits for that turn to end. Released sessions are
  idle and get their requests at once.
- **Observation:** `ObservedAgents` today skips tickets in `done`. It gains the
  recipients of retro requests that are `pending` or `delivering` on unarchived
  tickets, so the busy check can see them. Once delivered, they are no longer
  observed.
- **Retries:** as for stage handoffs. A failed send is retried with the
  existing backoff (2 s, 4 s), and after three attempts the request is
  `failed`. Nothing waits on a retro, so Agency does not retry forever. Failed
  requests stay visible until an admin asks again (below) or archives the
  ticket.

Only one delivery of a ticket runs at a time (`handoffTickets`). A ticket has a
handful of recipients and each send takes about a second, so requests to
different sessions go out one after another within seconds.

### Stage-handoff filters

`agent_handoffs` rows that are not stage handoffs are excluded wherever Agency
looks for the ticket's stage handoff: `pendingHandoff`, `pendingHandoffCount`,
the `t.Handoff` query in `loadExecution`, and the `agent_handoffs_active`
unique index. Those places exclude `question` and `message` today; they will
exclude `retro` too, through one shared SQL fragment
(`stageHandoffPurposes`). A retro request therefore never makes a worker yield,
never blocks a transition and never shows as the ticket's handoff.

### Trigger points

`queueRetros(ctx, tx, t, config)` runs in each transaction that inserts a
`ticket_transitions` row with `to_stage = 'done'`:

| Path | Location |
| --- | --- |
| Transition without verification | `transitionAs` in `workflows.go` |
| Verified transition (checks, review, gates) when the attempt passes | `verifiedTransition` finish in `verification.go` |
| PR merged, or an admin moves a PR stage on after the PR was closed | `moveTicket` in `pull_request_observe.go` |

`queueRetros` returns immediately when `spec.retro` is absent or disabled, or
when the ticket has no recipients.

### Pull request merged into `done`

Today a merge that moves the ticket into `done` queues a `pull_request_merged`
wake-up. It tells the stage agent that the PR was merged, that it must stop
working on it, and that the ticket is done. With retros enabled, that agent
would get two messages in a row: "stop, end your turn" and then "write a
retro". The second could arrive before Agency sees the first turn running.

With `spec.retro.enabled` and the stage agent's session a recipient,
`moveTicket` therefore sends one combined message instead:

- it does not queue the `pull_request_merged` row;
- the stage agent's retro request gets `pull_request_id` and `behavior: steer`
  (it must stop work on the PR now, and it is normally idle waiting for
  GitHub);
- the retro message starts with the merge notice (the PR number, URL, and "the
  PR was MERGED; stop working on it: do not push, comment or run gh on it any
  more") and then asks for the retro.

Other recipients get the normal retro request. With retros disabled, or when
the merge moves the ticket to a stage other than `done`, the merge behavior is
unchanged.

An admin's transition out of a PR stage with a closed PR also enters `done` in
`moveTicket`. There is no merge notice in that case; recipients get the normal
request.

### The retro message

`retroMessage` builds the message at delivery time. Its facts reflect the
ticket when the request is sent. Example:

```text
Agency retro request 7QK4…: ticket 42 "Add CSV export" is done.
You worked on it as the developer agent (stages design and implement).
Agency asks every stage agent of a ticket once for a retro. This is not a new
assignment: do not change files, branches, pull requests or the ticket.
If you have already answered this request ID, end your turn now.

Write an honest retrospective of your work on this ticket, for the people who
maintain this project and Agency. Its purpose is to make the next ticket go
better, not to grade you. Cover, briefly and concretely:
- where you were blocked, confused, or missing information, and what you
  needed;
- what wasted time or effort, including repeated attempts, dead ends and
  waiting;
- what would have helped: changes to the prompts and instructions, AGENTS.md,
  the repository and its documentation, tooling and environment, or Agency
  itself (its CLI, workflow, messages and guidance).
Name specific files, commands, messages or steps. Say so if something worked
well and should stay. Do not repeat the facts below; explain them.

<spec.retro.prompt, when set, under "Project instructions for this retro:">

Facts Agency recorded for this ticket:
- Stages: design 1h12m (developer), implement 3h40m (developer), test 25m (tester). Total 5h17m from start to done.
- Failed transition attempts: implement → test 2 (check go-test failed 2 times; check lint failed once).
- Review of design: 3 rounds of 3; 4 findings: 2 fixed, 1 dismissed by an admin, 1 upheld.
- Human gates: design-approval waited 2h05m.
- Questions: Q1 in design, answered by the lead after 4m; Q2 in implement, escalated to an admin, answered after 1h10m.
- Messages: 1 from the lead, 2 from you and other agents.
- Pull request #123: 4 rounds; 3 review threads, 1 comment, 2 failed checks; merged by alice 6h after it was opened.
- Not recorded by Agency: tool permission prompts and idle time.

Submit the retro with:
agency ticket retro submit 42 --file - <<'EOF'
YOUR RETRO
EOF
Submit once, at most 16384 bytes. Then end your turn without further work.
Other agency ticket commands may be denied to you now; you do not need them.
```

The built-in prompt (the part from "Write an honest retrospective" to "explain
them.") is a constant in `internal/tickets/retro_requests.go`. It is quoted in
the documentation (`docs/workflows.md`). The message never asks the agent to
run `agency ticket show`: a released session cannot read the ticket, and the
message has everything it needs.

### Facts summary

The summary uses only data that Agency already stores and that a few indexed
queries per ticket can read. Lines with nothing to report are left out.

| Line | Source |
| --- | --- |
| Stages, time in each, agent of each, total | `ticket_transitions` (entry time of each stage until the next transition), workflow stage agents |
| "You worked on it as … (stages …)" | the stages whose agent is the recipient's name |
| Failed transition attempts per edge, with failed check names and counts | `transition_attempts` with status `failed` (`result.checks[].status`, `result.error`) |
| Reviews: rounds used of max, findings by final status | `reviews`, `review_findings` |
| Human gates and wait time | `human_approvals` (`created_at` until `accepted_at`) |
| Questions: label, stage, escalated or not, who answered, wait | `ticket_questions` |
| Messages: counts from the lead, an admin, and workers | `ticket_messages` |
| Pull requests: number, rounds, items by kind, escalations, outcome, time to merge | `pull_requests`, `pull_request_items` |
| Not recorded | fixed line |

Waits for tool permissions and for input are only observed live by the agent
state monitor; Agency does not store them. The summary says so instead of
guessing. Gates and questions cover the recorded waits for people.

Each list is capped (at most 10 entries per line, then "…and N more"), and the
summary is at most about 40 lines. A long ticket therefore cannot produce an
oversized message.

## Submitting as an asked session

### Server

`authorize` in `internal/server/auth.go` keeps every existing check: the
`ticket:transition` scope, the route's ticket equal to the token's ticket, and
a session binding. Only for `SubmitRetro`, when `AuthAgent` fails (the session
is released), it tries `Store.AuthRetroAgent(ctx, ticketID, project, name,
session)`:

```sql
SELECT a.agent_id FROM ticket_agents a JOIN tickets t ON t.id = a.ticket_id
WHERE t.id = ? AND t.project = ? AND t.archived_at IS NULL
  AND a.name = ? AND a.auth_session_id = ?
  AND EXISTS (SELECT 1 FROM agent_handoffs h WHERE h.ticket_id = t.id
              AND h.purpose = 'retro' AND h.agent_id = a.agent_id AND h.status <> 'canceled')
ORDER BY a.id DESC LIMIT 1
```

No other operation accepts an asked but released session, so it still cannot
read the ticket, transition, ask, message, review or upload.

### Store

`SubmitRetro` checks a worker with `workerOf` (current session) first. If that
fails, it checks `retroRecipientOf` in the same transaction: the same
conditions as above, returning the latest matching `ticket_agents` row, which
is stored as `ticket_agent_id`. The recorded stage is `done`. Everything else
is unchanged: the body rules, `ErrConflict` for archived tickets and
`ErrAgentConflict` for anyone else.

An asked session may submit more than one retro, like the current agent. Its
permission ends when the ticket is archived. A request that failed still lets
the session submit: Agency cannot be sure the message did not arrive.

## Visibility and admin retry

### Ticket

`Ticket` gains `retro_requests` (admin and lead `getTicket` only, like
`retro_count`; absent for workers, in board snapshots and in transition
responses). It lists every retro request of the ticket, oldest first:

```yaml
retro_requests:
  - id: 7QK4…
    agent_name: developer
    agent_id: 0f6c…
    status: sent          # pending | delivering | sent | failed | canceled
    attempts: 1
    retros: [R1]          # labels of retros this session submitted
  - id: 9XPA…
    agent_name: tester
    agent_id: 77b1…
    status: failed
    attempts: 3
    error: "paseo: agent 77b1… not found"
    retros: []
```

### Status

The ticket's status stays `done`. Its `status_reason`, which is empty in
`done` today, reports outstanding work:

| Requests | `status_reason` |
| --- | --- |
| any `failed` | `Retro request to the tester agent failed: paseo: agent 77b1… not found` (`… and 1 more` when several failed) |
| none failed, any `pending` or `delivering` | `Asking 2 agents for a retro` |
| otherwise | empty, as today |

The board snapshot reads one aggregate query (count of pending/delivering
requests and the first failed request per ticket) for unarchived `done`
tickets, so board status reasons match `getTicket`.

### `agency ticket show`

The Retros section added by the previous increment now also lists requests
when there are any:

```markdown
## Retros

2 retros recorded. Read them with `agency ticket retro list 42`.

Agency asked 3 agents for a retro:
- the ticket-owner agent: sent, answered with R1
- the developer agent: sent, no retro yet
- the tester agent: failed after 3 attempts: paseo: agent 77b1… not found.
  Ask again with `agency ticket retro request 42`.
```

The section appears when there are retros or requests. The front matter gains
`retro_requests: 3` next to `retros: 2`.

### Admin retry: `agency ticket retro request`

A new operation lets an admin ask again or ask for the first time:

```text
agency ticket retro request [--server URL] [-o json] ID
```

`POST /api/v1/tickets/{id}/retros/requests` (`requestRetros`) needs the
admin's `tickets:manage` scope. In one transaction it:

1. reads the ticket: 404 if missing; 409 if archived (`archived tickets are
   not asked for retros`) or not in `done` (`retros are requested when the
   ticket is done`);
2. inserts requests for recipients that have none (for example when the
   ticket reached `done` while `spec.retro` was disabled, or a request was
   never created);
3. resets `failed` requests to `pending` with zero attempts, the same way a
   stage handoff is retried;
4. leaves `pending`, `delivering` and `sent` requests alone, so no session is
   asked twice.

It does not require `spec.retro.enabled`: it is an explicit admin action. It
returns the ticket's requests (`200`, array of `RetroRequest`). The CLI prints
them as in `ticket show`. Leads cannot call it (see Possible extensions).

### Board

- `shared/board.ts`: the `Ticket` schema gains optional `retro_requests`; a
  `requestRetros` RPC (input `serverUrl`, `ticketId`).
- `server/tickets.ts`: `requestRetros` calls `api.requestRetros` with the
  board's admin token.
- `client/retros.tsx`: the Retros section is also shown when there are
  requests but no retros yet. Below the header it lists each asked agent with a
  chip: `answered R1`, `asked`, `asking`, `failed` (with the error as the
  title). When a request failed, an **Ask again** button calls `requestRetros`
  and refreshes the ticket.
- `client/ticket-details.tsx`: a `done` ticket whose `status_reason` starts
  with `Retro request` shows a warning banner with the reason and the hint to
  ask again in the Retros section.
- `OVERVIEW.md` describes this.

## Project YAML

```yaml
spec:
  retro:
    enabled: true
    prompt: |
      Also say whether the design document template fit this ticket.
```

| Field | Default | Meaning |
| --- | --- | --- |
| `spec.retro.enabled` | `false` | Ask each stage agent of a ticket for a retro when the ticket reaches `done`. |
| `spec.retro.prompt` | empty | Extra instructions appended to Agency's built-in retro prompt under "Project instructions for this retro:". |

Validation (`workflow.Config.Validate`): `enabled: true` requires a `paseo`
`agentRuntime`, like `spec.lead` (`spec.retro requires a paseo
agentRuntime`). `prompt` is free text. Unknown fields are rejected as
everywhere else. `spec.retro` with `enabled: false` and a prompt is valid and
does nothing.

`Spec` gains `Retro *Retro` with `omitempty`, so stored configurations
without it, and their digests, do not change.

Per-workflow overrides are not part of this change. If they are needed later,
`spec.workflows.<name>.retro` with the same fields would override the project
default for that workflow's tickets.

## Data model

There is no new table. Migration 14 → 15:

```sql
DROP INDEX agent_handoffs_active;
CREATE UNIQUE INDEX agent_handoffs_active ON agent_handoffs(ticket_id)
  WHERE status IN ('pending','delivering','failed') AND purpose NOT IN ('question','message','retro');
CREATE UNIQUE INDEX agent_handoffs_retro ON agent_handoffs(ticket_id, agent_id) WHERE purpose = 'retro';
PRAGMA user_version = 15;
```

The existing `agent_handoffs_due` index covers due retro requests. Deleting a
ticket already deletes its `agent_handoffs` rows. Archiving already cancels
`pending` and `failed` rows of every purpose; a `delivering` request fails the
currency check before sending.

### Alternatives considered

- **Hand the done ticket to each stage agent in turn** (the option named in
  the previous design). Each recipient would become the ticket's current agent
  in turn, so the normal credential rule would apply. Agency would then need to
  know when one agent has finished before it activates the next: wait for a
  retro, an idle observation or a timeout. That is slow, is fragile when an
  agent never answers, rewrites the ownership history of a finished ticket, and
  conflicts with the PR-merge notification. The narrow `submitRetro` exception
  lets all requests go out in parallel and leaves the ticket alone.
- **A separate `retro_requests` table with its own delivery loop.** That is
  clearer to query, but it would duplicate the lease, backoff, ordering,
  per-ticket serialization, busy check and restart recovery of the handoff
  runner. A `purpose` and two indexes are cheaper, and the existing
  `question`/`message` purposes are precedent.
- **Adding retro instructions to the last stage prompt.** That reaches only
  the final agent and changes every stage prompt, which the ticket rules out.
- **Two messages on PR merge (notification, then request).** That is simpler
  in code, but the agent gets "end your turn" and "write a retro" back to back,
  and the second can arrive mid-turn. One combined message is clearer for the
  agent.
- **Retrying failed requests forever**, like answers and messages. A missing
  session will never come back, so endless retries add noise and load for
  nothing. Three attempts and an explicit admin retry follow the stage-handoff
  pattern.
- **Skipping sessions that already submitted a retro.** This saves a message
  but complicates the combined merge message and makes "asked once" depend on
  timing. The prompt instead tells an agent that already submitted to add only
  what is new.
- **A `ticket:retro` scope.** As in the previous design: existing tokens never
  gain new scopes, and the released sessions that need this are exactly the
  ones with old tokens.

## Affected components

| Area | Change |
| --- | --- |
| `internal/workflow/config.go` | `Spec.Retro`, `Retro{Enabled, Prompt}`, validation. |
| `internal/tickets/retro_requests.go` (new) | `purposeRetro`, recipient selection, `queueRetros`, `RequestRetros`, `retroRequests` (load for a ticket), status reason, facts summary, built-in prompt, `retroMessage`, `AuthRetroAgent`, `retroRecipientOf`. |
| `internal/tickets/handoffs.go` | `retro` branch in claim and execute (currency, no lookup or launch, no reassignment, send to the recipient); shared `stageHandoffPurposes` filter. |
| `internal/tickets/workflows.go`, `verification.go`, `pull_request_observe.go` | Call `queueRetros` when entering `done`; combined merge request in `moveTicket`. |
| `internal/tickets/pull_request_observe.go` | `pendingHandoffCount` uses the shared filter. |
| `internal/tickets/status.go` | `done` status reason; `ObservedAgents` adds recipients of outstanding requests. |
| `internal/tickets/board.go` | Aggregate retro request state for `done` tickets. |
| `internal/tickets/retros.go` | `SubmitRetro` accepts asked sessions. |
| `internal/tickets/store.go` | Migration 15; `Ticket.RetroRequests`; `Get` loads requests for non-worker views. |
| `internal/server/auth.go` and a handler | `SubmitRetro` fallback; `RequestRetros` admin scope `tickets:manage`; handler. |
| `internal/apimapping` | `ToRetroRequest`; `retro_requests` on `Ticket`; `Spec.retro` round-trip. |
| `internal/cli/retro.go`, `internal/ticketoutput` | `agency ticket retro request`; requests in `ticket show`. |
| `openapi/openapi.yaml` and generated code | See below. |
| Board plugin | Schema, RPC, Retros section, banner. |
| `e2e/` | A retro scenario (see Test plan). |

## OpenAPI

```yaml
  /api/v1/tickets/{id}/retros/requests:
    post:
      operationId: requestRetros
      description: "Asks the ticket's stage agents for a retro: creates missing requests and retries failed ones. Sessions already asked are not asked again. Admins only; the ticket must be done and not archived."
      parameters: [id path parameter]
      responses: 200 array of RetroRequest, 401, 403, default Error (404 unknown ticket, 409 archived or not done)
```

New schemas:

```yaml
    RetroConfig:
      type: object
      additionalProperties: false
      description: Automatic retro collection when a ticket reaches done.
      properties:
        enabled: {type: boolean, description: Ask each stage agent of a ticket for a retro when the ticket reaches done. Default false.}
        prompt: {type: string, description: Extra instructions appended to Agency's built-in retro prompt.}
    RetroRequest:
      type: object
      additionalProperties: false
      required: [id, agent_name, agent_id, status, attempts, retros, created_at]
      properties:
        id: {type: string}
        agent_name: {type: string, description: The stage agent asked.}
        agent_id: {type: string, description: Its Paseo session.}
        status: {type: string, enum: [pending, delivering, sent, failed, canceled]}
        attempts: {type: integer}
        error: {type: string, description: Last delivery error.}
        retros: {type: array, items: {type: string}, description: Labels of retros this session submitted on the ticket.}
        created_at: {type: string, format: date-time}
```

`Spec` gains `retro: {$ref: '#/components/schemas/RetroConfig'}`. `Ticket`
gains:

```yaml
        retro_requests:
          type: array
          items: {$ref: '#/components/schemas/RetroRequest'}
          description: Retro requests Agency sent to the ticket's stage agents, oldest first. Returned by getTicket to admins and the project lead; absent for workers and in board snapshots.
```

The `submitRetro` description changes to "The ticket's current agent, a stage
agent session Agency asked for a retro, or an admin." `mise run generate`
regenerates the Go server and client and the board's TypeScript client.

Authorization summary, extending the table in the previous design:

| Operation | Admin | Project lead | Ticket's current agent | Asked (released) session | Other agents |
| --- | --- | --- | --- | --- | --- |
| `submitRetro` | `tickets:manage` | denied | `ticket:transition` | `ticket:transition`, until archived | denied |
| `requestRetros` | `tickets:manage` | denied | denied | denied | denied |
| `getTicket` `retro_requests` | included | included (own project) | omitted | n/a | n/a |

## CLI

- `agency ticket retro request [--server URL] [-o json] ID`, in
  `internal/cli/retro.go`. Markdown output: front matter `kind:
  retro_request_list`, `ticket_id`, `count`; the heading `# Ticket 42: retro
  requests`; and the same list as in `ticket show`. `-o json` prints the
  array.
- `agency ticket retro` usage lists `request`.
- `agency ticket show` shows requests as above.
- `docs/cli.md` is regenerated with `mise run docs:generate`.

No environment variables change.

## Documentation

- `docs/project-yaml.md`: a **Retros** section for `spec.retro` with the
  example, the field table and the validation rule; the field in the document
  field list.
- `docs/features.md`: the Retros section describes automatic collection
  (trigger, recipients, reviewers excluded, asked once, durable, combined with
  the merge notice, failure and retry, archived tickets), with a new diagram
  `docs/diagrams/retro.svg`: a ticket enters `done` (by transition or merge),
  Agency queues one request per stage agent session, each session submits with
  `agency ticket retro submit`, the admin and the lead read them; reviewers are
  not asked. Current boundaries: remove "no automatic collection", keep no
  project-wide view and no reminders.
- `docs/workflows.md`: **Record a retro** gains "Collect retros automatically":
  enabling `spec.retro`, the built-in prompt verbatim, the facts summary,
  `agency ticket retro request`, and archiving only after the retros arrive (the
  Paseo workspace and its sessions are archived with the ticket).
- `docs/pull-requests.md` and `docs/pull-request-design.md`: a merge into
  `done` with retros enabled sends one combined message.
- `docs/auth-design.md`: the asked-session exception and `requestRetros`.
- `docs/project-leads.md`: the lead reads automatically collected retros like
  any other; it cannot request them.
- `docs/ticket-retros-design.md`: point "Letting released agents submit" and
  Possible extensions at this document.
- `README.md`: one sentence in the Retros subsection.
- `plugins/paseo-agency-ui/OVERVIEW.md`: requests and Ask again.
- `docs/cli.md`: regenerated.
- This document: status set to implemented, with implementation notes.

The lifecycle diagram `workflow.svg` does not change: `done` stays terminal,
and collection happens after it, shown in the new retro diagram.

## Test plan

### Unit tests

`internal/workflow/config_test.go`:

- `spec.retro` parses; unknown fields are rejected; `enabled: true` without a
  paseo runtime is invalid; absent `retro` leaves the stored JSON and digest
  unchanged.

`internal/tickets/retro_requests_test.go`:

- Recipient selection: with stage agents `developer` and `tester` and reviewer
  `reviewer`, a ticket whose `ticket_agents` hold developer (several rows, one
  session), reviewer and tester gets requests for developer and tester only. A
  second developer session gets its own request. Rows without a name or with
  another runtime are skipped. An agent that is a reviewer in one stage and
  the stage agent of another is asked.
- Disabled or absent `spec.retro`: entering `done` by each trigger path queues
  nothing.
- Each trigger queues in the same transaction as the move. They are:
  unverified transition, verified transition, PR merge, and an admin moving a
  closed PR on.
- Idempotency: running `queueRetros` twice, and `RequestRetros` after it,
  leaves one request per session. `RequestRetros` resets only failed requests,
  adds missing ones and returns 409 for archived or unfinished tickets.
- Delivery with a fake executor: each request is sent once to the recipient's
  host and session. `ticket_agents`, the stage and the current agent are
  unchanged. A redelivery after an expired lease reuses the same request ID.
  Archiving or a moved ticket cancels a request. A `queue` request waits while
  the observer reports the recipient running. Three failed sends set `failed`,
  and the ticket stays in `done`.
- Filters: a pending retro request does not set `next_action: yield`, does not
  appear as `t.Handoff`, and does not block `pendingHandoff`.
- PR merge into `done` with retros enabled: no `pull_request_merged` row; the
  stage agent's request has `pull_request_id` and `steer`, and its message
  starts with the merge notice. With retros disabled, the existing merged
  wake-up is unchanged.
- The message: a golden test of `retroMessage` for a fixture ticket covers the
  built-in prompt, the project prompt, the recipient's stages, every facts line
  and the caps.
- Status: `done` reasons for failed, outstanding and finished requests; the
  board snapshot matches `Get`.
- `ObservedAgents` includes recipients of outstanding requests, and not after
  delivery or archive.
- `SubmitRetro`: a released, asked session submits (`stage done`, its
  `ticket_agent_id`); a released session without a request, a reviewer, a
  canceled request and an archived ticket are rejected.
- Migration 14 → 15 recreates the indexes; a second retro request for the same
  session violates the unique index.

`internal/server` (table-driven, next to `lead_auth_test.go`):

- `requestRetros`: admin with `tickets:manage` 200, with `tickets:read` 403;
  lead 403; worker 403.
- `submitRetro`: an asked, released session 201; a released session that was
  not asked 403; the asked session's `getTicket`, `transitionTicket` and
  `listRetros` 403.
- `getTicket` includes `retro_requests` for admin and lead, not for the
  worker.

`internal/cli/retro_test.go` and `internal/ticketoutput/output_test.go`:
`request` flags and output; the requests list in `ticket show`.

### Integration tests (`integration/`)

All specs use the Paseo mock provider and assert on what Agency records and on
the sessions' timelines (`agentLogs`), counting a request by its `Agency retro
request <ID>` line:

1. **Normal transition, reviewers excluded.** A project with
   `spec.retro.enabled` and a prompt; workflow `design` (developer, reviewed by
   `reviewer`) → `implement` (tester). Run the review to approval, hand off to
   the tester, and move the ticket to `done`. Then: the developer and tester
   timelines each contain exactly one request, with the project prompt and
   the facts (stages, the review); the reviewer's timeline contains none.
   `retro_requests` lists two `sent` requests. The released developer submits
   with its own credential (201), and the request shows `retros: [R1]`. The
   reviewer's credential gets 403, and the developer's `ticket show` gets 403.
2. **PR merge.** A workflow whose last stage is a PR stage. Merge on the fake
   GitHub; the ticket moves to `done`; the PR stage agent's timeline has
   exactly one new message, and it contains both the merge notice and the
   retro request (no separate merged notification). Other stage agents get
   one request each.
3. **Disabled.** The same project without `spec.retro` (and with
   `enabled: false`): reaching `done` by transition and by merge creates no
   requests; `retro_requests` is absent or empty; no timeline gets a request
   (checked with `Consistently` for a few seconds). The merged notification is
   unchanged.
4. **Restart.** Ticket A reaches `done`; Agency is stopped right after the
   transition response and started again. Ticket B reaches `done`; all its
   requests are `sent`; Agency is restarted. For both, every recipient's timeline
   contains exactly one request (checked again with `Consistently` after the
   restart), and an asked, released session can still submit after the
   restart.
5. **Failure, retry, archive.** Make one recipient's delivery fail by
   archiving its session in Paseo with the SDK, as the agent-stop spec does,
   before the ticket reaches `done`. If Paseo resumes archived sessions on
   send, the implementation picks another reliable way and records it in the
   implementation notes. The request ends `failed`; the ticket stays in
   `done`; `status_reason` and `ticket show` report it. `agency ticket retro
   request` resets it and Agency tries again. Archiving the ticket cancels
   outstanding requests, `agency ticket retro request` then fails with 409, and
   the asked session can no longer submit.

### Board tests

- `shared/board.test.ts`: the `retro_requests` schema.
- `server/tickets.test.ts`: `requestRetros` calls the API with the token.
- `e2e/board.spec.ts`: a done ticket with requests (one answered, one failed)
  shows the asked agents with their states and the banner; **Ask again**
  calls the API and the failed request becomes pending.

### Real-agent E2E (`e2e/`)

This change adds a message that real agents must act on, and released
sessions must submit with their own credentials. A new scenario labeled
`retro` uses a two-agent workflow with `spec.retro.enabled`. It asserts that
each stage agent session submits exactly one retro after the ticket reaches
`done` (author, agent name and stage `done` in `retro list -o json`). It does
not assert on wording. It runs once with `mise run e2e --
--label-filter=retro` before the PR.

### Checks before committing

`mise run generate` with a clean diff, `mise run docs:generate`,
`mise run fmt`, `mise run check`, `mise run test`, `mise run docs:check`,
`mise run integration`, `mise run ui:test:e2e`, and the `retro` E2E
scenario.

## Possible extensions

- Per-workflow `retro` overrides.
- Letting the lead request retros for its project's tickets.
- Reminding a session that received a request but has not answered, or
  re-asking a `sent` session on an admin's explicit `--again`.
- Recording observed permission and idle waits so the facts summary can
  include them.
- The project-wide retro view and lead synthesis: implemented, see
  [project-retros-design.md](project-retros-design.md).

## Implementation notes

- Each request gets three delivery attempts in total (the first send and two
  retries with the stage-handoff backoff), then it is `failed`.
- The board reads requests with two RPCs, `ticket.retro.requests` (from
  `getTicket`, since snapshots omit the list) and `ticket.retro.ask`
  (`requestRetros`). Board snapshots carry only the aggregate through the
  ticket's status reason, which the banner uses.
- `ObservedAgents` adds the recipients of `pending` and `delivering` retro
  requests with one extra query joined to `ticket_agents` for the host.
- The integration failure spec makes delivery fail by archiving the recipient's
  Paseo session before the ticket is done. It checks that the request fails,
  the ticket stays `done` and the status reason and `ticket show` report it.
  Resetting a failed request, redelivery with the same ID, archive
  cancellation and every trigger path are covered by unit tests.
- The distinct sessions of one named agent are found from `ticket_agents`
  alone: rows without a name, with another runtime or without a workspace are
  skipped, and a reviewer's own session is never a recipient because only
  agents named by stages are.
