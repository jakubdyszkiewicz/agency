# Suggestion decisions design

Status: implemented. This document describes how the stage agent records a
decision, applied or declined with a reason, on every review suggestion before
its stage can advance. It extends the agent review described in
[review-design.md](review-design.md). Blocking findings, the verdict,
escalation and admin decisions are unchanged.

## Problem

A review finding with severity `suggestion` is informational today: it never
blocks, escalates or needs a reply. Stage agents therefore move on without
reading or answering suggestions, and Agency keeps no record of whether a
suggestion was applied, declined or never seen. On ticket 10, five suggestions
from two reviews are still `open` with no reply. One of them (OpenAPI
`maxLength` counts characters while the store counts bytes) was raised in
design and again in implement and was never decided.

There are three causes:

1. **No obligation.** The `review_response` handoff says "Suggestions are
   optional", and nothing checks them.
2. **No visibility.** The `review_response` handoff lists only open blocking
   findings. The `review_result` handoff (approved) lists no findings at all and
   says "Do not commit more changes first". The ticket-owner on ticket 12 wrote
   in its retro that it never saw the design review's suggestions.
3. **No way to answer.** The stage agent can reply only while the review is
   `changes_requested`. A review approved with only suggestions accepts no reply,
   and a commit made for a suggestion after approval opens a new round.

## Goals and boundaries

- The stage agent gives every submitted suggestion a recorded decision:
  `applied` (the change is committed) or `declined` with a reason.
- Decisions are possible while the review is `changes_requested` and while it is
  `approved`. Replies on an approved review keep it approved.
- A stage agent's submission (resubmitting a round, or the transition after an
  approval) is rejected while any suggestion of the review has no decision. The
  error names the findings and gives the exact commands.
- The `review_response` and `review_result` handoffs list every undecided
  suggestion with its body and the reply commands, and explain what applying
  costs.
- `agency ticket review show`, `agency ticket show` and the board show each
  suggestion's decision and reason, and count declined and undecided
  suggestions per review.
- Suggestions still never block the reviewer's approval, never count towards
  escalation and need no action from the reviewer.

Out of scope:

- Changing how a commit after approval is reviewed. Applying a suggestion after
  approval moves HEAD past the approved commit, so the existing rules open
  another round (or a new review when no rounds remain). This design keeps that
  and makes the cost explicit to the agent instead.
- Turning declined suggestions into follow-up tickets.
- Pull request stages. Their review happens in GitHub threads.

## Terminology

Terms from [review-design.md](review-design.md) apply. In addition:

| Term | Meaning |
| --- | --- |
| Decision | The stage agent's `applied` or `declined` reply to a suggestion. The finding's status records the current decision; the reply in the thread records who, when, at which commit and why. |
| Undecided suggestion | A submitted suggestion with status `open`. Pending (draft) suggestions are not visible to the stage agent yet and need no decision. |
| Stage-agent phase | The review is `changes_requested` or `approved`: it is the stage agent's turn. |
| Submission | A stage agent's transition request that opens a new round, replaces an approved review whose rounds are used up, or passes an approved review on to gates. |

## Chosen approach

### Suggestion states

Suggestions get their own two terminal decision states, next to the blocking
states. No new table or column is needed: `review_findings.status` and
`review_comments.action` are text columns, and the values are new.

```text
pending ──submit──▶ open ──stage agent --applied──▶ applied
(draft)             (undecided)
                         └──stage agent --declined -m REASON──▶ declined

applied ◀──▶ declined   while the decision was made in the current
                         stage-agent phase (same round, review still
                         changes_requested or approved)
```

- `open` → `applied`: the stage agent states that the change is in a commit.
  An optional message describes what changed.
- `open` → `declined`: the stage agent explains why it does not apply the
  suggestion. The message is required and must not be blank.
