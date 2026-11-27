# Agent review design

Status: implemented (see Implementation notes). This document describes how a reviewer agent reviews the work
of a stage agent before the stage can advance, how the two agents resolve
findings, and how unresolved disagreements escalate to an admin.

## Goals and boundaries

- A stage can require a review by another named agent before it advances.
- The reviewer performs one full review, then the agents iterate only on the
  findings from that review and on regressions introduced by the fixes.
- The number of iterations is limited. Disagreements that remain at the limit
  are decided by an admin, similar to a human gate.
- The reviewed work is always a committed Git state. Agency verifies this in the
  worker workspace; it does not trust the agent's claim.
- The review works for any stage output kept in the repository: code, design
  documents, test reports and so on.

Out of scope for the first increment: more than one reviewer per stage and
early escalation requested by an agent.
The configuration and data model are shaped so that multiple reviewers can be
added later without a format change.

## Terminology

| Term | Meaning |
| --- | --- |
| Stage agent | The named agent assigned to the stage (`stage.agent`). It submits work and responds to findings. It may be a developer, a designer or any other agent. |
| Reviewer | The named agent listed in the stage's `review.reviewers`. It raises findings and resolves or reopens them. |
| Admin | An admin principal with `guards:approve`. It decides escalated findings. |
| Review | One review loop for one attempt at leaving a stage. |
| Round | One stage-agent submission followed by one reviewer verdict. |
| Finding | One issue raised by the reviewer, with a thread of replies. |

## Why review is a stage guard, not a stage

Workflows are ordered stages with only forward transitions. A separate review
stage would need a backward transition for every round of feedback. Review is
therefore a kind of transition verification on the stage being reviewed, next
to commands and gates. They are evaluated in this order:

```text
checks (commands) → review (agent loop) → gates (human) → next stage
```

The ticket stays in its stage during the whole loop. Only the current agent
association switches between the stage agent and the reviewer, using the
existing agent handoff mechanism. Handoffs reuse the latest session of a named
agent on the ticket, so both agents keep their context between rounds.

## Project configuration

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: example-project
spec:
  agentRuntime:
    type: paseo
    paseo:
      projectKey: remote:github.com/example/project
  agents:
    - name: designer
      provider:
        kind: codex
        codex:
          thinking: high
      prompt: Commit your work before requesting a transition.
    - name: design-reviewer
      provider:
        kind: claude
        claude:
          model: claude-opus-5-5
      prompt: You review work. Never modify files, commit, or transition the ticket.
  workflows:
    feature:
      stages:
        - name: design
          agent: designer
          prompt: Write the design with acceptance criteria, commit it, then request a transition.
          verification:
            execution: worker-workspace
            review:
              maxRounds: 3
              reviewers:
                - name: design-review
                  agent: design-reviewer
                  prompt: Check the design is complete, testable and consistent with existing APIs.
            gates:
              - name: human-acceptance
```

Fields:

| Field | Meaning |
| --- | --- |
| `review.maxRounds` | Reviewer verdicts allowed before escalation. Integer from 1 to 10; defaults to 3. Shared by all reviewers. |
| `review.reviewers[].name` | Requirement name, unique in the stage. Uses the usual name pattern. |
| `review.reviewers[].agent` | Named agent that performs the review. |
| `review.reviewers[].prompt` | Optional review instructions, appended to the reviewer agent's prompt. |

Validation on apply:

- `review` requires `execution: worker-workspace`, because Agency inspects Git in
  the worker workspace.
- `reviewers` must contain exactly one entry. This restriction is lifted when
  multiple reviewers are implemented.
- The reviewer agent must exist and must differ from the stage's `agent`.
- A stage with `review` must have an `agent`.

There are no other review settings. The changed-files rule below always applies.

## Lifecycle

```text
stage agent: commit → agency ticket transition 42
  Agency: run checks → Git snapshot → open review, round 1/3
  ← waiting_for_review, next_action: yield         [handoff → reviewer]

