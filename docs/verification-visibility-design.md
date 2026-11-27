# Verification visibility design

Status: implemented. This document describes how a ticket's worker, its project
lead and the admin see, from the CLI, which checks Agency ran when the ticket last
moved and which verification the current stage will run when the worker asks to
leave it. Workers get this without project-level read access.

## Problem

A worker cannot see which checks Agency ran or will run for its stage, so it
repeats them by hand. The retro on ticket 12 (pull-request stage, ticket-owner)
reported:

- `agency ticket show 12` only said `implement → pull-request: passed (attempt 6NH2…)`,
  without any checks.
- `agency project show agency` returns 403 for a worker token, so the worker could not
  read the stage's verification either.
- To be safe it re-ran generate, check, test, docs:check, integration and board
  e2e: about three minutes of work Agency had already verified.

Why `ticket show` listed no checks: the implement stage has both checks and an
agent review. Agency ran the checks on the attempt that handed the work to the
reviewer (status `waiting_for_review`). Once the reviewer approved that commit,
the final attempt skipped the checks because they had already passed on the
approved commit (`skipChecks` in `verifiedTransition`). That final attempt is the
ticket's latest verification, and its `checks` array is empty. Nothing in the
record says the checks were reused, so the output looked like nothing ran.

`ticket show` prints a check only as part of the full result, with the last 32 KiB
of stdout and of stderr each. That is too long for routine reading, and a
worker that wants older attempts has no CLI command: `GET
/api/v1/tickets/{id}/verifications` (`listVerifications`) already allows ticket
tokens with `ticket:read`, but only the board and raw HTTP use it.

Nothing tells a worker what its own stage will verify. The stage definition is
only in the project configuration, which workers cannot read, and the agent
instructions say only that "a transition may run server-side checks".

## Goals and boundaries

- `agency ticket show ID` (and the `instructions`, transition and dispatch output
  that share its renderer) summarises the last attempt's checks in one line,
  for example `check passed 5.9s · test passed 3.4s · integration timed_out (30m0s)`.
- When the last attempt reused checks that passed on the approved commit, the
  summary says so and names the attempt that ran them.
- `agency ticket verification list ID [-o json]` shows every attempt: checks with
  name, command, working directory, status, exit code, duration and error,
  review and gates, with long output cut to a tail and a pointer to `-o json`.
- The ticket response states what leaving the current stage verifies: check
  names, commands, working directories and timeouts, the review and the gates.
  The worker reads only its own ticket's stage, never the project
  configuration.
- The rendered stage guidance tells agents that Agency runs these checks when they
  transition and reports each result, so they need not repeat checks that
  already passed; they still run whatever they need while working.

Out of scope: board changes beyond the regenerated client, filtering or paging
the history, reusing checks across tickets, and any change to which checks run
or when.

## Approach

Three small changes, each on an existing path:

1. **Stage verification on the ticket.** `Ticket` gains `stage_verification`,
   the `Verification` definition of the current stage (the same schema as a
   stage's `verification` and an attempt's `definition`). The store sets it
   with the rest of the stage guidance in `addGuidance`, so every response that
   carries the stage prompt also carries it: `getTicket`, transition, claim,
   dispatch, archive and board snapshots. Authorization does not change:
   whoever may read the ticket may read its current stage's verification.
2. **Reused checks recorded in the attempt.** `VerificationResult` gains
   `checks_from`, the ID of the attempt whose passed checks this attempt relied
   on when it skipped them. It is stored in the attempt's existing JSON result;
   there is no migration.
3. **CLI output.** `ticketoutput` renders a one-line check summary instead of
   the full check output, plus a "Verification when leaving STAGE" section from
   `stage_verification` with the guidance sentence. A new `agency ticket
   verification list` command renders the history from `listVerifications`.

### Alternatives considered