- A decision can be changed (`applied` ↔ `declined`) while it is still in the
  phase it was made in: the latest decision reply has `round` equal to the
  review's current round and the review is still in a stage-agent phase. Once
  the next round opens, or the stage advances, the decision is final. This lets
  an agent that first declined reconsider and apply, without letting it rewrite
  a decision the reviewer has already seen.
- The reviewer does not resolve or reopen decisions. It may comment on a
  decided suggestion in its next round, and it may raise a new blocking finding
  about an applied change under the existing changed-files rule.
- Admins never decide suggestions; suggestions are never escalated, upheld or
  dismissed.

Blocking findings keep their states and rules exactly.

### Applied means committed

`applied` mirrors `fixed`: it needs a new commit. Agency checks this when the
stage agent submits:

- A suggestion whose current decision is `applied`, made in the current phase
  (decision reply in the current round with no commit recorded yet), requires
  HEAD to differ from the round's head commit. In the approved phase that head
  is the approved commit.
- Otherwise the submission is rejected. The message depends on the phase, and
  unit tests pin each variant:
  - `changes_requested`: `F2 was answered as applied, but HEAD is still the
    reviewed commit 1a2b3c4d5e6f. Commit the change, or decline it with a
    reason instead.` The round opens on the next submission anyway, so the
    message says nothing about rounds. This mirrors today's message for `fixed`.
  - `approved` with rounds left: `F2 was answered as applied, but HEAD is still
    the approved commit 1a2b3c4d5e6f. Commit the change (the next transition
    then opens review round 2 of 3), or decline it with a reason instead.`
  - `approved` with no rounds left: as above, with `(the next transition then
    starts a new review at round 1)`.
- When the submission opens a round, Agency stamps the round's head commit on the
  `applied` replies of the phase, as it does for `fixed` replies today. The same
  happens before an approved review is replaced by a new review.

Agency cannot verify that a particular commit implements a particular suggestion,
just as it cannot for `fixed`. The reviewer sees the applied change in the next
round's diff.

If a suggestion is already satisfied by earlier work, the agent declines it and
says so in the reason (for example `Already covered by the Limits section`).
`applied` stays reserved for changes made in response to the suggestion.

### Phase rules

