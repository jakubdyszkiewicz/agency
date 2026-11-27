# Ticket retro design

Status: implemented. This document describes how agents record a free-text
retrospective ("retro") on a ticket: what went wrong, where they were blocked or
confused, what wasted effort, and what would help next time. The feedback can
be about anything: prompts, AGENTS.md, the repository, tooling, the environment
or Agency itself.

This is the first of three increments. Later tickets add automatic collection
when a ticket reaches `done` and a project-wide view with lead synthesis. This
increment adds only the records, the API, the CLI, `ticket show` and the board.
It is useful on its own, because an admin can tell agents in a stage prompt to
submit a retro.

## Goals and boundaries

- A ticket's current agent can record any number of retros on its ticket, in
  any stage including `done`, with its existing ticket credential.
- An admin can also record retros, for example to add an operator's view.
- The admin and the project's lead (for its own project only) can read a
  ticket's retros: with `agency ticket retro list`, as a count and pointer in
  `agency ticket show`, and in the board's ticket details.
- A retro is free text. There are no categories, ratings or other structured
  fields yet.
- Retros are kept when a ticket is archived and removed when it is deleted.
- Retros are append-only. There is no edit or delete operation; a correction is
  a new retro.

Out of scope: automatic collection, notifications to anyone when a retro is
recorded, a project-wide list, lead synthesis, structured fields, editing and
deleting individual retros, and changes to the default agent instructions.
See Possible extensions.

## Terminology

| Term | Meaning |
| --- | --- |
| Retro | One free-text record on a ticket, written by one author. |
| Author | The authenticated subject that recorded the retro, for example `project/agency/ticket/10/agent/developer` or `admin/alice`. |
| Label | The per-ticket identifier `R1`, `R2`, … in submission order, like `Q1` for questions and `M1` for messages. |

## Approach

A retro is a new ticket-scoped record with its own table and two operations on
`/api/v1/tickets/{id}/retros`: `POST` records one, `GET` lists them oldest
first. The design follows the existing questions and messages:

- the server derives the author, the named agent, the session and the stage
  from the verified token and the ticket, never from the request body;
- the store checks a worker's session binding in the same transaction as the
  insert, so a handoff cannot race the authorization;
- per-ticket numbers and labels (`R1`) make retros easy to refer to in text.

Unlike questions and messages, a retro is not delivered to anyone and does not
change the ticket's status, stage, `updated_at` or the agent's turn. Recording
one never makes a worker yield.

### Alternatives considered

- **Attachments with a text MIME type.** Workers can already upload files, but
  attachments have no author role semantics for reading (workers can list every
  attachment of their ticket), are meant for evidence, and are deleted by their
  owner. The read rules here are different (workers cannot read retros), so a
  separate record is clearer and keeps the later project-wide view a simple
  query.
- **Messages to the lead.** A message is delivered and wakes the lead. A retro
  must be quiet and must also work without a lead.
- **A field on the ticket.** One field cannot hold several authors' retros or
  their stage and time.
- **A new `ticket:retro` worker scope.** Agency never grants new scopes to existing
  tokens, so credentials of agents already running would not be able to submit.
  Submitting reuses `ticket:transition`, the scope that already covers a
  worker's other writes to its own ticket that are not reviews or attachments
  (questions and messages). See Authorization.
- **Letting released agents submit.** Only the ticket's current agent session
  holds a usable credential: a handoff releases the previous session and its
  credential stops working at once (see [auth-design.md](auth-design.md)). A
  retro-only exception for released sessions would weaken that rule for every
  ticket. This increment keeps the rule. The automatic-collection increment
  ([retro-collection-design.md](retro-collection-design.md)) adds one narrow
  exception for `submitRetro`: a session Agency asked for a retro may submit it
  after it was released.

## Data model

Migration 13 → 14 adds one table:

```sql
CREATE TABLE ticket_retros (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ticket_id INTEGER NOT NULL,
  number INTEGER NOT NULL,
  stage TEXT NOT NULL,
  author TEXT NOT NULL,
  agent_name TEXT NOT NULL DEFAULT '',
  ticket_agent_id INTEGER,
  agent_id TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE (ticket_id, number)
);
PRAGMA user_version = 14;
```

| Column | Meaning |
| --- | --- |
| `number` | `MAX(number) + 1` for the ticket, allocated in the insert transaction. The label is `R` + number. |
| `stage` | The ticket's stage when the retro was recorded (`backlog` for an unstarted ticket, `done` after completion). |
| `author` | The token subject. |
| `agent_name` | The worker's named agent; empty for an admin. |
| `ticket_agent_id` | The `ticket_agents` row of the worker's assignment (named agent + session); NULL for an admin. It ties the retro to the exact stage visit and session, which the later collection ticket uses to avoid asking twice. Not exposed in the API. |
| `agent_id` | The worker's runtime session ID (the Paseo agent ID); empty for an admin. |
| `created_at` | RFC 3339 UTC with nanoseconds, like other records. |