reviewer, round 1: full review of base..HEAD
  agency ticket review finding add …   (repeated)
  agency ticket review submit 42
    no open blocking findings → approved            [handoff → stage agent]
    otherwise                 → changes_requested   [handoff → stage agent]

stage agent: fix and commit, or dispute, each open blocking finding
  agency ticket review reply 42 F1 --fixed
  agency ticket review reply 42 F2 --dispute -m "…"
  agency ticket transition 42 → round 2/3               [handoff → reviewer]

reviewer, round 2 and later: incremental review of previous..HEAD
  resolve or reopen each fixed or disputed finding
  new findings only on files changed in this round
  agency ticket review submit 42
    no open blocking findings          → approved
    open blocking, round < maxRounds   → changes_requested
    open blocking, round = maxRounds   → escalated (awaiting_gate)

admin: agency ticket review decide 42 F2 --dismiss | --uphold
  all escalated findings dismissed → approved
  any upheld                       → one more round; upheld findings must be fixed

approved → stage agent is woken → agency ticket transition 42
  approval matches HEAD → gates → next stage
```

When the review is approved, Agency wakes the stage agent, which requests the
transition again. This mirrors gate acceptance and keeps the transition request
as the single entry point that evaluates checks, review and gates. Command
checks that already passed on the approved head commit are not run again on
that request; they run again if HEAD has changed.

The review covers the whole branch: round 1 compares the merge-base with the
dispatch base against HEAD, also in later stages of the workflow.

## Committed work

When the stage agent submits, Agency runs a built-in snapshot in the worker
workspace through the same Paseo terminal path as command checks:

| Step | Rule |
| --- | --- |
| `git status --porcelain` | Must be empty, otherwise the transition fails and the stage agent is told to commit its work. |
| `git rev-parse HEAD` | Recorded as the round's head commit. |
| `git merge-base HEAD <base>` | Round 1 only. Recorded as the review's base commit. `<base>` is the commit the worktree started from, stored on the dispatch for this purpose (after dispatch fetched `origin`, so it can be ahead of the local branch the base names). |
| `git merge-base --is-ancestor <previous> HEAD` | Round 2 and later. History must not be rewritten, so the incremental diff is meaningful. |
| `git diff --name-only <previous> HEAD` | Round 2 and later. Recorded as the round's changed files. |

The head may equal the previous head only if every reply in the round was a
dispute. A `fixed` reply requires a new commit.

When the reviewer submits, Agency checks that the worktree is still clean and HEAD
still equals the round's head commit. Otherwise the submission is rejected:
reviewers must not change the shared worktree.

An approval is bound to its head commit. If the stage agent commits after the
approval, its next transition request opens a new round, or escalates if no
rounds remain.

## Findings

A finding has a severity:

- `blocking`: must be resolved before approval. Counts towards escalation.
- `suggestion`: never blocks approval, never counts towards escalation and needs
  no action from the reviewer. The stage agent must record a decision on every
  submitted suggestion, `applied` or `declined` with a reason, before the stage
  can advance. See [suggestion-decisions-design.md](suggestion-decisions-design.md).

A finding may name a file and line. Both are optional, because a finding can
describe something missing from a document rather than a location.

### Changed-files rule

In round 1 the reviewer may raise any finding. In round 2 and later, a new
finding must name a file in the round's changed files. This allows the reviewer
to report regressions introduced by fixes but not to extend the review to work
that was already reviewed in round 1.

### Blocking finding states

```text
pending ──submit──▶ open ──stage agent──▶ fixed ─────┐
(draft, editable)    ▲                    disputed ──┤
                     │                               │ reviewer
                     └─────── reopened ◀─────────────┤
                                                     └──▶ resolved

open or reopened when the last round is submitted ──▶ escalated
escalated ──admin──▶ dismissed
escalated ──admin──▶ upheld (behaves as open; only a fix is accepted)
```

Findings are `pending` until the reviewer submits the round. Pending findings
can be edited or deleted by the reviewer.

### Suggestion states

```text
pending ──submit──▶ open (undecided) ──stage agent --applied──▶ applied
                                     └─stage agent --declined -m REASON─▶ declined