The phase rules in [review-design.md](review-design.md#phase-rules) change as
follows. Agency enforces them in the reply's write transaction.

| Reply | Who | Review status | Finding |
| --- | --- | --- | --- |
| `fixed`, `disputed` | stage agent | `changes_requested` | blocking, `open`/`reopened`/`upheld` (unchanged) |
| `applied` | stage agent | `changes_requested` or `approved` | suggestion, `open`; or `declined` decided in this phase |
| `declined` (message required) | stage agent | `changes_requested` or `approved` | suggestion, `open`; or `applied` decided in this phase |
| `comment` (message required) | stage agent | `changes_requested` or `approved` | not pending |
| `resolved`, `reopened`, `comment` | reviewer | `reviewing` (unchanged) | unchanged; suggestions cannot be resolved or reopened |

Rejections:

| Case | Error |
| --- | --- |
| `applied`/`declined` on a blocking finding | 409: `F1 is a blocking finding; answer it with --fixed, or --dispute -m MESSAGE` |
| `fixed`/`disputed` on a suggestion | 409: `F2 is a suggestion; answer it with --applied, or --declined -m REASON` |
| `declined` without a message | 400: `declining a suggestion needs a reason (-m REASON)` |
| Decision already final | 409: `F2 was declined in round 1 and is final` |
| Review `reviewing`, `escalated` or `canceled` | 409, as today |
| Caller is the reviewer, an admin, the lead or another agent | 403: `only the stage agent can apply or decline suggestions` (admins and leads are already denied by the scope map) |
| Stage-agent `comment` without a message | 400, as today |
| A transition attempt of the ticket is running | 409 `ErrVerificationBusy`, see Concurrency |

### Replies on an approved review

A decision on an approved review writes only the finding's status and one
`review_comments` row (`role = stage_agent`, `action = applied|declined`,
`round` = the review's current round, empty `commit_hash`). It does not change
the review's `status`, `round`, `approved_commit`, `finished_at` or the
verdicts, and it queues no handoff. The review stays approved and the stage
agent keeps the turn.

A stage-agent `comment` on an approved review is recorded the same way (action
`comment`, no status change). Today every stage-agent reply on an approved review
is rejected with 409; after this change a comment is accepted, so an agent can
annotate a suggestion or a resolved finding (for example "will be covered in
the implement stage") alongside its decision. A comment is not a decision and
does not satisfy the gate.

The approval stays bound to the approved commit. If the agent declines every
suggestion and commits nothing, its next transition passes the review and goes
on to the gates, with no extra round and without repeating checks that already
passed on that commit. If it commits (for example to apply a suggestion), the
existing rules apply: the next transition opens round N+1 as an incremental
review of the new commits, or, when the review used all its rounds, cancels the
approved review and starts a new review at round 1 with a full review of the
branch.

### The decision gate

Every submission requires a decision on every submitted suggestion of the
review, from all rounds. Concretely, `decideReview` rejects the request. The
gate has two parts with different inputs, so they run at different points of
`verifiedTransition`:

- **Undecided suggestions and unanswered blocking findings** depend only on the
  stored review, not on HEAD: any `open` suggestion rejects every kind of
  submission. `verifiedTransition` evaluates this part right after loading the
  review, before the Git snapshot and before command checks, so the agent never
  waits for a snapshot or checks it will have to repeat.
- **`applied` without a commit** needs HEAD, so it runs in `decideReview` after
  the snapshot. In the approved phase Agency already takes the snapshot before
  command checks (to decide whether checks can be skipped), so this part also
  fails before checks run. In `changes_requested` the snapshot follows the
  command checks, as it does today for `fixed` without a commit; this design
  does not move it.

| Review status and HEAD | Today | With this design |
| --- | --- | --- |
| `changes_requested` | every open blocking finding needs `fixed`/`disputed` | also every `open` suggestion needs a decision |
| `approved`, HEAD = approved commit (pass) | goes on to gates | rejected while any suggestion is `open` |
| `approved`, HEAD moved (new round or replacement) | opens a round or replaces the review | rejected while any suggestion is `open`; `applied` without a commit is rejected as above |
| `reviewing`, `escalated` | `waiting_for_review` | unchanged |

The ticket asks for "all rounds" on the final transition and for "suggestions
raised in that round" on a resubmission. Requiring every open suggestion at
every submission covers both: suggestions appear only when the reviewer submits
a round, and every later stage-agent submission requires them to be decided, so
for reviews opened after this change the two rules are the same. The only
difference is for reviews that were in flight when this ships, where earlier
rounds may still hold undecided suggestions; see Reviews in flight.

The blocking-reply check moves into the same function and is also evaluated
before command checks. Its rule and message do not change. When both blocking
findings and suggestions are unanswered, one error lists both, so the agent
answers everything in one pass.

A rejected submission is a `failed` verification result, like an unanswered
blocking finding today. The error lists each undecided suggestion with its
title and exact commands, for example:

```text
Suggestions F2, F4 need your decision before the stage can advance. Suggestions
never block approval, but each one needs a recorded decision:

- F2 Add a sequence diagram
  decline: agency ticket review reply 42 F2 --declined -m REASON
  apply:   commit the change, then agency ticket review reply 42 F2 --applied [-m MESSAGE]
- F4 Name the retry limit
  …

Applying after approval moves HEAD past the approved commit 1a2b3c4d5e6f, so the
next transition opens review round 2 of 3. Read the suggestions in full with
agency ticket review show 42.
```

The last paragraph depends on the phase: in `changes_requested` it says that a
round is opened anyway, so applying costs no extra round; in `approved` with no
rounds left it says that applying starts a new review at round 1.

The gate applies to every caller of `transitionTicket`, including an admin,
the same way unanswered blocking findings block an admin's transition today.
The error then names the stage agent, which is the only one that can decide.
See Alternatives for an admin bypass.

### Reviews in flight when this ships

The gate applies to every review that is current for the ticket's stage when
the stage agent submits, including reviews opened before the upgrade. No ticket
is stranded:

- `changes_requested`: the agent already has to submit; the error tells it to
  decide the listed suggestions, which it can now do.
- `approved` (including a ticket waiting for a human gate or with an accepted
  gate): replies are now accepted on approved reviews and do not touch the
  approval. A gate acceptance is bound to the stage visit, workflow, route and
  worker assignment, not to an attempt, so it stays valid while the agent
  decides and retries.
- `reviewing`, `escalated`: unchanged; the next handoff to the stage agent uses
  the new texts.

Reviews of stages the ticket already left are history. Their open suggestions
stay `open` and are shown as undecided; there is no backfill.

Alternative considered: mark reviews created after the upgrade with a column
and gate only those. It would avoid one extra step for a handful of in-flight
tickets, but it needs a column whose only purpose is the transition period, and
it leaves exactly the kind of unrecorded suggestions this ticket is about.

### Concurrency

- Decisions and submissions both run in SQLite write transactions; reads in the
  verification use the review as loaded when the attempt starts.
- A transition attempt runs command checks outside the transaction. A decision
  made while the attempt runs could otherwise flip `declined` to `applied` after
  the gate passed. Stage-agent `applied`/`declined` replies therefore call
  `checkTransitionIdle` in their transaction and are rejected with
  `ErrVerificationBusy` (409) while an attempt is `running` or a handoff is
  being delivered, like admin decisions today. The attempt row is inserted in
  the transaction that starts the attempt, so either the reply commits first
  and the attempt sees it, or the reply is rejected.
- The "round" plan still updates the review with `WHERE status = ? AND round =
  ?`, so a review that changed during verification fails the attempt as today.
- Two replies to the same finding serialize in SQLite. The later one sees the
  earlier decision and is accepted only if the decision may still change.

### Agent instructions

All texts are generated in `internal/tickets/review_flow.go`, so they are
covered by unit tests.

**`review_response`** (changes requested), after the blocking findings:

```text
Suggestions that need your decision:

F2 [suggestion] Add a sequence diagram · docs/x.md:12 (status open)
    <body>

Suggestions never block approval, but every suggestion needs a decision before
you can resubmit: apply it or decline it with a reason.
Apply: commit the change, then agency ticket review reply 42 F2 --applied [-m MESSAGE]
Decline: agency ticket review reply 42 F2 --declined -m REASON
You are submitting another round anyway, so applying a suggestion now costs no
extra round. Decline when the suggestion is wrong, out of scope or not worth the
change, and say why; never decline only to move on.
```

The final line about transitioning becomes: "When every blocking finding and
every suggestion has an answer and your work is committed, run agency ticket
transition 42."

**`review_result`** (approved), when undecided suggestions remain:

```text
Review R (design-review) is APPROVED at commit 1a2b3c4d5e6f. You are the stage agent.

Before the stage can advance, decide every suggestion below:

F2 [suggestion] … (status open)
    <body>

Choose for each suggestion on its merits:
- Decline with a reason: agency ticket review reply 42 F2 --declined -m REASON.
  Nothing is committed and the approval stands.
- Apply: commit the change, then agency ticket review reply 42 F2 --applied [-m MESSAGE].
  A commit after approval needs another review: the next transition opens
  round 2 of 3, an incremental review of your new commits.
Apply a suggestion when it is worth that round; decline it with a real reason
when it is wrong, out of scope or not worth the round. Never decline only to
move on.
Then request the transition: agency ticket transition 42
```

With no rounds left, the "Apply" line says instead that the next transition
starts a new review at round 1 with a full review of the branch. Without
undecided suggestions the message keeps today's text, with "Do not commit more
changes first: a new commit needs another review round" rephrased as "A new
commit now needs another review round."

**`review_request`** (reviewer, round 2 and later) lists, after the findings to
resolve or reopen, the suggestions decided since its last round with the
decision and reason, under "Suggestion decisions (no action needed)". The round
1 text "suggestions are informational" becomes: "Suggestions never block
approval, but the stage agent must apply or decline each one with a reason, so
raise a suggestion only when it is worth a decision."

**`agency ticket show`** for the stage agent in `changes_requested` and `approved`
names the number of undecided suggestions and the reply commands in the Review
section, and the derived status reason of an approved review becomes, for
example, `Review design-review approved: waiting for the developer agent to
decide 2 suggestions and request the transition`.

## Affected components

| Component | Change |
| --- | --- |
| `openapi/openapi.yaml` | Enums and counts below; regenerate. |
| `internal/tickets/review_ops.go` | `ReplyToFinding`: `applied`/`declined` rules, phase rules, idle check, re-decision rule; error texts for wrong severity. |
| `internal/tickets/review_flow.go` | `replyGate` (blocking replies and suggestion decisions), `decideReview` uses it and checks `applied` without a commit; stamping of `applied` replies on round open and replace; handoff texts. |
| `internal/tickets/verification.go` | Evaluate the HEAD-independent part of `replyGate` right after loading the review, before the snapshot and checks; the `applied`-without-a-commit part stays in `decideReview` after the snapshot. |
| `internal/tickets/reviews.go` | `ReviewSummary` counts; `reviewReason` for approved reviews. |
| `internal/server` | No new handlers; the reply handler passes the new actions through. |
| `internal/cli/review.go` | `--applied` and `--declined` flags; decisions and counts in `review show`; next steps. |
| `internal/ticketoutput/output.go` | Counts and commands in the Review section of `ticket show`. |
| `plugins/paseo-agency-ui` | Zod schemas, labels, decision display and counts in `client/review.tsx`. |
| Existing fixtures | `dev/seed.mjs` (the approved-then-advanced ticket would otherwise fail its admin transition), the review specs in `integration/`, the board e2e specs and Go tests that approve a review with suggestions and then transition: each decides its suggestions. See step 6 of the implementation plan. |

## Data model

No migration. New values only:

- `review_findings.status` gains `applied` and `declined` (suggestions only).
- `review_comments.action` gains `applied` and `declined` (role `stage_agent`).
  `commit_hash` is set for `applied` when the next round opens or the review is
  replaced; it stays empty for `declined`.

A suggestion's decision and reason are its current status and the latest
`applied`/`declined` comment. Earlier decisions in the same phase stay in the
thread, so a changed decision is visible.

Reviews of earlier stages are kept as history; nothing is rewritten. Deleting a
ticket deletes the comments as today. The retro summary of a ticket counts
findings by status and therefore reports applied and declined suggestions
without change.

## API

Update `openapi/openapi.yaml` first, then run `mise run generate`.

- `Finding.status` enum: add `applied`, `declined`.
- `FindingComment.action` enum: add `applied`, `declined`.
- `ReplyToFinding.action` enum: add `applied`, `declined`. Description: "The
  stage agent may reply fixed or disputed to a blocking finding, applied or
  declined (message required) to a suggestion, or comment. The reviewer may
  reply resolved, reopened or comment."
- `replyToFinding` description: the stage agent may apply or decline
  suggestions while the review is `changes_requested` or `approved`.
- `ReviewSummary` and `Review`: add required integers
  `undecided_suggestions`, `applied_suggestions` and `declined_suggestions`,
  computed like `open_blocking_findings`. `VerificationResult.review` carries
  them too; verification results stored before the change decode them as 0.

No new operation, scope or authorization rule: `replyToFinding` already
requires `ticket:review`, and the role is derived from the token's agent name.

## CLI

```sh
agency ticket review reply 42 F2 --applied [-m MESSAGE]
agency ticket review reply 42 F2 --declined -m REASON
```

- `--applied`: "stage agent: the suggestion is applied in a commit".
- `--declined`: "stage agent: the suggestion is not applied (requires -m
  REASON)". The CLI rejects `--declined` without `-m` before calling the
  server; the server enforces it as well.
- At most one of `--fixed`, `--dispute`, `--applied`, `--declined`, `--resolve`
  and `--reopen`.

`agency ticket review show`:

- The status line adds `Suggestions: 3 (1 applied, 1 declined, 1 undecided).`
- Each decided suggestion shows its decision and reason under the body, for
  example `Decision: declined in round 1: Out of scope for this ticket.`
  The heading keeps the status, so `### F2 [suggestion] declined: …` is easy to
  scan.
- Next steps for `changes_requested` and `approved` name the undecided
  suggestions and both reply commands.
- `-o json` returns the review with the new counts and statuses.

`agency ticket show` adds the counts to the Review line, for example `0 unresolved
blocking findings, 2 suggestions need a decision, 1 declined.`

Regenerate `docs/cli.md` with `mise run docs:generate`.

## Board

- `shared/board.ts`: add `applied`/`declined` to the finding status and comment
  action schemas, the three counts to the review summary schema (defaulting to
  0 so an older server still parses), labels `Applied` and `Declined`, and a
  label `Undecided` for an open suggestion. A helper `suggestionDecision(f)`
  returns the decision, round and reason from the thread.
- `client/review.tsx`: the review card shows chips such as `2 declined` and
  `1 undecided` next to the round. A declined suggestion's row shows the reason
  under its title while collapsed; the expanded thread shows the decision reply
  like other replies (`Stage agent · declined · round 1`). Tones: applied
  success, declined warning, undecided muted.
- No new actions: decisions belong to the stage agent.

## Documentation

- `docs/review-design.md`: suggestion states next to the blocking states, the
  new phase rules, the lifecycle (decisions in `changes_requested` and
  `approved`, the gate), status values in the data model, CLI and agent
  instructions; link to this document.
- `docs/workflows.md` (Agent review): deciding suggestions, the reply commands,
  the cost of applying after approval.
- `docs/features.md`: the review paragraph mentions that the stage agent applies
  or declines every suggestion with a reason.
- `docs/cli.md`: regenerated.
- `docs/api.md`: check whether it lists reply actions; update if so.
- Diagrams: `docs/diagrams/verification.svg` shows the review loop at a level
  where suggestions do not appear; check it and leave it unchanged if so.

## Test plan

### Unit tests (`internal/tickets`)

Phase rules (`review_test.go`):

- The stage agent applies and declines suggestions in `changes_requested` and
  in `approved`. On an approved review the status, round, `approved_commit`,
  `finished_at` and turn are unchanged and no handoff is queued.
- Replies are rejected in `reviewing`, `escalated` and `canceled` reviews.
- `declined` without a message or with only whitespace is rejected.
- `applied`/`declined` on a blocking finding and `fixed`/`disputed` on a
  suggestion are rejected with the messages above.
- The reviewer, an admin and an unrelated agent cannot apply or decline.
- A decision can be changed in the same phase and is final after the next round
  opens.
- Replies are rejected while a transition attempt is running.
- A stage-agent comment on an approved review is recorded without changing the
  review and does not count as a decision; a comment without a message is
  rejected.
- Blocking-finding rules are unchanged (existing tests keep passing).

Gate (`decideReview` and transition tests):

- An approved review with an undecided suggestion fails the transition; the
  error lists the finding, its title and both commands. Command checks are not
  run.
- After declining every suggestion, the transition passes with no new round and
  without repeating checks.
- An `applied` decision with HEAD at the approved commit is rejected; after a
  commit the transition opens round N+1 and stamps the commit on the reply.
- The `applied`-without-a-commit message has the `changes_requested`, approved
  with rounds left and approved with no rounds left variants.
- An undecided suggestion fails the transition without a Git snapshot.
- With no rounds left, an applied suggestion replaces the review, and the
  applied reply on the old review carries the commit.
- In `changes_requested`, a resubmission is rejected while a suggestion is
  undecided; blocking and suggestion errors are combined.
- A review whose earlier round has an undecided suggestion (as a pre-upgrade
  review would) is gated the same way.
- Escalation counts and admin decisions ignore suggestions.

Handoff texts (`handoffs_test.go` or `review_test.go`):

- `review_response` lists every undecided suggestion with its body and the
  `--applied` and `--declined` commands, and no longer says "Suggestions are
  optional".
- `review_result` with undecided suggestions lists them with bodies and
  commands and explains both costs; the variants for rounds left and no rounds
  left differ as described; without undecided suggestions it keeps the short
  text.
- `review_request` for round 2 lists the decisions of the previous phase.

CLI and output: `review show` prints decisions, reasons and counts;
`--declined` without `-m` fails locally; `ticket show` prints the counts.

### Integration tests (`integration/`, Paseo mock provider)

- New spec: approved with suggestions, answered with declined. Round 1 approves
  with two suggestions. The transition fails and lists F1 and F2. The reviewer
  cannot decline (403); declining without a reason fails; `--fixed` on a
  suggestion fails. The agent declines F1, answers F2 `--applied` without a
  commit and is rejected, changes F2 to declined, and the transition advances
  with one round and no repeated checks. `review show -o json` shows both
  decisions and `declined_suggestions: 2`.
- New spec: approved with suggestions, answered with applied. The agent
  declines F1, commits and applies F2. The transition opens round 2; the
  reviewer's round shows the decisions; the reviewer approves; the transition
  advances. The `applied` reply carries the round 2 head commit.
- The existing loop spec answers its suggestion during `changes_requested`
  (declined), which covers decisions in that phase and the resubmission gate.

### Board tests

- `shared/board.test.ts`: schemas accept the new values and counts; labels;
  `suggestionDecision`.
- `e2e/board.spec.ts`: a review approved with three suggestions, one declined
  with a reason, one applied (commit, round 2, approval) and one undecided. The
  details show `1 declined` and `1 undecided`, the decision labels, and the
  decline reason.

### Checks before committing the implementation

`mise run generate` with a clean diff, `mise run check`, `mise run test`,
`mise run integration`, `mise run ui:test:e2e` and `mise run docs:check`.

## Alternatives considered

- **Decision columns on `review_findings`** (`decision`, `decision_reason`)
  instead of status values and thread replies. Rejected: blocking findings
  already record answers as status plus reply, and a migration would add a
  second place for the same fact.
- **Exempt admins from the gate.** An admin cannot reply as the stage agent, so
  an admin transition with undecided suggestions fails. This matches how
  unanswered blocking findings already block an admin transition, and the gate
  exists to get the decision recorded. If an admin bypass turns out to be
  needed, it can be added later as an explicit admin action that records an
  admin decision.
- **Decide suggestions in the transition request** (for example `agency ticket
  transition 42 --decline F2=REASON`). Rejected: a second way to reply, without
  the thread, and harder to correct.
- **Let the reviewer confirm decisions.** Rejected by the ticket: the reviewer
  sees decisions in the next round only if there is one.
- **Allow `applied` without a new round after approval.** That is the separate
  idea of changing how a commit after approval is reviewed, and out of scope.

## Implementation plan

1. Update `openapi/openapi.yaml`; run `mise run generate`.
2. Store: reply rules, idle check, counts, `replyGate`, `decideReview`,
   stamping, early gate in `verifiedTransition`, status reason.
3. Handoff texts and `ticket show` output.
4. CLI flags and `review show` output; `mise run docs:generate`.
5. Board schemas, helpers and review card.
6. Audit every existing fixture that approves a review with suggestions and
   then transitions, and make it decide them: `dev/seed.mjs`, the specs in
   `integration/integration_test.go` (and `integration/testdata`), the board's
   `e2e/board.spec.ts` and `e2e/fixture.ts`, and Go tests in
   `internal/tickets` and `internal/server` that drive a review to approval.
   Search for `suggestion` and for transitions after `review_result`.
7. Tests as above; documentation updates.