- **Instructions text only.** The store could append the checks to the stage
  `prompt`. Agents would see them, but API clients (the board, scripts, the
  lead) would have to parse prose, and the prompt is the project's text; mixing
  generated lists into it makes both harder to change. A structured field plus a
  CLI rendering gives both: the CLI's Markdown, which is what agents read,
  contains the list and the guidance.
- **A new endpoint, `GET /api/v1/tickets/{id}/stage-verification`.** One more
  operation to authorize and call, for data the ticket response already
  computes the context for (`addStageGuidance` resolves the stage definition).
  Every worker reads the ticket first anyway.
- **Let workers read the project (`getProject`).** Rejected by the ticket: the
  configuration contains other stages' prompts, other agents' prompts and
  provider settings.
- **A slimmer schema for the field** (names, commands and timeouts only). The
  full `Verification` definition is already returned to workers as
  `verification.definition` of every attempt, including review prompts, so a
  second schema would hide nothing and would need its own mapping and board
  type. Reusing `Verification` keeps one shape for "what a stage verifies".
- **Inferring reuse in the CLI** (empty `checks`, a review whose
  `approved_commit` equals the attempt's `commit`). It works for today's code
  but couples the CLI to the store's skip rule and cannot name the attempt that
  ran the checks. Recording `checks_from` where the decision is made is
  explicit and lets every client, including the board later, show it.
- **Copying the reused check results into the skipping attempt.** The summary
  could then show durations, but the history would claim checks ran twice and
  the board would show them as this attempt's. `checks_from` points at the real
  results instead.
- **Keeping full check output in `ticket show`.** It is the reason routine reads
  are long; the full output stays available in the transition failure response
  (unchanged), in `verification list` (tails) and in `-o json` (complete).

## Affected components

| Component | Change |
| --- | --- |
| `openapi/openapi.yaml` | `Ticket.stage_verification`, `VerificationResult.checks_from`. |
| `internal/api`, board `server/generated/api` | Regenerated with `mise run generate`. |
| `internal/tickets` | `Ticket.StageVerification`, set in `addGuidance`; `VerificationResult.ChecksFrom`, set in `verifiedTransition`. |
| `internal/apimapping` | Map both fields. |
| `internal/ticketoutput` | Check summary, stage verification section, guidance text. |
| `internal/cli` | `ticket verification list` command, usage text. |
| `internal/server/auth.go` | No change. Tests pin the existing worker, lead and admin rules. |
| Board | No code change; `ticketSchema` and `verificationSchema` are non-strict zod objects and ignore the new fields. |

## Stored state

No table, column or migration changes. One optional field is added to the JSON
document in `transition_attempts.result`:

| Field | Meaning |
| --- | --- |
| `checks_from` | ID of an earlier attempt of the same ticket whose command checks all passed on the commit this attempt verified. Set only when this attempt skipped its checks because of that. Absent on every other attempt, including all attempts recorded before this change. |

### When it is set

In `verifiedTransition`, `skipChecks` becomes true when the stage has a review,
the review is approved, the worker's Git snapshot is clean, and its head equals
both the review's approved commit and its `checked_commit`. `checked_commit` is
written when an attempt's checks pass and the work is handed to the reviewer, so
an attempt with those passed checks exists. In that branch the store looks it
up before evaluating gates:

```go
// reusedChecksAttempt finds the attempt that ran the checks this attempt skips:
// the latest attempt of the ticket in the current stage visit (started at or
// after visitStart), from the same stage, with status waiting_for_review,
// commit equal to head, and at least one check, all passed.
func reusedChecksAttempt(ctx context.Context, db querier, ticketID int64, from, head string, visitStart time.Time) (string, error)
```

`head` is the snapshot head, which `skipChecks` already requires to equal the
review's `checked_commit`. `visitStart` is the ticket's `updated_at`, the same
value as the review's `stage_version` (`stageVersion` in `approvals.go`): it is
set when the ticket entered the stage and does not change while the review is
current, because any change to it makes `currentReview` ignore the review and
`skipChecks` false.

The bound is deliberately the stage visit and not the review's `created_at`.
The attempt that runs the checks and opens the review is inserted at the start
of its transition (`created_at` = `started_at`), and the review row is written
later, in that attempt's finishing transaction. In the common flow (checks
pass, round 1 opens, the reviewer approves, the worker transitions again) the
attempt that ran the checks is therefore older than the review; a bound at the
review's creation would exclude the only matching attempt. In later rounds
`checked_commit` moves to the round's head, and the commit match selects the
attempt of that round.

