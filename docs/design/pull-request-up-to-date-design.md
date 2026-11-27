# Up-to-date pull request branches design

Status: implemented. This document describes an opt-in setting of the pull
request stage. With it, Agency itself requires a PR's branch to contain the
current head of its base branch before the PR counts as ready to merge,
whatever GitHub's branch protection says. When the branch falls behind, Agency
wakes the stage agent to merge the base into it. Before the round can be
submitted, Agency runs the previous stage's command checks on the merged result
in the worker workspace.

It extends [pull-request-design.md](pull-request-design.md); terms such as
watch, round, item and condition have the meaning given there.

## Problem

A PR stage wakes its agent to update the branch only when GitHub reports
`mergeStateStatus: BEHIND` (`liveConditions` in
`internal/tickets/pull_request.go`, condition `behind`). GitHub reports `BEHIND`
only when branch protection or a ruleset requires branches to be up to date
before merging. Private repositories of personal GitHub Free accounts cannot
enforce either. This repository is one of them. There, a PR whose branch is
behind `main` but merges cleanly reports `CLEAN`. Agency shows it as "PR #N is
ready to merge", and nobody updates it.

This repository has no CI and runs several tickets at once. A PR verified
against an older `main` can then merge cleanly and still break `main` together
with another ticket's change that landed in the meantime. "Merges cleanly" is
not "tested together".

## Goals and boundaries

- A new PR stage setting, `pullRequest.requireUpToDate` (default `false`).
  With the setting off, Agency behaves exactly as it does today: the same GraphQL
  query, conditions, readiness, wake-up rounds and submission checks.
- With the setting on:
  - Agency determines on every poll whether the PR's head contains the base
    branch's current head commit, without relying on `mergeStateStatus`.
  - A PR whose branch is behind is never reported ready to merge, and the
    ticket status says it is waiting for the agent to update the branch.
  - The stage agent is woken with the existing `behind` condition, merges the
    base (never rebases or force-pushes), and pushes.
  - Before Agency accepts the round, it runs the command checks of the stage
    before the PR stage in the worker workspace, on the merged result. Up to
    date then means both "contains the current base" and "passed the
    project's checks together with it".
  - It works with and without branch protection. When GitHub also reports
    `BEHIND`, the agent is still woken only once, with one `behind`
    condition.
- The `behind` wake-up and submission texts are accurate for both causes.
- No new tables, columns or migrations.

Out of scope: merging or updating branches from Agency (Agency stays read-only on
GitHub), rebasing instead of merging, merge queues and serializing updates
across PRs, re-verifying rounds that did not merge the base, and running
checks other than the previous stage's command checks. See Possible
extensions.

## Approach

1. **Observation.** With the setting on, Agency's GraphQL observation of the PR
   also asks GitHub to compare the base branch with the head branch:
   `baseRef { target { oid } compare(headRef: "refs/heads/HEAD_BRANCH") { status aheadBy behindBy headTarget { oid } } }`.
   `behindBy` is the number of the base's commits that the head lacks. The
   result is stored in the observation.
2. **Condition.** The watch derives `behind` from that comparison as well as
   from `mergeStateStatus: BEHIND`. It is one condition, whatever its source.
   To avoid update storms, a branch behind its base yields `behind` only when
   the PR is otherwise ready to merge, or when a round opens anyway for other
   work.
3. **Readiness.** With the setting on, a PR is ready only when the comparison
   is known, belongs to the PR's current head, and shows the branch is not
   behind.
4. **Re-verification.** When the agent submits a round that merged the base
   (its conditions include `behind` or `conflict`), Agency first runs the usual
   submission checks. Then it runs the previous stage's command checks in the
   worker workspace and records them on the transition attempt. The round ends
   only when they pass. Submission therefore runs detached from the request,
   as a verified transition does.

### Detecting behind

Two ways to learn whether the head contains the base were considered:

- **GitHub's comparison in the existing observation (chosen).** `Ref.compare`
  is available with Agency's read-only token: it needs Contents: Read, which the
  observation token already has for commits. It was tried against this
  repository with
  `ref(qualifiedName: "refs/heads/main") { compare(headRef: "refs/heads/agency/agency-10-jypiyx3i") { status aheadBy behindBy headTarget { oid } } }`
  (DIVERGED, behind by 16) and with a PR's `baseRef { compare(...) }`. It
  accepts a branch name, a qualified ref or a full commit SHA. The query cost
  stayed at 1 point, because a comparison is a single object, not a
  connection. The comparison is part of the batched request that already
  runs on every poll, so it adds no requests and respects the poll interval,
  backoff and rate-limit handling unchanged.