`Store.DeleteTicket` deletes the ticket's rows in the same transaction as the
other ticket data (`DELETE FROM ticket_retros WHERE ticket_id = ?`). Archiving
does not touch them.

### Store API (`internal/tickets/retros.go`)

```go
const MaxRetroText = 16 << 10 // bytes, after trimming

type Retro struct {
    TicketID  int64
    Number    int
    Label     string
    Stage     string
    Author    string
    AgentName string
    AgentID   string
    Body      string
    CreatedAt time.Time
}

func (s *Store) SubmitRetro(ctx context.Context, ticketID int64, c Caller, body string) (Retro, error)
func (s *Store) Retros(ctx context.Context, ticketID int64) ([]Retro, error)
```

`SubmitRetro`, in one write transaction:

1. Trims surrounding whitespace from the body. An empty body is `ErrInvalid`
   (`retro is required`); invalid UTF-8 or more than `MaxRetroText` bytes is
   `ErrInvalid` (`retro must be valid UTF-8 of at most 16384 bytes`).
2. Reads the ticket (`ErrNotFound` if missing) and applies `checkProjectScope`.
3. Rejects archived tickets with `ErrConflict` (`archived tickets cannot record
   retros`). The record of an archived ticket is closed; its retros stay
   readable.
4. By caller role:
   - worker: `workerOf` verifies the named agent, runtime ID and session binding
     against the current, unreleased `ticket_agents` row and the project
     (`ErrAgentConflict` otherwise). The row ID, name and runtime ID are stored.
   - admin: no agent fields.
   - lead or unknown: `ErrForbidden`. The server already denies leads; this is
     defense in depth.
5. Allocates the number and inserts the row.

Nothing else changes: no `updated_at` bump, no handoff, no notification.

`Retros` reads the ticket (`ErrNotFound`), applies `checkProjectScope`, and
returns the rows ordered by `number` (equivalent to oldest first), or an empty
slice.

`Store.Get` sets `Ticket.RetroCount` from `SELECT count(*)` unless the request
is a worker view (`workerView(ctx)`), so workers never learn whether retros
exist. Board snapshots and transition responses do not count retros.

## Authorization

| Operation | Admin | Project lead | Ticket's current agent | Other agents |
| --- | --- | --- | --- | --- |
| `submitRetro` | `tickets:manage` | denied (403) | `ticket:transition`, active session | denied (403) |
| `listRetros` | `tickets:read` | `tickets:read`, own project only (other projects 404) | denied (403) | denied (403) |
| `getTicket` `retro_count` | included | included (own project) | omitted | n/a |

Implementation in `internal/server/auth.go`:

- the admin map gains `"SubmitRetro": "tickets:manage"` and
  `"ListRetros": "tickets:read"`;
- `leadScopes` gains `"ListRetros": "tickets:read"` only. `authorizeLead`
  already resolves the route's ticket to the lead's project and answers 404 for
  other projects;
- the worker map gains `"SubmitRetro": "ticket:transition"` only. The existing
  checks bind the route's ticket to the token subject and require an active
  session (`AuthAgent`), so agents of other tickets and released sessions get
  403.

Submitting reuses `ticket:transition` rather than a new scope. That scope already
covers asking questions and sending messages, and a credential issued before
this change can submit (new scopes would never reach existing tokens). Workers
get no read access: the ticket says they do not need it, and keeping retros
from workers lets an operator ask candid questions about other agents' work.

Operations missing from these maps are denied, so the new routes are
unreachable for any role not listed above.

## OpenAPI

New paths, following `listTicketMessages`/`sendMessage`:

```yaml
  /api/v1/tickets/{id}/retros:
    get:
      operationId: listRetros
      description: "Retros of the ticket, oldest first. Admins and the project's lead only."
      parameters: [id path parameter]
      responses: 200 array of TicketRetro, 401, 403, default Error
    post:
      operationId: submitRetro
      description: "Records a free-text retrospective on the ticket. The ticket's current agent or an admin; the author and stage come from the caller and the ticket."
      requestBody: RetroText
      responses: 201 TicketRetro, 401, 403, default Error
```

New schemas:

```yaml
    RetroText:
      type: object
      additionalProperties: false
      required: [body]
      properties:
        body:
          type: string
          minLength: 1
          maxLength: 16384
          description: Free text, at most 16384 bytes of UTF-8 after trimming surrounding whitespace.
    TicketRetro:
      type: object
      additionalProperties: false
      required: [ticket_id, number, label, stage, author, body, created_at]
      properties:
        ticket_id: {type: integer, format: int64}
        number: {type: integer}
        label: {type: string, description: 'Per-ticket identifier such as R1.'}
        stage: {type: string, description: The ticket's stage when the retro was recorded.}
        author: {type: string, description: Authenticated subject of the author.}
        agent_name: {type: string, description: The named worker agent that wrote it; absent for an admin.}
        agent_id: {type: string, description: Runtime session of the worker's assignment; absent for an admin.}
        body: {type: string}
        created_at: {type: string, format: date-time}
```

`Ticket` gains:

```yaml
        retro_count:
          type: integer
          description: Number of retros on the ticket. Returned by getTicket to admins and the project lead; absent for workers and in board snapshots.
```

`maxLength` counts characters, so the request validator catches gross abuse
early; the store enforces the byte limit. The 1 MiB request body limit in
`validation.go` is unchanged. Errors map as elsewhere: 400 invalid body, 403
denied, 404 unknown or hidden ticket, 409 archived ticket.

`mise run generate` regenerates `internal/api/api.gen.go` and the board's
TypeScript client. `internal/apimapping` gains `ToRetro`.

## CLI

New `agency ticket retro` command group in `internal/cli/retro.go`, dispatched
from `ticket()` next to `question` and `message`:

```text
agency ticket retro submit (-m TEXT | --file F) [--server URL] [-o json] ID
agency ticket retro list [--server URL] [-o json] ID
```

`submit`:

- exactly one of `-m` and `--file` is required; both or neither is a usage
  error. `--file -` reads standard input, so an agent can pass a multi-line
  retro with a heredoc;
- a body that is empty after trimming is rejected locally with the usage
  message; the server checks it again;
- a file larger than the limit is rejected locally before upload
  (`retro exceeds 16384 bytes`); the server remains authoritative;
- output: Markdown with front matter, `kind: retro`, `action: submit`,
  `ticket_id`, `retro: R1`, `stage`, and the text
  `# Ticket 10: retro R1 recorded` followed by
  `Stage design, by the developer agent. Thank you; the admin and project lead can read it.`;
  `-o json` prints the `TicketRetro`.

`list`:

- Markdown: `# Ticket 10: retros`, a count, then one section per retro,
  oldest first:

  ```markdown
  ## R1 · stage design · the developer agent · 2026-11-12T18:40:00Z

  > The design stage prompt does not say where design documents live.
  ```

  An admin author is shown as `admin alice`. Front matter: `kind: retro_list`,
  `ticket_id`, `count`;
- `-o json` prints the array (`[]` when empty).

`ticket` usage text and `agency --help` list `retro`. `docs/cli.md` is regenerated
with `mise run docs:generate`.

### `agency ticket show`

`ticketoutput.PrintTicket` follows the existing convention for related records
(messages are a pointer, not inlined): when `retro_count` is present and
positive, it adds

```markdown
## Retros

2 retros recorded. Read them with `agency ticket retro list 10`.
```

after the pull request and question sections, and `retros: 2` in the front
matter. With `-o json` the field is part of the ticket. Workers never see it
because the server omits the count.

## Board

- `shared/board.ts`: a `Retro` zod schema and a `getRetros` RPC definition
  (input `serverUrl`, `ticketId`; output the array), plus a small
  `retroAuthor(retro)` helper (`the developer agent` / `admin alice`).
- `server/tickets.ts`: `readRetros` calls `api.listRetros` with the board's
  admin token and validates the result, failing with an "update the Agency server"
  message on an incompatible response, like `readConversation`.
- `client/retros.tsx`: a **Retros** section in the ticket details' main column,
  after Conversation. Retros describe the whole ticket, not one stage, so the
  section lists all of them regardless of the stage selected in the stepper;
  each entry shows the label, the author, a stage chip, the relative time and
  the selectable body. The section is collapsible and hidden when the ticket has
  no retros. It loads with React Query while the details are open and refreshes
  with the board.
- `OVERVIEW.md` describes the section.

## Documentation

- `docs/features.md`: a **Retros** section (what they are, who writes and reads
  them, kept on archive, removed on delete, size limit) and a line in Current
  boundaries (no automatic collection or project-wide view yet).
- `docs/workflows.md`: a **Record a retro** section with the commands, the
  16 KiB limit, an example stage prompt that asks for a retro, and the read
  permissions; the Archive and delete section mentions retros.
- `docs/project-leads.md`: the lead can list retros of its project's tickets
  but not record them (Permissions).
- `docs/api.md`, `docs/operations.md` and `docs/auth-design.md`: the new
  operations in the authorization mapping.