The function reads `SELECT result FROM transition_attempts WHERE ticket_id = ?
AND status = 'waiting_for_review' ORDER BY created_at DESC, rowid DESC` and
decodes rows in Go until one matches, stopping at the first attempt whose
`started_at` is before `visitStart` (times are compared as `time.Time`, not as
stored text, because RFC 3339 strings with trimmed nanoseconds do not sort
correctly; no JSON functions in SQL). Tickets have few attempts; the scan stops
at the first match or at the visit boundary.

### Failure, retry and concurrency

- The lookup is informational. If it finds nothing (for example review rows from
  before this change were rewritten) or the read fails, `checks_from` stays
  empty and verification continues unchanged; the CLI then says the checks were
  not rerun without naming an attempt. A read error does not fail the
  transition, because the decision to skip was already made from the review row
  and is not affected.
- The attempt row is still written once, in the existing finishing transaction,
  so `checks_from` is persisted atomically with the attempt's status. A canceled
  or failed attempt keeps it, which is correct: the skip happened.
- `checkTransitionIdle` allows one running attempt per ticket, so no concurrent
  attempt of the same ticket can be inserted while the lookup runs. Finished
  attempts are never modified, so the matched row cannot change underneath.
- Retrying a transition creates a new attempt that makes its own decision and
  lookup. Gate waits (`waiting_for_human`) followed by a retry give each
  attempt its own `checks_from`, pointing at the same attempt that ran the
  checks.
- Deleting a ticket deletes all its attempts, so the reference never dangles.
  A review only counts for its stage visit and workflow digest
  (`currentReview`), and the lookup is bounded by the start of that visit and
  matched on the review's `checked_commit`, so a reused attempt always belongs
  to the stage visit whose review approved the commit.

`stage_verification` is derived on every read from the latest applied project
configuration and is not stored.

## OpenAPI

`Ticket` gains:

```yaml
        stage_verification:
          $ref: '#/components/schemas/Verification'
          description: >-
            What Agency verifies when the ticket leaves its current stage: command
            checks in order, the agent review, then human gates. From the latest
            applied project configuration. Absent when leaving the stage needs no
            verification, and for backlog, terminal and pull request stages,
            unassigned and archived tickets.
```

`VerificationResult` gains:

```yaml
        checks_from:
          type: string
          description: >-
            Attempt whose passed command checks this attempt relied on. Set when
            Agency did not rerun the checks because they had passed on the same
            commit the review approved.
```

The check timeout keeps its current contract: `Command.timeout` is optional and
absent means 10 minutes. The API mirrors the configuration; the CLI shows the
effective timeout. No operation, scope or status code changes. `mise run
generate` regenerates `internal/api/api.gen.go` and the board's TypeScript
client. `internal/apimapping.ToTicket` maps `StageVerification` with the existing
`toVerification`, `ToVerificationResult` maps `ChecksFrom` with `Opt`.

## Store

```go
type Ticket struct {
    // ...
    StageVerification *workflow.Verification `json:"stage_verification,omitempty"`
}

type VerificationResult struct {
    // ...
    ChecksFrom string `json:"checks_from,omitempty" yaml:"checks_from,omitempty"`
}
```

`addGuidance` sets `t.StageVerification` to a copy of the current stage's
`Verification` when all of these hold, and to nil otherwise:

- the ticket has a project and is not archived;
- the stage is a working stage (not `backlog`, not terminal);
- the stage has no `pullRequest` block (validation already forbids combining it
  with verification);
- `Verification.Required()` is true (at least one check, a gate or a review).

It does not depend on `next_action`: an admin or lead looking at a ticket whose
agent must yield still sees what the stage verifies. The CLI decides what to
render for a yielding worker (see below). The copy is the normalized stage
definition, the same value Agency later passes to `verifiedTransition`, so what the
ticket shows is what the transition runs, as long as the configuration is not
reapplied in between.

## Authorization

No changes to `internal/server/auth.go`. The relevant existing rules, which the
new tests pin:

| Operation | Admin | Project lead | Ticket's current agent | Other agents |
| --- | --- | --- | --- | --- |
| `getTicket` (with `stage_verification`) | `tickets:read` | `tickets:read`, own project (others 404) | `ticket:read` | 403 |
| `listVerifications` | `tickets:read` | `tickets:read`, own project (others 404) | `ticket:read` | 403 |
| `getProject` | `projects:read` | `projects:read`, own project | 403 | 403 |

A worker therefore sees the verification of exactly one stage, of exactly its
own ticket, and still cannot read the project configuration or other tickets.
`docs/auth-design.md` gains the missing `listVerifications` row.

## CLI

### `agency ticket show` and related output

`ticketoutput.PrintTicket` changes the "Last transition verification" section.
Instead of the full output of every check, it prints:

```markdown
## Last transition verification

implement → testing: **failed** (attempt 6NH2QK…).

Checks: check passed 5.9s · test failed (exit 2) 3.4s · integration not run

check "test" failed: exit status 2

Read the output with `agency ticket verification list 20`.
```

Rules for the `Checks:` line, one entry per check of the attempt's
`definition`, in order, joined with ` · `:

| Result | Entry |
| --- | --- |
| `passed` | `NAME passed DURATION` |
| `failed` with an exit code | `NAME failed (exit N) DURATION` |
| `timed_out` | `NAME timed_out (TIMEOUT)`, the configured timeout of the check (10m when unset) |
| `error`, `canceled`, other | `NAME STATUS` |
| no result (checks stop at the first failure) | `NAME not run` |

Durations are rounded to 0.1 s below one minute and to whole seconds above, and
printed with Go's duration format (`5.9s`, `2m14s`). Results without a matching
definition entry (not expected) are appended in result order.

When the attempt has no check results but its definition has checks:

- with `checks_from`: `Checks: not rerun; check, test, integration passed in attempt 3F7K… on commit abc1234, which the review approved.`
- status `passed` without `checks_from`: `Checks: not rerun; they passed on commit abc1234 before the review approved it.`
- otherwise (verification stopped before the checks, for example a review still
  in progress or a workspace error): no `Checks:` line; the attempt's error is
  shown as today.

The attempt's error, the gate lines and the pointer to `verification list`
remain. The pointer is printed whenever the attempt has check results. Front
matter is unchanged. `-o json` is unchanged: the ticket JSON already contains
the full latest attempt.

The full per-check output stays in the transition failure response
(`printVerificationFailure` in `internal/cli/output.go`), which is what an agent
reads when its transition fails; that output does not change.

### Stage verification section

When `stage_verification` is present and the reader is not told to yield, the
renderer adds a section after "Last transition verification" (and before
"Working with agency"):

```markdown
## Verification when leaving implement

When you run `agency ticket transition 20`, Agency runs these checks in your
workspace, in order, and stops at the first failure:

- check: `mise run check` (timeout 10m)
- test: `mise run test` in `subdir` (timeout 30m)

Then the reviewer agent reviews your committed work (code-review, at most 3
rounds). Then a human must accept: acceptance.

Agency reports each check's result and output, so you do not need to run these
checks yourself just before transitioning, and you do not need to repeat checks
that already passed. Run whatever you need while working. Past attempts:
`agency ticket verification list 20`.
```