```

`applied` means the change is in a commit, like `fixed`. `declined` needs a
reason. A decision can change between `applied` and `declined` while the review
is still in the round it was made in; once the next round opens or the stage
advances, it is final. Suggestions are never escalated, upheld or dismissed, and
the reviewer does not resolve them. The reviewer sees the decisions in the next
round's handoff, if there is one.

### Phase rules

Agency enforces these in the write transaction:

- The reviewer can only act while the review is `reviewing`. The stage agent
  replies to blocking findings (`fixed`, `disputed`) only while it is
  `changes_requested`. It decides suggestions (`applied`, `declined`) and may
  comment while the review is `changes_requested` or `approved`. A reply on an
  approved review records the decision and one thread entry; the review stays
  approved at the same commit.
- Reviewer submit requires every `fixed` or `disputed` finding to be resolved
  or reopened.
- Stage-agent resubmit requires a `fixed` or `disputed` reply this round for
  every `open`, `reopened` or `upheld` blocking finding. Upheld findings cannot
  be disputed.
- Every stage-agent submission (resubmitting a round, or the transition after an
  approval) requires a decision on every `open` suggestion of the review. The
  error lists them with the exact commands. A suggestion answered `applied`
  requires HEAD to differ from the reviewed (or approved) commit.
- Applying a suggestion after approval moves HEAD past the approved commit, so
  the usual rules apply: the next transition opens another round, or starts a new
  review when the rounds are used up. Declining costs nothing: with every
  suggestion declined and nothing committed, the transition passes the approval
  on to the gates without another round or repeated checks.
- The gate also covers reviews that were in flight when it shipped; no backfill
  touches reviews of stages a ticket already left.
- The verdict is derived, never chosen. With no open blocking findings the
  review is approved. Otherwise changes are requested, or the review escalates
  when the round is the last one. A reviewer cannot approve over its own open
  blocking finding.

## Escalation

When a review escalates, the ticket's derived status is `awaiting_gate` with a
reason such as `Review design-review escalated: 2 findings need a decision`.
The board shows it without changes.

The admin decides every escalated finding:

- `dismiss`: the finding is closed.
- `uphold`: the finding remains and must be fixed.

When all escalated findings are decided:

- If none are upheld, the review is approved and the stage agent is woken.
- If any are upheld, the review gains one round (`max_rounds` increases by one,
  recording the admin) and the stage agent is woken to fix them. If the reviewer
  still has open blocking findings after that round, the review escalates
  again. The loop never continues without an admin decision.

## Staleness and cancellation

Like gates, a review belongs to one stage version and workflow digest. If the
ticket changes stage, the project configuration is applied with a different
digest, or the ticket is archived, the active review is canceled. The next
transition request starts a new review at round 1.

## Data model

SQLite migration to `user_version = 9`:

```sql
CREATE TABLE reviews (
  id TEXT PRIMARY KEY,
  ticket_id INTEGER NOT NULL,
  stage TEXT NOT NULL,
  stage_version TEXT NOT NULL,
  workflow_digest TEXT NOT NULL,
  stage_agent TEXT NOT NULL,
  status TEXT NOT NULL,           -- reviewing | changes_requested | approved | escalated | canceled
  round INTEGER NOT NULL,
  max_rounds INTEGER NOT NULL,    -- configured value plus admin-granted rounds
  base_commit TEXT NOT NULL,
  approved_commit TEXT,
  created_at TEXT NOT NULL,
  finished_at TEXT
);
CREATE UNIQUE INDEX reviews_active ON reviews(ticket_id)
  WHERE status IN ('reviewing', 'changes_requested', 'escalated');
CREATE INDEX reviews_ticket ON reviews(ticket_id, created_at);