- **Ancestry in the worker workspace with Git.** Agency would `git fetch` the
  base in the agent's workspace through Paseo terminals on every poll, then
  run `git merge-base --is-ancestor`. That is a terminal round-trip per watch
  per minute. It fetches into the agent's repository while the agent may be
  using it, and it fails when the workspace is unloaded or archived while Agency
  waits for reviewers. Rejected.

The comparison uses the head branch's qualified name,
`refs/heads/<watch head_branch>`, because the head commit is not known when
the query is built. `compare` resolves the branch when the query runs, and
`headRefOid` is read in the same query. If GitHub has not yet updated the PR
after a push, the two can differ for a moment. Agency therefore trusts the
comparison only when `headTarget.oid` equals `headRefOid`. Otherwise the
comparison is unknown for this poll (see Readiness).

The fragment shared by all PRs in a batch stays unchanged. The comparison is
added per alias, only for watches whose stage has the setting on:

```graphql
pr0: repository(owner: "example", name: "project") {
  pullRequest(number: 123) {
    ...Watch
    baseRef { target { oid } compare(headRef: "refs/heads/agency/example-42-ab12cd34") { status aheadBy behindBy headTarget { oid } } }
  }
}
pr1: repository(owner: "example", name: "other") { pullRequest(number: 7) { ...Watch } }
```

GitHub returns `baseRef: null` when the base branch was deleted and
`compare: null` with a `NOT_FOUND` error when the head branch cannot be
resolved, for example after it was deleted. The observation then has no
comparison. That is not a poll failure: the PR is still read, and a PR with
deleted branches is normally closed or merged anyway, which the watch handles
as today.

### Condition derivation

`liveConditions` becomes a function of the watch, its configuration and its
items. "Compared behind" means: the setting is on, the comparison is known
(`headTarget.oid == headRefOid`), and `behindBy > 0`.

| Source | `behind` is a condition when |
| --- | --- |
| `mergeStateStatus: BEHIND` | Always, as today, whatever the setting. |
| Compared behind | The PR has no `conflict`, and either it is otherwise ready (every readiness rule below except up to date holds), or a round opens now for other open items or conditions. |

The two sources produce the same string, so a PR that is behind by both
measures has a single `behind` condition and gets a single wake-up. Conditions
are a set in the round record (`pull_request_rounds.conditions`), as today.

`conflict` already makes the agent merge the base: a conflict always means
the base has commits the head lacks. Adding `behind` next to it would only
repeat the instruction, so compared behind is suppressed while the PR
conflicts. (GitHub never reports `BEHIND` together with a conflict:
`mergeStateStatus` is `DIRTY` then.)

### Avoiding update storms

When `main` moves, every open PR targeting it falls behind at once. Waking
every agent immediately would update PRs that are still waiting for CI or
reviewers. Each update would also consume a round and run the checks. After
the next merge, every PR would need another update.

Recommended rule, as in the table above: **require up to date only when the
PR is otherwise ready, and fold the update into a round that opens anyway.**

- A PR still waiting for CI, for reviewers, for a draft to be marked ready,
  or for answers to its items is not woken just because `main` moved. It is
  updated once, when it is otherwise ready, against the newest `main`, so
  every merge to `main` in between costs it nothing.
- When a round opens for other work (a failed check, a review thread, a
  conflict, a push by someone else) and the branch is compared behind, that
  round also carries `behind`. The agent merges the base as part of work it
  does anyway, and no extra round is used.
- Only PRs a human could merge right now are kept up to date. That is exactly
  the set for which "ready to merge" must mean "tested with the current base".
- Merges that land within one poll interval (60 s by default) coalesce
  naturally: the next poll compares against the newest base head.

A time-based debounce, such as waiting until the base has been stable for N
minutes, was considered and rejected for this increment. It delays every
update by a fixed time, and needs stored state (when the base head was first
seen). It also helps only when several merges land within minutes of each
other, which the poll interval already partly covers.