- The working directory is printed only when it is set and not `.`.
- The timeout is the effective one (`Command.Duration()`), so an unset timeout
  prints `10m`.
- The review sentence lists the reviewer name and agent and `Review.Rounds()`;
  the gate sentence lists gate names. Each sentence is omitted when absent.
- Without checks, the first paragraph and the guidance paragraph are omitted;
  the review and gate sentences become `When you run agency ticket transition 20,
  ...`.
- For the project lead the section is printed with "the worker" in place of
  "you" (it has no workspace and does not transition).
- The section is not printed when `next_action` is `yield` (including the
  caller-mismatch case `PrintTicket` already handles), for archived tickets, or
  in terminal stages; the store omits the field in those cases anyway.

"Working with agency" step 5 changes from "A transition may run server-side
checks." to "A transition may run server-side checks, listed under Verification
when leaving the stage." The rest of the step is unchanged.

Because dispatch builds the first assignment with the same renderer
(`internal/server/dispatch.go`) and handoff messages tell the agent to run
`agency ticket show`, every stage agent sees the section.

### `agency ticket verification list`

New file `internal/cli/verification.go`, dispatched from `ticket()` as
`verification`:

```text
agency ticket verification list [--server URL] [-o json] ID
```

It calls `ListVerifications`. `-o json` prints the `VerificationList` exactly as
returned (`[]` when empty). Markdown:

```markdown
---
kind: verification_list
ticket_id: 20
count: 2
---

# Ticket 20: verification attempts

2 attempts, oldest first.

## Attempt 1 · implement → testing · failed

ID 6NH2QK…, started 2026-11-12T18:40:00Z, took 4.2s. The developer agent.

check "test" failed: exit status 2

- check: **passed** · exit 0 · 5.9s · `mise run check`
- test: **failed** · exit 2 · 3.4s · `mise run test` in `subdir`
- integration: not run

### test output (last 20 of 312 lines)

```text
--- FAIL: TestParse (0.00s)
...
```

## Attempt 2 · implement → testing · passed

ID 3F7K…, started 2026-11-12T18:52:10Z, took 3m12s. The developer agent, commit abc1234.

- check: **passed** · exit 0 · 6.1s · `mise run check`
- test: **passed** · exit 0 · 3.2s · `mise run test` in `subdir`
- integration: **passed** · exit 0 · 3m1s · `mise run integration` (timeout 30m)

Review code-review: approved, round 2 of 3.
Gate acceptance: accepted (approval G1…).

Output is shortened. The full output of every check (the last 32 KiB per stream) is in `agency ticket verification list 20 -o json`.
```

Rules:

- Attempts are numbered in list order; the header has `from → to` and the
  status. The detail line has the attempt ID, start time, duration when
  finished (`running` otherwise), the agent (`the NAME agent`, or the actor such
  as `agency/pull-request` or an admin subject), and the commit when recorded.
- Each check is one bullet with status, exit code when present, duration,
  command and working directory (when not `.`); a check's `error` follows on an
  indented line. Definition checks without a result are `not run`, as in the
  summary. An attempt with `checks_from` and no results prints `Checks not
  rerun; they passed in attempt N (ID).`, using the number of that attempt in
  this list.
- Output is shown only for checks that did not pass, as the last 20 lines of
  `stdout` and of `stderr` (each skipped when empty), cut further to the last
  2 KiB, in a fence longer than any backtick run in the text (the existing
  fence rule). The heading says how much is shown (`last 20 of 312 lines`) and
  notes when earlier output was dropped (only the last 32 KiB are kept).
- Review and gates are one line each, as in `ticket show`.
- The closing pointer to `-o json` is printed when any output was shortened or
  omitted; an empty history prints `No transition has been verified yet.`.