CREATE TABLE review_rounds (
  review_id TEXT NOT NULL,
  number INTEGER NOT NULL,
  scope TEXT NOT NULL,            -- full | incremental
  prev_commit TEXT NOT NULL,      -- base commit for round 1
  head_commit TEXT NOT NULL,
  changed_files TEXT NOT NULL,    -- JSON array
  granted_by TEXT NOT NULL DEFAULT '',
  submitted_at TEXT NOT NULL,
  PRIMARY KEY (review_id, number)
);

CREATE TABLE review_verdicts (
  review_id TEXT NOT NULL,
  round INTEGER NOT NULL,
  reviewer TEXT NOT NULL,         -- review.reviewers[].name
  agent TEXT NOT NULL,            -- named agent
  verdict TEXT,                   -- NULL while reviewing | approved | changes_requested | escalated
  summary TEXT NOT NULL DEFAULT '',
  submitted_at TEXT,
  PRIMARY KEY (review_id, round, reviewer)
);

CREATE TABLE review_findings (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  review_id TEXT NOT NULL,
  number INTEGER NOT NULL,        -- displayed as F1, F2, …
  reviewer TEXT NOT NULL,
  round_opened INTEGER NOT NULL,
  severity TEXT NOT NULL,         -- blocking | suggestion
  status TEXT NOT NULL,           -- pending | open | fixed | disputed | applied | declined | resolved | reopened | escalated | upheld | dismissed
  file TEXT NOT NULL DEFAULT '',
  line INTEGER,
  title TEXT NOT NULL,
  body TEXT NOT NULL,
  reopen_count INTEGER NOT NULL DEFAULT 0,
  UNIQUE (review_id, number)
);