The remaining cost is inherent in "up to date before merging" without a merge
queue. With K PRs otherwise ready at once, each merge makes the other K − 1
behind, so merging them one by one costs about K²/2 updates. Each update runs
the previous stage's checks in its own workspace, so K checks can run at the
same time on the hosts. In practice humans merge one PR and the others are
updated before the next merge. Serializing updates per base branch (one PR at
a time, like a merge queue) is a possible extension.

### Rounds and `maxRounds`

An update round is a round like any other: opening it increments the round
counter, and a watch out of rounds escalates as today
(`PR #123: all 20 rounds used; 1 item still need work`). A round that also
carries other work costs nothing extra.

A PR therefore uses one round per base move that happens while it is
otherwise ready, plus its CI and review rounds. With the default of 20 this is
enough for a moderately busy repository. Projects where `main` moves often
while PRs wait for a human should raise `maxRounds` (up to 100). An admin can
also grant rounds with `agency ticket pr resume --rounds N`. The guide documents
this. Not counting update-only rounds was considered: the round limit exists
to stop unattended loops, and a stream of base updates is not one. But a
separate budget is a new concept, and every update still runs checks and
burns agent time, so this increment keeps one budget. It is listed as a
possible extension.

### Readiness

The readiness rules of [pull-request-design.md](pull-request-design.md)
("Readiness and merge") are unchanged. With the setting on, one rule is
added:

- the latest observation has a comparison for the PR's current head
  (`headTarget.oid == headRefOid`) and it shows `behindBy == 0`.

The PR is not ready while the comparison is unknown (no comparison, stale
head, deleted base). This keeps the guarantee that "ready to merge" is never
shown for a PR that may be behind. The status then says `PR #123: waiting for
GitHub to compare the branch with main` (`awaiting_external`). The next poll
normally resolves it.

Internally, the existing `ready()` is split. `readyExceptBase()` holds today's
rules, with compared behind excluded from the conditions. `ready()` is
`readyExceptBase()` plus the new rule when the setting is on. The condition
derivation uses `readyExceptBase()`, which avoids a cycle between conditions
and readiness. With the setting off, `ready()` equals `readyExceptBase()`,
which is today's function.

### Ticket status