- Front matter: `kind: verification_list`, `ticket_id`, `count`.

Usage: `ticket verification` with no or an unknown subcommand prints `expected
ticket verification list; run agency --help`; a missing or extra ID prints `usage:
agency ticket verification list [--server URL] [-o json] ID`. `agency --help` and the
`ticket` error message list the command. `docs/cli.md` is regenerated with
`mise run docs:generate`.

Errors map as for other commands: a worker of another ticket gets the server's
403, an unknown ticket 404.

## Documentation

- `docs/workflows.md`, **Check failures**: what `ticket show` summarises, the
  new `verification list` command with an example, where full output lives
  (transition response, `-o json`), the stage verification section and the
  "checks not rerun" case. **Advance stages**: one sentence that the ticket
  shows what leaving the stage verifies.
- `docs/features.md`, **Verification before advancement**: workers see their
  stage's verification in the ticket and the history with the CLI, without
  project access; reused checks are recorded with `checks_from`.
- `README.md`: the ticket response field list (`stage_verification`) and the
  **Command verification** section (summary and history command); the API
  table row for `/verifications` stays.
- `docs/auth-design.md`: the `listVerifications` row and a note on `getTicket`
  returning the current stage's verification only.
- `docs/project-leads.md`: the lead can read verification history of its
  project's tickets (Permissions), if the section lists read operations.
- `docs/cli.md`: regenerated.
- This document: status set to implemented, with implementation notes.

No Project YAML fields, environment variables or diagrams change; the
verification diagram's order (checks, review, gates) is what the new section
describes.

## Test plan

### Unit tests

`internal/ticketoutput/output_test.go`:

- the summary line for passed, failed with exit code, timed out (configured and
  default timeout), error, and not-run checks, with duration rounding;
- the `not rerun` lines with and without `checks_from`, and no `Checks:` line
  for an attempt that stopped before its checks;
- the pointer to `verification list` and the absence of stdout in the section;
- the stage verification section: checks with and without working directory
  and timeout, review only, gates only, all three; the lead wording; omitted
  when `next_action` is `yield`, when the caller is not the ticket's agent, and
  when the field is absent;
- the instructions action contains the section and the new step 5 wording.

`internal/cli/verification_list_test.go` (against an `httptest` server like the
other CLI tests):

- Markdown for an empty history, a failed and a passed attempt, a reused-checks
  attempt and a gate/review attempt; tails of long stdout (line and byte
  limits), the Agency-truncated note, the fence rule, and the `-o json` pointer
  only when something was shortened;
- `-o json` round-trips the server's array, `[]` when empty;
- usage errors for a missing subcommand, a missing or extra ID, and a
  non-numeric ID.

`internal/tickets`:

- `addGuidance` sets `StageVerification` for a working stage with checks, a
  review or gates, and omits it for backlog, `done`, a stage without
  verification, a pull request stage, unassigned and archived tickets
  (`workflows_test.go`);
- round-1 approval: checks pass and open the review, the reviewer approves
  without findings, and the next transition skips the checks and records
  `checks_from` equal to the attempt that opened the review, which was created
  before the review row (the case a review-time bound would miss);
- round-2 approval: after changes are requested and fixed, `checks_from` names
  the attempt that ran the checks on the round-2 head, not the round-1 attempt;
- a later gate retry records the same ID, and an attempt that ran its checks
  has no `checks_from` (`verification_history_test.go`, using the existing fake
  Paseo and review fixtures);
- `reusedChecksAttempt` ignores attempts of another stage, another commit,
  failed checks, no checks, and attempts that started before the stage visit.

`internal/server/verification_auth_test.go` (table driven, like
`retro_auth_test.go`):

- the current worker's `getTicket` includes `stage_verification` with the
  stage's checks; its `listVerifications` returns 200; its `getProject` is 403;