CREATE TABLE review_comments (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  finding_id INTEGER NOT NULL,
  round INTEGER NOT NULL,
  actor TEXT NOT NULL,            -- JWT subject
  role TEXT NOT NULL,             -- stage_agent | reviewer | admin
  action TEXT NOT NULL,           -- open | fixed | disputed | applied | declined | resolved | reopened | upheld | dismissed | comment
  commit_hash TEXT NOT NULL DEFAULT '',
  message TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX review_comments_finding ON review_comments(finding_id, id);

ALTER TABLE agent_handoffs ADD COLUMN purpose TEXT NOT NULL DEFAULT 'stage';
  -- stage | review_request | review_response | review_result
ALTER TABLE agent_handoffs ADD COLUMN review_id TEXT NOT NULL DEFAULT '';
ALTER TABLE ticket_dispatches ADD COLUMN base_ref TEXT NOT NULL DEFAULT '';
```

`review_verdicts` keeps one row per reviewer per round. With one reviewer it
mirrors the round; with multiple reviewers a round completes when every
reviewer has a verdict.

Every switch between the stage agent and the reviewer is an `agent_handoffs`
row with a `purpose`. This reuses durable delivery, retries, leasing, stale
detection and the rule that transitions wait while a handoff is pending. The
handoff message template depends on the purpose. For example, a review request
names the round, the scope, the exact `git diff` range and the findings to
resolve or reopen.

Deleting a ticket deletes its reviews, rounds, verdicts, findings and comments.

## API

Update `openapi/openapi.yaml` first and regenerate clients and server code.

Ticket and transition changes:

- `Ticket.review`: the active or latest review summary for the current stage:
  ID, status, round, maximum rounds, whose turn it is, number of open blocking
  findings, base and head commits.
- `VerificationResult.status` gains `waiting_for_review`, and
  `VerificationResult.review` holds the review summary.
- Derived ticket status during the loop is `working` with a reason such as
  `Review design-review round 2/3: the design-reviewer agent is reviewing`.
  An escalated review gives `awaiting_gate`.

New operations:

| Operation | Method and path |
| --- | --- |
| `listReviews` | `GET /api/v1/tickets/{id}/reviews` |
| `getReview` | `GET /api/v1/tickets/{id}/reviews/{review}` |
| `createFinding` | `POST /api/v1/tickets/{id}/reviews/{review}/findings` |
| `updateFinding` | `PATCH /api/v1/tickets/{id}/reviews/{review}/findings/{finding}` |
| `deleteFinding` | `DELETE /api/v1/tickets/{id}/reviews/{review}/findings/{finding}` |
| `replyToFinding` | `POST /api/v1/tickets/{id}/reviews/{review}/findings/{finding}/replies` |
| `submitReview` | `POST /api/v1/tickets/{id}/reviews/{review}/submit` |
| `decideFinding` | `POST /api/v1/tickets/{id}/reviews/{review}/findings/{finding}/decision` |

`{finding}` is the finding number. Submission by the stage agent remains
`transitionTicket`.

## Authorization

One new project-agent scope is introduced: `ticket:review`. No admin scope is
added. This is a breaking change; agent sessions started before it ships do not
have the scope and must be dispatched again.

Every named agent receives the same scopes, because a token is minted once per
session and reused across handoffs, the same named agent can have different
roles in different stages, and an apply can change roles. The scope is an upper
bound. On each request, Agency derives the role from the token's agent name and the
applied configuration: `stage.agent` is the stage agent and
`review.reviewers[].agent` is the reviewer. Role and phase checks run in the
write transaction, as transition ownership checks do today.

| Operation | Project agent | Admin |
| --- | --- | --- |
| `listReviews`, `getReview` | `ticket:read` | `tickets:read` |
| `transitionTicket` (submit) | `ticket:transition`; only the stage agent passes the named-agent check | `tickets:manage` |
| `createFinding`, `updateFinding`, `deleteFinding` | `ticket:review` and reviewer role | denied |
| `replyToFinding` | `ticket:review`; the stage agent may reply `fixed`, `disputed` or a comment, the reviewer may `resolve`, `reopen` or comment | denied |
| `submitReview` | `ticket:review` and reviewer role | denied |
| `decideFinding` | denied | `guards:approve` |

Implementation points:

- Add `ticket:review` to the scopes in `AgentToken`.
- Allow `ticket:review` for `project_agent` in `validScopes`.
- Add the new operations to the admin and agent scope maps in `authorize`. The
  existing route-to-subject ticket match and session binding apply unchanged.
- Record the authenticated subject as `actor` on every comment and decision.

## CLI

All review commands are under `agency ticket review` and support `-o json`.

Any role:

```sh
agency ticket review show 42 [--round N]
```

Shows the status, round, whose turn it is, the exact `git diff` range for the
current round, and every finding with its thread.

Stage agent:

```sh
agency ticket transition 42
agency ticket review reply 42 F1 --fixed [-m MESSAGE]
agency ticket review reply 42 F2 --dispute -m MESSAGE
agency ticket review reply 42 F4 --applied [-m MESSAGE]
agency ticket review reply 42 F5 --declined -m REASON
agency ticket review reply 42 F3 -m MESSAGE
```

`--applied` and `--declined` answer suggestions while the review is
`changes_requested` or `approved`. `--declined` requires a reason.

`transition` submits the first round and every later round.

Reviewer:

```sh
agency ticket review finding add 42 --severity blocking|suggestion [--file FILE [--line N]] --title TITLE -m BODY
agency ticket review finding add 42 -f findings.yaml
agency ticket review finding edit 42 F4 [--severity …] [--file …] [--line …] [--title …] [-m …]
agency ticket review finding delete 42 F4
agency ticket review reply 42 F1 --resolve [-m MESSAGE]
agency ticket review reply 42 F2 --reopen -m MESSAGE
agency ticket review submit 42 [-m SUMMARY]
```

`edit` and `delete` apply only to pending findings. `submit` ends the round and
returns `next_action: yield`.

Bulk finding file format:

```yaml
findings:
  - severity: blocking
    file: internal/tickets/store.go
    line: 212
    title: Archived tickets can be reviewed
    body: |
      …
  - severity: suggestion
    title: Describe the migration rollback
    body: …
```

Admin:

```sh
agency ticket review decide 42 F2 --dismiss|--uphold [-m MESSAGE]
agency ticket review decide 42 --all --dismiss|--uphold [-m MESSAGE]
```

Regenerate `docs/cli.md` with `mise run docs:generate`.

## Agent instructions

Handoff messages and stage guidance tell each agent what to do in its phase:

- Stage agent, on submit: end the turn after `waiting_for_review`.
- Reviewer, round 1: review the complete `base..head` diff and the resulting
  files, record every finding, then submit. Do not change files.
- Reviewer, later rounds: review `previous..head`, resolve or reopen every fixed
  or disputed finding, raise new findings only on changed files, then submit.
- Stage agent, changes requested: fix and commit, or dispute with a reason,
  every open blocking finding and decide every suggestion, then request the
  transition. Applying a suggestion costs no extra round here.
- Stage agent, approved: decide every suggestion first. Decline with a real
  reason when it is wrong, out of scope or not worth another round; apply it,
  accepting that the commit opens another review round. Never decline only to
  move on. Then request the transition again.

While it is the other agent's turn, `agency ticket show` returns
`next_action: yield` for the waiting agent.

## Possible extensions

- Multiple reviewers. All reviewers review the same head in each round, one
  after another in list order. The stage agent is woken once every reviewer has
  submitted, and the review is approved when all reviewers approve the same
  head. Any escalation pauses the loop for an admin decision.
- Early escalation: an agent marks a finding as an impasse to skip the remaining
  rounds.
- Advancing the stage directly on approval instead of waking the stage agent.
- Reviewing only the commits made in the current stage.

## Board

The ticket details show the review for the current stage: status, round and
maximum rounds, whose turn it is, base and head commits, and every finding with
its severity, location, status and thread. Earlier reviews of the ticket are
available as history. Cards of tickets in review show the round, for example
`Review 2/3`.

When a review is escalated, the details offer **Dismiss** and **Uphold** for
each escalated finding, with an optional message, and the same actions for all
escalated findings at once. They use `decideFinding` with the board's admin
credential, like gate acceptance. The board refreshes after a decision.

## Implementation plan

1. Update `openapi/openapi.yaml` with the review schemas, operations, ticket and
   verification fields. Run `mise run generate`.
2. Extend `internal/workflow` with the `review` configuration and validation.
3. Add the migration, store the dispatch base, and implement the review store:
   snapshot, rounds, findings, phase rules, escalation and cancellation.
4. Integrate the review into `verifiedTransition` between checks and gates, and
   add handoff purposes and message templates.
5. Add `ticket:review`, the authorization mapping and the server handlers.
6. Add the CLI commands and regenerate `docs/cli.md`.
7. Add the board review view and admin decisions.
8. Extend `mise run dev:seed` with tickets that have approved, in-progress and
   escalated reviews.
9. Test the workflow validation, phase rules, changed-files rule, Git snapshot
   failures, escalation and decisions, staleness, and authorization. Extend
   `integration/` with a stage agent and a reviewer on Paseo's mock provider,
   covering a full loop, an escalation and a restart during the loop.

## Implementation notes

Differences between this design and the first implementation:

- `reviews` has one extra column, `checked_commit`: the head commit on which the
  stage's command checks last passed. It lets the transition request after an
  approval skip checks that already passed on the approved head.
- Checks run before the Git snapshot, as in the lifecycle diagram. An extra
  snapshot is taken first only when an approved review exists, to decide whether
  the checks can be skipped.
- If the stage agent commits after an approval and no rounds remain, the
  approved review is canceled and a new review starts at round 1. There would
  be no findings to escalate.
- The dispatch base is stored by `launchDispatch` (`agency ticket dispatch --base`,
  the board). A ticket reserved through the low-level `beginDispatch` API has no
  stored base and cannot open a review.
- When an applied workflow change cancels a review while the reviewer holds the
  ticket, Agency queues a normal stage handoff back to the stage agent, which
  starts a new review when it next requests the transition.
- A changed-files list is stored with at most 250 entries. For a longer list the
  changed-files rule accepts any file.
- `Review.turn` is absent for canceled reviews. Pending findings are returned to
  every reader of the review.