| State | Status | Reason |
| --- | --- | --- |
| Compared behind, round open | `working` | `PR #123 round 4/20: the developer agent is updating the branch with main` (conditions are listed in words; only `behind` changes, `conflict` and `head_moved` keep today's text) |
| Compared behind, the round cannot open yet (a handoff or transition is in progress) | `awaiting_external` | `PR #123: waiting for the developer agent to update the branch with main` |
| Otherwise ready, comparison unknown | `awaiting_external` | `PR #123: waiting for GitHub to compare the branch with main` |
| Agency runs the checks of a submitted round | `working` | `Agency is verifying pull-request → done`, the existing running-attempt reason |

The board shows the ticket's status reason and already has a chip for the
`behind` condition ("Behind the base branch"), so it needs no code change.
`agency ticket show` prints the new reasons, and its PR section gains one line
when the setting is on (see CLI).

### Re-verification after the update

Options considered:

- **The wake-up tells the agent which checks to run.** Cheap, but Agency would
  take the agent's word that it ran them, and on which commit. Every other
  stage verifies such claims itself.
- **Agency runs the previous stage's command checks at round submission
  (chosen).** The agent merges the base, pushes, and requests the transition
  as it does for every round. Agency checks the round as today, and confirms on
  GitHub that the pushed head contains the base. If the round
  merged the base, Agency then runs the checks in the worker workspace with the
  existing `agentruntime.Paseo.RunChecks`, the same runner and terminal path
  as stage verification. The round ends only when they pass, and the PR can be
  ready only after the round ends. A PR is therefore never ready with a merge
  that was not checked.

The chosen option fits the PR round model. Round submission already reserves
a `running` transition attempt, inspects Git and GitHub outside a database
transaction, and records the outcome as a `VerificationResult`. Running
commands adds three things:

1. **Detached execution.** The checks can take minutes, longer than an
   agent's shell tool waits. Submission therefore runs like
   `verifiedTransition`: the attempt runs in a store goroutine under the
   store's lifetime, a repeated `agency ticket transition` by the same session
   attaches to it (`attachAttempt`), and other requests get the existing 409
   "transition verification is already running". The goroutine and attempt
   bookkeeping of `verifiedTransition` move into a shared helper used by both.
   Only submissions that will run checks are detached. Whether checks apply
   (point 3 below) is known before the attempt is reserved, from the round
   record and the applied configuration. Every other submission keeps today's
   synchronous path unchanged: it is quick (one GraphQL read and one Git
   snapshot), and with the setting off no submission is detached. A repeated
   request during it still gets 409, a disconnect still fails it, and nothing
   changes for projects that do not enable the setting. A single detached path
   for all submissions was considered. It would also change those three
   behaviors for projects that never enable the setting, which contradicts
   "with the setting off, behavior is unchanged", and it buys nothing for an
   operation that takes a second. Starting a watch stays synchronous; it runs
   no commands.
2. **Which checks.** The checks are the `verification.checks` of the stage
   immediately before the PR stage, the one whose transition leads into it.
   For `implement → pull-request`, that is `implement`'s checks. They are
   read from the applied configuration when the round is submitted. Only
   command checks run: that stage's agent review and human gates are not
   repeated for a merge of the base. If the PR stage is the first stage, or
   the previous stage has no command checks, Agency runs nothing and up to date
   means only "contains the current base". The guide says so.
3. **When.** Checks run only with the setting on, and only for a round whose
   recorded conditions include `behind` or `conflict`. Both mean the agent
   merged the base, and a resolved conflict is the riskiest merge. Rounds for
   review threads, comments, failed CI or someone else's push run no checks,
   as today; CI and reviewers cover those. With the setting off, no checks
   run.

The submission order is:

1. Read the PR on GitHub, with the comparison when the setting is on, and
   snapshot the worktree; run `evaluateRound` as today. If anything is missing
   (unpushed commit, unanswered thread, no new head for `behind`), fail fast
   without running checks; the round stays open.
2. With the setting on and a round whose conditions include `behind` or
   `conflict`, `evaluateRound` also requires that the head contains the base,
   because a new head alone does not prove that the base was merged. The fresh
   observation's comparison must belong to the PR head
   (`headTarget.oid == headRefOid`) and show `behindBy == 0`. Otherwise the
   submission fails fast, before any check runs:
   - behind: "PR #123: the branch is still 2 commits behind main (head
     abc1234, main e2b3e2a). Merge origin/main into your branch (git fetch
     origin, then git merge origin/main), commit and push; do not rebase or
     force-push. If main moved after your merge, merge it again.";
   - unknown (no comparison, a comparison for another head, or no base ref):
     "PR #123: GitHub has not compared abc1234 with main yet, so Agency cannot
     confirm that the branch contains main. Request the transition again in a
     minute." The agent resubmits. GitHub normally has the comparison by
     then, because the comparison is computed when the query runs.

   With the setting off, the `behind` and `conflict` rules are today's (a new
   head). Without this rule, an agent that pushed an unrelated commit would
   pass, Agency would run minutes of checks on a head that is still behind and
   close the round, and the next poll would open another `behind` round:
   one wasted round and one wasted check run per mistake, and the checks would
   not have run on the merged result.