- a worker of another ticket gets 403 on `getTicket` and `listVerifications`;
- the lead reads both in its project and gets 404 for another project's ticket;
- the admin reads both.

`internal/apimapping/mapping_test.go`: both new fields map.

### Integration tests (`integration/`)

Extend "runs command checks on the Paseo workspace and blocks failures" to use
the real CLI with the worker's own token (the spec's existing `asAgent` helper,
or a signed `project_agent` token as in the handoff spec):

1. Before any attempt, the worker's `ticket show` in `implement` lists the
   `tests` check with its command and `timeout 20s` in "Verification when
   leaving implement", and `-o json` has `stage_verification.checks[0].name ==
   "tests"`. `project show runtime` with the worker token fails with 403.
2. After the failed attempt, the worker's `ticket show` has `Checks: tests
   failed (exit 1)`; after the timed-out attempt, `tests timed_out (1s)`.
3. After the passing attempt, `ticket verification list ID` as the worker shows
   three attempts in order with `failed`, `timed_out` and `passed`, the command,
   and the exit code; `-o json` decodes into `api.VerificationList` with three
   entries (replacing the spec's inline `node fetch` script).
4. A worker token of a second ticket gets a non-zero exit with 403 from
   `ticket verification list` and `ticket show` for the first ticket.

Extend "runs a review loop to approval, enforces its rules and then advances the
stage", which approves in round 2: after the advancing transition, the
developer's `ticket verification list -o json` has a last attempt with empty
`checks` and `checks_from` equal to the ID of the round-2 attempt that ran the
`count` check (not the round-1 attempt), and the developer's `ticket show` in
the next stage says the checks were not rerun and names that attempt.

Add a spec for the round-1 flow, "records which attempt's checks a round-1
approval reused", with the same review fixture: the developer commits and
transitions (checks run, review opens), the reviewer submits with no findings,
the developer transitions again. The last attempt has empty `checks` and
`checks_from` equal to the first attempt's ID, the `count` file shows the check
ran once, and the developer's `ticket show` names the first attempt.

### Board and E2E

- `mise run ui:check`, `mise run ui:test` and `mise run ui:test:e2e`
  confirm the regenerated client and the non-strict schemas still parse
  tickets and verifications.
- This change alters what agents are told (the stage verification section and
  step 5), so the real-model suite runs once with `mise run e2e` in the
  implement stage, as AGENTS.md requires. No new E2E test is added: whether an
  agent skips a redundant check is not deterministic.

### Checks before committing

`mise run generate` with a clean diff, `mise run docs:generate`, `mise run
check`, `mise run test`, `mise run docs:check`, `mise run integration`,
`mise run ui:test:e2e` and `mise run e2e`.

## Possible extensions

- Show `checks_from` and the stage verification in the board's ticket details.
- `agency ticket verification show ID ATTEMPT` with the complete output of one
  attempt, and `--last N` for long histories.
- Let a stage prompt opt out of the guidance sentence when a project wants
  agents to rerun checks anyway.

## Implementation notes

- `reusedChecksAttempt` takes a `*sql.DB`; the store's `querier` interface only
  has `QueryRowContext`.
- `PrintVerificationList` lives in `internal/ticketoutput` with the check
  summary so both share the duration and entry formatting; `internal/cli`
  decodes the history into the store types for Markdown and into
  `api.VerificationList` for `-o json`.
- The per-stream output sections of the history are headed `CHECK stdout` and
  `CHECK stderr` (one section per non-empty stream).
- The reviewer's own `ticket show` omits the stage verification section: the
  review turn is not a transition request.
- Unit tests of the store cover `addGuidance` and `reusedChecksAttempt`; the
  `checks_from` decision itself needs real command checks and is covered by the
  integration specs.
- Step 5 of "Working with agency" also gained, from #19, guidance on long-running
  and detached verifications. The merged wording is "A transition may run
  server-side checks, listed under Verification when leaving the stage, and
  take several minutes."