- `README.md`: a short Retros subsection near the ticket collaboration text.
- `plugins/paseo-agency-ui/OVERVIEW.md`: the Retros section.
- `docs/cli.md`: regenerated.
- This document: status set to implemented with implementation notes.

No Project YAML fields or environment variables change.

## Test plan

### Unit tests

`internal/tickets/retros_test.go`:

- a worker and an admin submit; `Retros` returns them oldest first with labels
  `R1`, `R2`, author, agent name, runtime ID, stage and time;
- bodies are trimmed; empty or whitespace-only, invalid UTF-8 and bodies over
  `MaxRetroText` bytes are `ErrInvalid`, and exactly `MaxRetroText` is accepted;
- submitting in `backlog`, a working stage and `done` records that stage;
- a released session, another named agent, an agent of another ticket and a
  worker of another project are rejected (`ErrAgentConflict`); a lead caller is
  `ErrForbidden`;
- an archived ticket rejects submissions (`ErrConflict`) and still lists its
  retros;
- `DeleteTicket` removes the rows (checked with SQL);
- with a lead project scope, a ticket of another project is `ErrNotFound`;
- `Get` returns `RetroCount` for admin and lead contexts and omits it in a
  worker view;
- a database at version 13 migrates to 14 with the table.

`internal/server/retro_auth_test.go` (table driven, alongside
`lead_auth_test.go` and `agent_auth_test.go`):

- admin with `tickets:manage` submits, with `tickets:read` lists; missing
  scopes are 403;
- the lead lists in its project, gets 404 for another project's ticket and 403
  on submit;
- the current worker submits (201) and gets 403 on list; a worker of another
  ticket and a released session get 403 on submit;
- `getTicket` includes `retro_count` for admin and lead and omits it for the
  worker;
- request validation rejects an empty or oversized body with 400.

`internal/cli/retro_test.go`: flag validation (neither or both of `-m` and
`--file`, empty text, missing ID), `--file` and `--file -`, the local size
check, Markdown and JSON output for submit and list. A new
`internal/ticketoutput/output_test.go` checks that the Retros section and front
matter appear with a positive count and not without one.

### Integration tests (`integration/`)

A new spec, "lets the ticket's agent record retros that the admin and lead
read, and denies everyone else", with a project that has a lead, using the real
CLI with the agents' own credentials:

1. Dispatch a ticket; the worker submits with `-m` and with `--file` (and
   `--file -`), and a whitespace-only file is rejected with a non-zero exit.
2. The worker's `retro list` fails with 403; a worker of a second ticket cannot
   submit to the first.
3. The lead lists the retros oldest first (`-o json`, checking label, author,
   agent name, stage and time order) and cannot submit; a lead of another
   project gets not found.
4. The worker moves the ticket to `done` and submits again; the record has stage
   `done`. The admin submits too.
5. The admin's `ticket show` shows the count and pointer, and `-o json` has
   `retro_count`; the worker's `ticket show` has neither.
6. Archive: the list is unchanged and a new submission fails. Delete: the
   ticket and its retros are gone (list returns not found).

The existing "enforces ticket agent access across handoffs" spec gains one
check: after a handoff, the released agent's `retro submit` fails.

### Board tests

- `shared/board.test.ts`: the `Retro` schema and `retroAuthor`.
- `server/tickets.test.ts`: `readRetros` calls the API with the token and
  rejects an incompatible response.
- `e2e/board.spec.ts`: a test that records two retros on a ticket through the
  Agency API (worker and admin), opens the ticket details and checks that the
  Retros section shows both oldest first with author and stage, and that a
  ticket without retros has no Retros section.

### Checks before committing

`mise run generate` with a clean diff, `mise run docs:generate`,
`mise run check`, `mise run test`, `mise run docs:check`,
`mise run integration` and `mise run ui:test:e2e`. The real-model E2E
suite is not run: this change does not alter what agents are told.

## Possible extensions

- Automatic collection when a ticket reaches `done`, asking each stage agent
  once: implemented, see [retro-collection-design.md](retro-collection-design.md). `ticket_agent_id` lets Agency see which assignments already
  submitted.
- A project-wide list (`agency project retro list`) and lead synthesis: implemented,
  see [project-retros-design.md](project-retros-design.md).
- Structured fields or categories once enough free-text retros show what is
  worth structuring.
- Mentioning retros in the default agent instructions.

## Implementation notes

- `docs/api.md` and `docs/operations.md` do not list operations individually, so only `docs/auth-design.md` gained the mapping rows.
- The board's Retros section polls every 15 seconds and refreshes when the ticket's `updated_at` changes. Because a retro does not touch `updated_at`, a new retro appears on the next poll.
- The CLI reads at most four times the limit from standard input before the local size check, so an endless stream cannot exhaust memory.