3. If checks apply, run them in the worker workspace. The attempt's
   `definition` is the previous stage's verification restricted to its checks,
   and `checks` holds the results, so `agency ticket show` ("Last transition
   verification") and `agency ticket verification list` show them like any
   verification.
4. Snapshot the worktree again. HEAD must be unchanged and the worktree clean;
   otherwise the attempt fails with "HEAD changed while Agency ran the checks;
   request the transition again".
5. Finish as today: in one transaction, if the ticket and round are unchanged,
   close the round with `submitted_head` set to the checked HEAD and apply the
   observation.

If a check fails, the attempt is `failed`. Its error names the failed checks,
for example "The implement stage's checks failed on abc1234 after the merge
of main: unit-tests. Fix the failure, commit and push, then request the
transition again; the round stays open". The round stays open, and the agent
fixes, pushes and resubmits. A failure caused by the base itself, not by the
merge, is a reason to escalate. The wake-up says so.

Trade-offs: a round with an update takes as long as the checks, and the
checks run after the agent pushed the merge rather than before. The pushed
commit is not reported ready in the meantime, because readiness requires the
round to be closed and the head to equal the checked `submitted_head`. The
wake-up asks the agent to run the same commands before pushing, so a failure
is usually caught without a second push. Heavy checks (Docker integration
tests) from several PRs updating at once compete for the hosts (see Avoiding
update storms).

### Wake-up and submission texts

The `behind` texts in `internal/tickets/pull_request_flow.go` become accurate
for both causes, and say what Agency checks.

- `conditionAction` for `behind`:

  > the branch is behind main: it must contain main's latest commit before the
  > PR can be merged. Merge origin/main into your branch, commit and push; do
  > not rebase or force-push.

  With the setting on and checks to run, the round message adds one paragraph
  after the conditions:

  > After you merge main, Agency runs the implement stage's checks on your HEAD
  > when you request the transition: unit-tests (`go test -race ./...`),
  > board (`mise run ui:test`). Run them before you push. If a check fails
  > because of main itself, not because of the merge, escalate with agency ticket
  > pr escalate.

  The same paragraph is used when the round's conditions contain `conflict`.

- `evaluateRound` for `behind` without a new head: "merge origin/main into
  your branch (it must contain main's latest commit), commit and push". The
  parenthesis no longer mentions branch protection.
- `pullRequestGuidance` (the PR stage prompt suffix) gains one sentence when
  the setting is on: "This project requires the branch to contain the
  current main before the PR is ready: when main moves, Agency wakes you to
  merge it, and runs the implement stage's checks on the result."

## Affected components

| Component | Change |
| --- | --- |
| `internal/workflow` | `PullRequest.RequireUpToDate bool` (`requireUpToDate`); `Workflow.PreviousStage(name)` helper. |
| `openapi/openapi.yaml` | `PullRequestConfig.requireUpToDate`; `PullRequestSummary.require_up_to_date`, `base_head`, `behind_by`. |
| `internal/api`, board generated client | Regenerated with `mise run generate`. |
| `internal/github` | `Ref.CompareHead`; per-alias comparison in `observeBatch`; `Observation.Comparison`; the same comparison on the single-PR observation at submission. |
| `internal/tickets/pull_request.go` | `liveConditions` and `ready` split as above; `waitingReason` and `roundReason` texts; summary fields. |
| `internal/tickets/pull_request_observe.go` | `PollPullRequests` sets `CompareHead` for watches whose stage has the setting on; `maybeOpenRound` passes items to the condition derivation. |
| `internal/tickets/pull_request_flow.go` | Comparison rule for `behind`/`conflict` rounds, detached submission when checks run, previous-stage checks, second snapshot, texts. |
| `internal/tickets/verification.go` | The detached-attempt goroutine of `verifiedTransition` moves into a helper shared with PR submission. |
| `internal/apimapping` | Map the new summary fields. |
| `internal/ticketoutput` | One line in the PR section (see CLI). |
| `integration/testdata/fake-gh` | Log whether a query asks for a comparison; report a `NOT_FOUND` error for a stored node whose `baseRef.compare` is null, as GitHub does. |
| Board | No code change (the summary schema is non-strict; the `behind` chip exists). |

## Project YAML

```yaml
- name: implement
  agent: developer
  prompt: Implement and test the change, then commit it.
  verification:
    execution: worker-workspace
    checks:
      - name: test
        kind: command
        command:
          run: mise run test
- name: pull-request
  agent: developer
  prompt: Open a PR using the repository template and address review feedback.
  pullRequest:
    maxRounds: 40
    requireUpToDate: true
```

| Field under `stages[].pullRequest` | Required | Meaning |
| --- | --- | --- |
| `requireUpToDate` | No | When `true`, the PR is ready to merge only when its branch contains the current head of its base branch, whether or not GitHub requires it. When the branch is behind, Agency wakes the agent to merge the base, then runs the previous stage's command checks on the result before it accepts the round. Default `false`. |

Validation: a boolean; unknown fields are still rejected. No other rule: a
previous stage without command checks is allowed and documented. The setting
takes effect at the next poll of existing watches, like `maxRounds`. Turning
it off makes a PR that was only compared behind ready again at the next poll.
An open update round stays open until the agent submits it. Checks run at
that submission only if the setting is still on.

The setting is not added to `examples/agency-workflow-pull-request.yaml`'s
default. The example gets a commented line, so the default behavior stays
the documented one.

## Stored state

No table, column or migration changes.

- **`pull_requests.observation`** (JSON) gains an optional `comparison`:

  ```json
  "comparison": {"base_oid": "e2b3e2a…", "head_oid": "5397993…", "status": "DIVERGED", "ahead_by": 2, "behind_by": 16}
  ```

  It is absent when the setting is off, when GitHub returned no comparison, or
  for observations stored before this change. Absent means unknown. Each poll
  replaces the whole observation, as today, so there is no transition between
  comparison states to manage. The stored value is always the latest
  observation, and every derived value (conditions, readiness, reasons) is
  computed from it on read.
- **`pull_request_rounds.conditions`** already stores `behind`. A round opened
  for compared behind looks exactly like one opened for GitHub's `BEHIND`.
- **`transition_attempts.result`** of a round submission: when checks ran,
  `definition` holds `{execution: worker-workspace, checks: [...]}` of the
  previous stage and `checks` holds their results. Both fields exist today and
  are empty for PR attempts. `commit` is set to the checked HEAD.

### Failure, retry and concurrency

- **Poll failures.** A comparison that GitHub cannot compute is not a poll
  failure (see Detecting behind). A request that fails as a whole is handled
  as today: backoff, rate-limit reset, `failed` after five failures.
- **Submission attempt states.** Unchanged:
  `running → waiting_for_pull_request` (round accepted) or
  `running → failed` (something missing, the head still behind or not yet
  compared, checks failed, HEAD changed, the ticket or round changed). The round row stays open on every failure, and the
  agent retries with `agency ticket transition`.
- **Client disconnects.** A submission that runs checks continues detached;
  the same session's repeated request waits for it, and others get 409. A
  submission without checks behaves as today: it is synchronous, a
  disconnect fails it, and the agent requests the transition again.
- **Server restart during the checks.** `interruptedAttempts` marks the
  attempt `failed` ("Agency restarted before verification finished; request the
  transition again"), as for any verification. The round is still open and
  the agent resubmits; the checks run again.
- **Polls during the checks.** The poll loop keeps observing. It cannot open
  a round while one is open, and `moveOnMerged` waits while a transition
  attempt is running (`pullRequestBusy`), so a merge seen during the checks
  moves the ticket at the first poll after the attempt finished.
- **Base moves during the checks.** The round is accepted for the checked
  head. The next poll sees the branch behind again and, once the PR is
  otherwise ready, opens a new update round.
- **Someone pushes during the checks.** The second snapshot catches a local
  HEAD change. A push to GitHub only appears at the next poll: the remote head
  differs from `submitted_head`, which is `head_moved`, as today.
- **Configuration changes.** The setting and the checks are read from the
  applied configuration at each poll and at submission. Applying a changed
  project is rejected with 409 while an attempt of the project is running, as
  for verifications today, so the checks never run against a configuration
  that changed underneath them.

## OpenAPI

Update `openapi/openapi.yaml` first and run `mise run generate`.

```yaml
PullRequestConfig:
  properties:
    requireUpToDate:
      type: boolean
      description: >-
        Require the PR branch to contain the current head of its base branch
        before the PR is ready to merge, whether or not GitHub requires it.
        Agency wakes the agent to merge the base and runs the previous stage's
        command checks on the result. Defaults to false.
PullRequestSummary:
  properties:
    require_up_to_date: {type: boolean, description: The stage requires the branch to be up to date with its base.}
    base_head: {type: string, description: "Head commit of the base branch in the latest comparison; only with require_up_to_date."}
    behind_by: {type: integer, description: "Commits of the base branch missing from the PR head in the latest comparison; absent while unknown."}
```

The condition enums are unchanged: `behind` already exists. No new
operations, statuses or scopes. Workers already read the PR summary.

## CLI

No new commands or flags, so `docs/cli.md` does not change. Regenerate it
anyway with `mise run docs:generate` to confirm.

`agency ticket show` adds one line to the PR section when
`require_up_to_date` is set:

```text
Base main at e2b3e2a: the branch is 3 commits behind; Agency wakes the agent to merge it once the PR is otherwise ready.
Base main at e2b3e2a: the branch is up to date.
Base main: not compared yet.
```

The status reasons in "Ticket status" appear in the usual status line.

## Documentation

- `docs/project-yaml.md`: `requireUpToDate` in the `stages[].pullRequest`
  table, and the example.
- `docs/pull-requests.md`: a "Keep the branch up to date" section covering
  when to use the setting (no branch protection, no CI, several tickets in
  flight), what the agent is woken for, which checks Agency runs, the readiness
  rule, the storm-avoidance rule, the `maxRounds` advice, and the status
  reasons. The wake-up list in "Open a PR and submit rounds" mentions both
  causes of `behind`.
- `docs/pull-request-design.md`: the Observation table row for `behind` (both
  sources), "Readiness and merge" (the extra rule), "Round submission" (checks
  for update rounds), the `pullRequest` field table, and a pointer to this
  document.
- `docs/features.md` / `docs/workflows.md`: one line in the PR feature entry,
  if they list PR settings.
- `examples/agency-workflow-pull-request.yaml`: a commented `requireUpToDate`.
- `docs/diagrams/pull-request.svg`: unchanged. It shows rounds and the merge,
  and an update is one more kind of round.

## Test plan

### Unit tests

- `internal/workflow`: `requireUpToDate` parses, defaults to false,
  round-trips through stored configuration, and rejects a non-boolean;
  `PreviousStage` returns the stage before the PR stage and nothing for a
  first stage.
- `internal/github` (fake runner):
  - the comparison is added only to aliases with `CompareHead`, with a quoted
    `refs/heads/…` name, and the shared fragment is unchanged;
  - a comparison is parsed into `Observation.Comparison`;
  - `baseRef: null`, and `compare: null` with a `NOT_FOUND` error on the
    alias's `baseRef.compare` path, still yield an observation without a
    comparison (not an alias error);
  - a query with no `CompareHead` is byte-for-byte today's query.
- `internal/tickets` condition derivation (table tests on `prRow` and items):
  - setting off: `CLEAN` and behind by 3 yields no condition, and the PR is
    ready; `BEHIND` yields `behind` (today's behavior);
  - setting on, otherwise ready and behind: `behind`, not ready;
  - setting on, behind but CI pending, review required, draft, an open item,
    or a round open: no `behind` and not ready;
  - setting on, behind with an open thread: the round's conditions include
    `behind`;
  - setting on, behind with `conflict`: only `conflict`;
  - setting on, behind and GitHub `BEHIND`: exactly one `behind`;
  - setting on, comparison absent, stale (`head_oid` ≠ `HeadOID`) or with no
    base: not ready, no `behind`, reason "waiting for GitHub to compare";
  - setting on, `behind_by` 0 on the current head: ready under today's rules;
  - `waitingReason`, `roundReason` and the summary fields for each case.
- `maybeOpenRound`: an otherwise ready, behind PR opens one round with
  `behind`; with no rounds left it escalates; a pending handoff defers it and
  the reason says the PR is waiting for the agent to update the branch.
- Submission (fake host, fake Git snapshot, fake check runner):
  - setting on, round with `behind` or `conflict`, a new head whose
    comparison still shows `behindBy > 0`: fails with "still … behind main"
    and the check runner is never called; the round stays open;
  - the same with an unknown comparison (absent, `headTarget` ≠ PR head, no
    base ref): fails with "has not compared … yet", no check runs;
  - setting off, round with `behind` and a new head that is still compared
    behind (or not compared): accepted as today;
  - setting on, round with `behind`, comparison `behindBy == 0`: checks of the previous stage run after
    `evaluateRound` passes, are recorded in the attempt (`definition`,
    `checks`, `commit`), and the round closes on success;
  - a failing check leaves the round open with an error naming the check;
  - `evaluateRound` problems fail before any check runs;
  - HEAD changing between the two snapshots fails the attempt;
  - no checks for rounds without `behind`/`conflict`, with the setting off, or
    when the previous stage has none;
  - a submission with checks is detached: it survives a canceled request
    context, a repeated request by the same session attaches, and another
    request gets 409;
  - a submission without checks (setting off, a round without
    `behind`/`conflict`, or a previous stage without command checks) takes
    today's synchronous path: it registers no attempt in `s.attempts`, and a
    canceled request context fails it as today.
- `pullRequestHandoffMessage` and `evaluateRound` texts for `behind` with and
  without checks; `pullRequestGuidance` with the setting on.
- `ticketoutput`: the base line for behind, up to date and unknown.

### Integration tests (`integration/`)

The fake `gh` returns the stored node as is, so the tests add `baseRef` to the
`ghPR` fixture (`BaseHead`, `BehindBy`; `headTarget.oid` is the PR head). A
per-PR `Compare` switch selects what the fixture publishes: `known` (the
default, as above), `stale` (`headTarget.oid` is an older commit), `none`
(`compare: null`, with a `NOT_FOUND` error on the alias's
`pullRequest.baseRef.compare` path, as GitHub does for an unresolvable head
ref) and `noBase` (`baseRef: null`). Specs flip it at runtime and publish. The
fake logs whether each query asked for a comparison. The PR workflow of
`setupPRFor` gets a variant with `requireUpToDate: true`. Its `implement`
stage has a fast command check that fails while a marker file
`broken-by-main.txt` exists in the worktree.

1. **Behind without branch protection.** Start a watch; the PR is `CLEAN`,
   approved, checks green, `behindBy: 0`, so it becomes ready. A commit lands
   on `main` in the project repository (the conflict spec does the same) and
   the fixture reports `behindBy: 1` with `mergeStateStatus` still `CLEAN`.
   The ticket leaves "ready to merge", and round 1 opens with exactly the
   `behind` condition. The wake-up says to merge origin/main and names the
   implement check. Submitting without a new commit fails with "needs a new
   commit". The agent then commits and pushes an unrelated change without
   merging `main`, and the fixture reports the new head still `behindBy: 1`.
   Submission fails with "still 1 commit behind main", and `ticket
   verification list` shows that the attempt ran no checks. The agent merges `main`, which brings in `broken-by-main.txt`, and
   pushes. Submission runs the check, fails with the check's name, and the
   round stays open (`ticket verification list` shows the failed check). The
   agent removes the file, commits and pushes; the fixture reports the new
   head with `behindBy: 0`. Submission passes, the attempt shows the passed
   check, and the PR returns to "PR #7 is ready to merge".
2. **Not woken while otherwise not ready.** With the setting on, a PR behind
   its base with CI pending stays `awaiting_external` ("waiting for CI") and no
   round opens. When CI passes, the `behind` round opens.
3. **GitHub also reports `BEHIND`.** With the setting on and the fixture
   reporting both `mergeStateStatus: BEHIND` and `behindBy: 2`, one round
   opens with one `behind` condition and one wake-up (`pull_request` handoff
   count).
4. **Comparison unknown.** With the setting on and a PR otherwise ready and
   up to date (ready to merge), the fixture switches to `none`: the ticket
   leaves "ready to merge" and shows `awaiting_external` with "waiting for
   GitHub to compare the branch with main", the PR summary has no conditions,
   and no round opens over several polls (the round number stays the same and
   no `pull_request` handoff is queued). The same holds for `stale` and
   `noBase`. Switching back to `known` with `behindBy: 0` makes the PR ready
   again. During a `behind` round, a submission while the fixture reports
   `none` fails with "has not compared" and runs no checks; after switching to
   `known`, resubmitting succeeds.
5. **Setting off is unchanged.** The existing PR specs keep passing unchanged.
   Additionally, a PR behind by 1 with `CLEAN` is reported ready, and the fake
   `gh` log shows no query asked for a comparison. A `behind` round
   (GitHub `BEHIND`) is submitted with a new head as today, without checks and
   without a comparison.

The restart spec already covers a round across a restart, on the unchanged
synchronous path. The detached attempt across a restart is covered by the
unit tests of `interruptedAttempts` and by the shared helper.

### Board and E2E

No board code changes; `mise run ui:check` and `ui:test` must pass with
the regenerated client. Real-model E2E tests are not needed: the agent's
instructions change only in the `behind` text, which the integration tests
assert.

### Checks before committing

`mise run generate` with a clean diff, `mise run check`, `mise run test`,
`mise run docs:generate`, `mise run docs:check` and `mise run integration`.

## Possible extensions

- Serialize updates per base branch, so that only one otherwise ready PR is
  updated at a time, as a merge queue does. Others wait for their turn.
- Count update-only rounds against a separate budget, or not at all.
- Reuse checks that already passed on the same head within a round.
- Re-verify every round with a new head, not only rounds that merged the base,
  for repositories without CI.
- Let the setting name the checks to run instead of using the previous stage's.
- Let Agency update the branch itself (GitHub's "update branch"), which needs
  write access Agency does not have today.
