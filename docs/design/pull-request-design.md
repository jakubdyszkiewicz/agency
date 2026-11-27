# Pull request stage design

Status: implemented (see Implementation notes). This document describes a workflow stage in which an agent
opens a pull request for the ticket's branch and looks after it until it is
merged ("PR babysitting"). The agent keeps the PR mergeable, makes CI pass and
answers every review comment, either with a fix or with a reasoned reply. The
stage ends when a human merges the PR.

## Goals and boundaries

- A workflow can contain a stage whose exit condition is "the ticket's PR is
  merged", not "the agent asked to move on".
- The agent does all the work on GitHub with `gh` and `git`, as a bot account:
  it pushes, opens the PR, reads comments and CI logs, replies to comments and
  re-runs jobs.
- Agency watches the PR. It polls GitHub itself, with read-only access, and wakes
  the agent when something needs it: a failed check, a merge conflict, a new
  review comment, or a push to the branch by someone else. The agent never
  polls. While it waits for CI or reviewers, it is not running.
- Agency never trusts the agent's word that CI passes, that a commit is pushed or
  that the PR is merged. It checks these on GitHub and in the worker workspace,
  as `verifiedTransition` does for other stages.
- Agency never merges. A human merges on GitHub; Agency sees the merge and moves the
  ticket to the next stage.
- The loop is limited. When it cannot progress (the round limit is reached, the
  agent asks for help, or the PR is closed), an admin is asked to act.

Out of scope for the first increment: Agency performing GitHub actions on behalf
of the agent, merging from Agency, webhooks, hosts other than GitHub, and more
than one PR per ticket. See Possible extensions.

## Terminology

| Term | Meaning |
| --- | --- |
| PR stage | A stage with a `pullRequest` block. |
| Stage agent | The named agent of the PR stage. It opens the PR and handles every round. It is usually the agent that implemented the change, so that it still has the context. |
| Watch | Agency's record of the ticket's PR and its latest observation of it. |
| Agent login | The GitHub login of the PR's author: the bot account the agent used to open it. |
| Agent comment | A GitHub comment by the agent login. |
| Item | Something on the PR that the agent must answer or fix: a review thread (`T1`), a conversation comment or review body (`C1`) or a failed check (`K1`). Labels are stable for the lifetime of the watch and are used in Agency's messages and output. |
| Condition | A PR state that the agent must fix but does not reply to: merge conflict, branch behind its base, or remote head moved by someone else. |
| Round | One wake-up of the stage agent with a batch of items and conditions, ending when the agent requests the transition. |

## Why a stage, not a verification

The review loop is a transition verification because the agent decides when
the stage is finished and the review only checks the result. With a PR, the
stage finishes with an event outside Agency (the merge), possibly days later, and
done by a human. A PR stage therefore:

- is entered normally, at the end of the previous stage, with its usual
  checks, review and gates, and a handoff if the agent changes;
- ends when Agency sees the merge, and Agency then moves the ticket to the next
  stage itself;
- has no `verification` block in the first increment. CI and the reviewers on
  GitHub take the place of command checks and agent review, and the human merge
  takes the place of a gate.

A typical workflow is `design → implement → pull-request`, with command checks
and an agent review on `implement`, so most problems are found before the PR is
opened.

## Project configuration

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: example-project
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
  agents:
    - name: developer
      provider:
        kind: codex
        codex:
          thinking: medium
          mode: auto-review
      prompt: |
        Follow AGENTS.md. When Agency returns next_action: yield, end your turn.
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
          prompt: Implement the change and its tests, commit, then request a transition.
          verification:
            execution: worker-workspace
            checks:
              - name: unit-tests
                kind: command
                command:
                  run: go test -race ./...
        - name: pull-request
          agent: developer
          prompt: |
            Open the PR with gh. Describe what changed, why, and how it was
            tested, following the repository's PR template. Request review
            from alice and add the label agency.
          pullRequest:
            maxRounds: 20
```

### `spec.repository`

`spec.repository` is new and required. It names the project's repository as
`HOST/OWNER/NAME`, for example `github.com/example/project`. It is the
project's single source for the repository, for the PR stage and for later
features.

`agentRuntime.paseo.projectKey` becomes optional and is inferred from it as
`remote:` followed by the repository, which is how Paseo keys a project whose
Git remote is that repository: `github.com/example/project` gives
`remote:github.com/example/project`. Set `projectKey` explicitly only when
Paseo keys the project differently, for example a repository without a GitHub
remote in tests. `agentRuntime.paseo` itself becomes optional when it would
contain only the inferred key.

This is a breaking change for `agency apply`: every project must add
`spec.repository`. The examples, test data and the counter demo are updated
with it. Projects already stored in the database keep working:
`workflow.DecodeStored` fills `repository` from a stored project key of the
form `remote:HOST/OWNER/NAME`. A stored project without such a key has no
repository until it is applied again; that only matters for PR stages, which
it cannot contain yet.

### `pullRequest`

| Field | Meaning | Default |
| --- | --- | --- |
| `maxRounds` | How many times Agency may wake the agent for this PR before it stops and asks an admin. This limits unattended loops, such as a check that keeps failing after every fix or re-run. 1 to 100. | 20 |
| `requireUpToDate` | Require the branch to contain the base branch's current head before the PR is ready, whether or not GitHub enforces it; after an update Agency runs the previous stage's command checks. See [pull-request-up-to-date-design.md](pull-request-up-to-date-design.md). | `false` |

Draft status, reviewers and labels are not configuration: the agent sets them
with `gh pr create`, as the stage prompt says.

The PR's base branch is not configured either; it comes from the dispatch (see
Base branch).

Validation on apply:

- A PR stage requires an `agent`, a Paseo agent runtime, and a `spec.repository`
  on `github.com`.
- A PR stage may not have `verification`.
- A workflow may contain at most one PR stage.
- Applying the project does not contact GitHub. Access problems are reported on
  the ticket when Agency first looks for the PR.

A changed `pullRequest` block takes effect at the next observation of an
existing watch. A lower `maxRounds` escalates a watch that has already used
more. Unlike a review, a watch is not canceled when the workflow digest
changes, because the PR still exists on GitHub. It ends if the stage is removed
or renamed.

### Base branch

`agency ticket dispatch --base REV` (default `main`; the board sends the same
field) names the Git revision the ticket's worktree is branched from. Paseo
creates the ticket branch `agency/<project>-<ticket>-<dispatch>` from it, and Agency
stores it on the dispatch (`ticket_dispatches.base_ref`). Agent reviews already
use it to find the commits made for the ticket.

The PR should merge back where the ticket started. If the dispatch base names a
branch (`main`, `origin/main`, `refs/heads/main` and `refs/remotes/origin/main`
all name `main`), that branch is the PR's base. Agency tells the agent to run
`gh pr create --base main` and checks that the PR targets it. This matters for
a ticket dispatched from a release branch: without `--base`, `gh` would target
the repository's default branch. If the dispatch base is a tag or a commit, Agency
does not know the intended target. It then accepts any base and the guidance
asks the agent to target the repository's default branch.

## GitHub access

Agents and Agency use different credentials.

- **Agents** run in their own containers, which provide the bot's `gh` and Git
  credentials. The bot needs write access to the repository to push branches,
  open PRs, comment and re-run workflows. Agency does not pass or configure GitHub
  credentials for agents.
- **The Agency server** runs `gh api graphql` for its observations. It needs read
  access only: pull requests, contents, checks, commit statuses and actions. It
  reads the token from `AGENCY_SERVER_GITHUB_TOKEN` and passes it to `gh` as
  `GH_TOKEN` in the environment of the commands it runs, so it never uses the
  host's own `gh` login. For the persistent local installation, put it in
  `~/.config/agency/server.env`. Without it, applying a project with a PR stage
  still succeeds, but starting a watch fails with an explanation.

| Server variable | Meaning | Default |
| --- | --- | --- |
| `AGENCY_SERVER_GITHUB_TOKEN` | Read-only token for observations. | none; required for PR stages |
| `AGENCY_SERVER_GITHUB_POLL_INTERVAL` | Time between polls. Positive, at most 15m. | `60s` |

### Token permissions

Use fine-grained personal access tokens (or, later, a GitHub App) limited to
the projects' repositories. For repositories owned by an organization, the
token's resource owner must be the organization, which may have to allow or
approve fine-grained tokens. Classic tokens are not recommended: for private
repositories their only usable scope, `repo`, grants write access.

`AGENCY_SERVER_GITHUB_TOKEN` (read only):

| Repository permission | Access | Used for |
| --- | --- | --- |
| Metadata | Read | Required by GitHub for every token. |
| Pull requests | Read | Finding the PR for a branch; state, mergeability, review decision, reviews, review threads and their comments. |
| Issues | Read | Conversation comments on a PR, which GitHub stores as issue comments. |
| Checks | Read | Check runs on the head commit. |
| Commit statuses | Read | Commit statuses on the head commit (CI systems that report statuses instead of check runs). |
| Actions | Read | The workflow run behind a check run, whose ID goes into the wake-up message. |
| Contents | Read | Commits: the head and merge commits. |

No organization or account permissions are needed.

The bot's token, configured in the agent containers, for reference:

| Repository permission | Access | Used for |
| --- | --- | --- |
| Metadata | Read | Required. |
| Contents | Read and write | Pushing the ticket branch. |
| Pull requests | Read and write | Opening the PR, replying to review threads. |
| Issues | Read and write | Conversation comments and labels on the PR. |
| Actions | Read and write | Reading CI logs, re-running failed jobs. |
| Checks, Commit statuses | Read | Reading check results. |
| Workflows | Read and write | Only if agents may change files under `.github/workflows/`; GitHub rejects such pushes without it. |

Requesting a team as reviewer additionally needs the organization permission
Members: Read. The bot must not be a bypass actor of the base branch's rules
(see Preventing the agent from merging).

### Server dependency

The server needs the `gh` CLI. It is added to the Agency container image, and the
local installation checks for it. `agency serve` logs a warning at startup when a
project has a PR stage but `gh` or `AGENCY_SERVER_GITHUB_TOKEN` is missing.

The server talks to GitHub through a small `PullRequestHost` interface, with a
`gh` implementation. A later implementation can use the API directly, a GitHub
App or webhooks without changing the stage.

### Polling

One loop polls every active watch on the server at once, not one PR at a time.
Each cycle sends one GraphQL request per batch of up to 20 PRs; a request can
include PRs from any number of repositories, each under its own alias:

```graphql
query {
  pr1: repository(owner: "example", name: "project") { pullRequest(number: 123) { ...Watch } }
  pr2: repository(owner: "example", name: "other")   { pullRequest(number: 7)   { ...Watch } }
}
```

GitHub's GraphQL rate limit counts the nodes a query requests, not the number of
requests. Ten watched PRs polled every minute use a few hundred of the 5,000
points per hour. A PR with more threads or comments than fit in one page gets
follow-up requests for the remaining pages.

Cheaper change signals, such as a PR's `updatedAt` or the repository events
feed, do not reliably reflect CI results, so Agency does not use them to skip PRs.
Webhooks are the better long-term solution, but need a public URL.

## Agent identity

The agent opens the PR with the bot account, so the PR's author is the agent
login. Every comment by that login is an agent comment, and every other comment
is external. Several tickets can share one bot: a watch only reads the comments
on its own PR.

The agent must open the PR itself. If a human opens it, the human becomes the
agent login and their comments are treated as the agent's. The guidance and the
watch start say so; an admin who must open a PR for the agent should open it
with the bot account.

### Bot comments

GitHub marks comments by GitHub Apps with the author type `Bot`, for example
Dependabot, coverage reporters, preview deployments and AI reviewers. Many post
a new conversation comment on every push, which would wake the agent each time.
Therefore:

- review threads count, whoever the author, so the agent answers AI reviewers'
  inline comments;
- conversation comments and review bodies by `Bot` authors are ignored.

There is no setting. The agent's own bot is usually a regular user account
(a "machine user"), so this rule does not affect it; its comments are agent
comments in any case.

### Preventing the agent from merging

The bot's write access lets it merge too. Agency cannot prevent that; GitHub can:

- Require a pull request with at least one approval on the base branch. GitHub
  never lets an author approve its own PR, so the bot cannot get its PR
  approved by itself.
- Restrict who can update the base branch: a ruleset with "Restrict updates"
  that only people with bypass permission can pass, or in organizations, the
  classic branch protection push restriction. Merging updates the base branch,
  so the bot cannot merge even after a human approves.

The guidance also forbids merging, closing and re-targeting. If Agency observes a
PR merged or closed by the agent login, it still records the merge and moves
the ticket on, because a merge cannot be undone. It also marks the transition
with a warning shown on the board and in `agency ticket show`: "PR #123 was merged
by the agent's bot account".

## Lifecycle

```text
previous stage: transition passes → ticket enters pull-request   [handoff if the agent changes]

Agency, when the same agent keeps the stage and ends its turn without opening the PR:
  no watch for this entry, no verification or handoff in progress, agent idle past
  the idle grace → one round-0 wake-up (purpose pull_request_open): open the PR, then
  agency ticket transition 42. Sent at most once per entry; afterwards awaiting_input

stage agent, round 0: open the PR
  git push -u origin HEAD
  gh pr create --base main --title "…" --body-file pr.md [--reviewer …] [--label …]
  agency ticket transition 42
    Agency: worktree clean, on a branch
         find the open PR for this branch, check its base and head
         start the watch → waiting_for_pull_request, next_action: yield

Agency, every poll:
  read all watched PRs, their checks, threads, comments and reviews
  merged                          → move the ticket to the next stage, end the watch
  closed without merge            → awaiting_input; stop waking the agent
  items or conditions need work   → open round N, wake the stage agent
  ready                           → awaiting_gate "PR #123 is ready to merge"
  otherwise                       → awaiting_external, for example "waiting for CI 4/7"

stage agent, round N (woken with a summary of the round)
  agency ticket show 42                the round: items, failed checks, conditions
  gh pr view / gh api graphql …     read the threads and comments in full
  gh run view RUN --log-failed      read CI failures
  git merge origin/main             if the branch conflicts or is behind
  fix, commit, git push
  gh api …/comments/ID/replies -f body="Fixed in abc1234. …"
  gh api …/comments/ID/replies -f body="I'm not changing this because …"
  gh pr comment 123 --body "…"
  gh run rerun RUN --failed         a check failed for reasons unrelated to the change
  agency ticket pr escalate 42 -m "…"  stop and ask an admin for help
  agency ticket transition 42 → waiting_for_pull_request, next_action: yield

human: merges on GitHub → Agency moves the ticket on at the next poll
```

`agency ticket transition` stays the single command an agent uses to say "I am
finished for now" in every stage. In a PR stage it never moves the ticket. It
starts the watch or validates the round, and returns `waiting_for_pull_request`
with `next_action: yield`. Only Agency moves the ticket, when it sees the merge.

The agent always brings its branch up to date by merging the base into it.
It never rebases or force-pushes, so review comments keep their positions and
Agency can check that history was not rewritten.

### Starting the watch

The first transition request in the PR stage, while there is no active watch,
starts it. Agency:

1. Takes a Git snapshot of the worker workspace through the existing Paseo
   terminal path, extended with `git symbolic-ref --short HEAD`. The worktree
   must be clean and HEAD must be on a branch.
2. Looks up open PRs in `spec.repository` whose head is that branch. There must
   be exactly one, from the same repository (not a fork), targeting the base
   branch if the dispatch base names one. Otherwise the response says what to
   do, for example "No open PR has head agency/example-42-ab12cd34. Push the
   branch and open it with gh pr create --base main, then request the
   transition again."
3. Checks that the PR head equals the local HEAD. Otherwise the agent is told to
   push.
4. Records the watch with the PR author as the agent login and with round 0
   ending at this head. The PR is included in the next poll, which Agency starts
   immediately.

If the PR is already merged at this point, the watch records the merge and the
ticket moves on.

### Observation

For each PR, a poll reads:

- `state`, `merged`, `mergedAt`, `mergedBy`, `mergeCommit`, `isDraft`, `author`,
  `headRefName`, `headRefOid`, `baseRefName`, `mergeable`, `mergeStateStatus`,
  `reviewDecision`, `reviewRequests`;
- the check runs (with their workflow run IDs) and commit statuses on the head
  commit;
- review threads with `isResolved`, `isOutdated`, path, line and comments;
- conversation comments and review bodies, with their authors' types.

Agency compares this with the stored observation and the items:

| Observation | Effect |
| --- | --- |
| A thread has an external comment newer than its last agent comment, and is not resolved | The thread item becomes `open`. |
| A new external conversation comment or non-empty review body, not by a `Bot` | A `C` item becomes `open`. |
| A check on the head commit concludes `failure`, `timed_out`, `cancelled`, `startup_failure` or `action_required` | A `K` item for that check and head becomes `open`. |
| `mergeable` is `CONFLICTING` | Condition `conflict`. |
| `mergeStateStatus` is `BEHIND` (branch protection requires up-to-date branches) | Condition `behind`. |
| With `requireUpToDate`, GitHub's comparison shows the head lacks commits of the base (`behindBy > 0`), the PR has no conflict, and it is otherwise ready or a round opens anyway | Condition `behind`, the same condition and a single wake-up when both sources agree. See [pull-request-up-to-date-design.md](pull-request-up-to-date-design.md). |
| `headRefOid` differs from the head the agent last submitted, and is not a descendant of it that the agent pushed in the current round | Condition `head_moved`: someone else pushed. The agent must pull first. |
| A thread is resolved on GitHub | Its item becomes `resolved`. |
| A thread becomes outdated after a fix | Nothing changes. The reviewer decides. |
| A failed check runs again on the same head | Its item becomes `rerun` until it concludes. A check that fails again reopens its item. |

Agent comments and checks still running never create items.

### Rounds and wake-ups

Round 0 has no watch, so the poll also looks for stage agents that stopped before opening the PR. When the ticket is in a pull-request stage, no watch has started since the ticket entered it, no verification, handoff, question or gate is in progress, and the stage agent (a Paseo session) has been idle or unloaded longer than the idle grace, Agency queues one `pull_request_open` handoff through the usual durable delivery: open the PR as the stage instructions describe, then run `agency ticket transition`. It is sent at most once per entry into the stage (a restart does not repeat it; entering the stage again allows one more), is canceled when a watch starts, and never blocks the agent's own transition. A reminder canceled before any delivery attempt does not count.

A new round opens at a poll that finds at least one open item or condition,
when:

- no round is in progress (the agent requested the transition for the previous
  one);
- no handoff to or from the stage agent is pending;
- the watch has rounds left. Otherwise it escalates.

Everything a poll finds goes into one round. A reviewer who submits a GitHub
review publishes all its comments at once, so they arrive together. Comments
and check results that arrive while a round is in progress belong to the next
round; the agent is not interrupted.

The round records its items, conditions and starting head. Opening it queues an
`agent_handoffs` row with `purpose = 'pull_request'` to the stage agent. This
reuses durable delivery, retries, leases, failure reporting, and the rule that
transitions wait while a handoff is pending. The message names the round and
the rounds left, the PR URL and the head commit, and lists:

- each item with its label, author, location, a short excerpt, its URL, and
  for a thread the comment ID to reply to;
- each failed check with its URL and workflow run ID;
- each condition with what to do, for example "merge origin/main into your
  branch, resolve the conflicts, commit and push; do not rebase or force-push".

### Round submission

When the stage agent requests the transition during a round, Agency takes a Git
snapshot and reads the PR again, and checks:

1. **Worktree**: `git status --porcelain` is empty.
2. **Pushed**: the PR head equals the local HEAD. If the remote is ahead, the
   agent is told to pull; if the local HEAD is ahead, to push.
3. **History**: the round's starting head is an ancestor of HEAD.
4. **Conditions**: `head_moved` requires that the remote head at the round's
   start is an ancestor of HEAD. `conflict` and `behind` require a new head.
   GitHub computes mergeability after the push, and the next poll re-evaluates
   it. With `requireUpToDate`, a `behind` or `conflict` round also needs
   GitHub's comparison to show that the new head contains the base, and Agency then
   runs the previous stage's command checks on it before closing the round (see
   [pull-request-up-to-date-design.md](pull-request-up-to-date-design.md)); a
   submission that runs checks continues detached from the request.
5. **Items**:
   - a thread item needs an agent comment in the thread newer than its last
     external comment, or the thread must be resolved;
   - a `C` item needs an agent conversation comment newer than it. One comment
     may answer several;
   - a `K` item needs a new head or a re-run of the check on the same head.
6. **Escalation**: if the agent escalated in this round, the checks above are
   skipped.

If any check fails, the response says what is missing, for example "T2
(https://github.com/example/project/pull/123#discussion_r456) has no reply from
example-agency-bot newer than alice's comment. If you replied, check that gh uses
the bot account: gh api user." The round stays open. When every check passes,
the round ends, the result is `waiting_for_pull_request`, and the next poll
decides what happens next.

Agency does not check whether a reply is a fix or a dispute, or whether a fix is
real. The reviewer judges that on GitHub. The guidance asks the agent to name
the fixing commit in every "fixed" reply.

### Readiness and merge

The PR is ready when, in the latest observation:

- it is open and not a draft;
- its head equals the head the agent last submitted, and no round is open;
- there are no conditions;
- every check on the head has succeeded, or was skipped or neutral. When no
  checks are reported, Agency waits one more poll after the head changed before it
  treats this as green, because checks are registered with a delay;
- no item is open;
- `reviewDecision` is not `REVIEW_REQUIRED` or `CHANGES_REQUESTED`;
- `mergeStateStatus` is not `BLOCKED`, `DIRTY` or `UNKNOWN`;
- with `requireUpToDate`, the latest comparison belongs to the current head and
  shows the branch contains the base. An unknown comparison is not ready and
  reads `PR #123: waiting for GitHub to compare the branch with main`.

A ready PR gives `awaiting_gate` with "PR #123 is ready to merge". Readiness
only changes the ticket status; Agency does not act on it. A human merges on
GitHub, whether or not Agency considers the PR ready.

When a poll shows the PR merged, Agency in one transaction:

- records the merge commit, time and merger on the watch and ends it;
- moves the ticket to the next stage, recording a `ticket_transitions` row and a
  `transition_attempts` row with actor `agency/pull-request` and status `passed`;
- queues the normal stage handoff for the next stage. If the next stage has the
  same agent, or is `done`, Agency instead sends the stage agent a notification
  that the PR was merged and it must stop working on it. With `spec.retro`
  enabled and a merge into `done`, that notification is combined with the
  stage agent's retro request into one message (see
  [retro-collection-design.md](retro-collection-design.md)).

This uses the same idle checks as other transitions. If a transition attempt is
running or a handoff is being delivered, the move is retried at the next poll.
It is idempotent: it applies only while the ticket is still in the PR stage
with the same stage version.

## Escalation and recovery

The ticket's status is `awaiting_gate` with a reason, and the agent is not
woken, when:

| Cause | Reason example |
| --- | --- |
| A round is needed but `maxRounds` are used | `PR #123: all 20 rounds used; 2 items still need work` |
| The agent ran `agency ticket pr escalate` | `PR #123: the developer agent asks for help: CI fails on main` |

An admin then fixes the cause (for example repairs main, or answers the
reviewer on GitHub) and runs `agency ticket pr resume 42 [--rounds N] [-m
MESSAGE]`. This grants extra rounds if needed, records the admin and the
message, and lets the next poll open a round. The message is included in the
wake-up.

### Closed PR

When the PR is closed without being merged, the watch's status is `closed`, the
ticket's status is `awaiting_input` ("PR #123 was closed without merging"), and
the agent is not woken. Someone decided this on GitHub, so Agency waits for a
human to say what happens next:

| Intent | Action |
| --- | --- |
| Closed by mistake, or work continues on the same PR | Reopen the PR on GitHub. The next poll continues the watch. |
| Try again with a new PR, for example with another approach | `agency ticket pr resume 42 -m "Reviewers rejected X; do Y and open a new PR"`. On a closed watch, resume ends the watch and wakes the stage agent with the message. The agent opens a new PR, and its next transition request starts a new watch with fresh rounds. |
| The change is no longer wanted | `agency ticket archive 42`. Archiving ends the watch. |
| The change landed another way, for example in another PR | `agency ticket transition 42` as an admin. See below. |

An admin's transition request in a PR stage moves the ticket to the next stage
without a merge, and ends the watch with status `abandoned`. It is accepted
only while there is no open PR: when the PR is closed, or when no watch was
started, for example because the agent could not open a PR. While the PR is
open, the response says to merge or close it first, so a moved-on ticket never
leaves a PR that Agency has stopped watching. The transition is recorded with the
admin as actor. A transition request from the stage agent never moves the
ticket.

Poll failures are retried with exponential backoff, up to 15 minutes between
attempts. A failure of the whole request (for example bad credentials) applies
to every watch in the batch; a failure for one PR (for example it was deleted or
access was lost) applies to that watch only. After five consecutive failures
the watch's status is `failed` with the error, for example `PR #123: gh: HTTP
401: Bad credentials`. Polling continues, and the status recovers on the next
successful observation. Agency honors rate limits by waiting until the reset time.

## Ticket status

A new derived status, `awaiting_external`, covers waiting for something outside
Agency that is not an admin decision: CI, GitHub reviewers, or GitHub computing
mergeability. Without it, an idle stage agent would make the ticket show
`awaiting_input`.

| State | Status | Reason example |
| --- | --- | --- |
| Agent working on a round | `working` | `PR #123 round 3/20: the developer agent is handling 2 threads and 1 failed check` |
| Wake-up pending | `working` | `PR #123 round 3/20: waking the developer agent` |
| Round-0 reminder pending (no PR yet) | `working` | `Waking the developer agent to open the PR` |
| Stopped after the reminder, no PR | `awaiting_input` | `In pull-request stage, but no PR has been opened yet; the developer agent stopped after being reminded` |
| Checks running | `awaiting_external` | `PR #123: waiting for CI (4 of 7 checks finished)` |
| Behind its base (`requireUpToDate`), round not open yet | `awaiting_external` | `PR #123: waiting for the developer agent to update the branch with main` |
| Otherwise ready, comparison unknown (`requireUpToDate`) | `awaiting_external` | `PR #123: waiting for GitHub to compare the branch with main` |
| Waiting for a review | `awaiting_external` | `PR #123: waiting for review from alice` |
| Disputed thread awaiting a reply | `awaiting_external` | `PR #123: waiting for alice to answer T2` |
| Ready | `awaiting_gate` | `PR #123 is ready to merge` |
| Escalated | `awaiting_gate` | see Escalation |
| Closed | `awaiting_input` | `PR #123 was closed without merging` |
| Polling failing | `failed` | `PR #123: gh: HTTP 401: Bad credentials` |

The agent's own observed state (permissions, errors, missing session) takes
precedence while a round is in progress, as it does today.

## Data model

SQLite migration to the next `user_version`:

```sql
CREATE TABLE pull_requests (
  id TEXT PRIMARY KEY,
  ticket_id INTEGER NOT NULL,
  stage TEXT NOT NULL,
  stage_version TEXT NOT NULL,
  stage_agent TEXT NOT NULL,
  repository TEXT NOT NULL,           -- HOST/OWNER/NAME
  number INTEGER NOT NULL,
  url TEXT NOT NULL,
  agent_login TEXT NOT NULL,          -- PR author
  head_branch TEXT NOT NULL,
  base_branch TEXT NOT NULL,
  status TEXT NOT NULL,               -- watching | escalated | closed | merged | abandoned
  round INTEGER NOT NULL DEFAULT 0,
  extra_rounds INTEGER NOT NULL DEFAULT 0,  -- granted by admins on top of maxRounds
  round_open INTEGER NOT NULL DEFAULT 0,
  submitted_head TEXT NOT NULL,       -- head verified at the last submission
  observation TEXT NOT NULL DEFAULT '{}',  -- JSON: state, head, checks, mergeability, review decision
  observed_at TEXT,
  poll_failures INTEGER NOT NULL DEFAULT 0,
  poll_error TEXT NOT NULL DEFAULT '',
  escalation TEXT NOT NULL DEFAULT '',
  merge_commit TEXT,
  merged_at TEXT,
  merged_by TEXT,
  created_at TEXT NOT NULL,
  finished_at TEXT
);
CREATE UNIQUE INDEX pull_requests_active ON pull_requests(ticket_id)
  WHERE status IN ('watching', 'escalated', 'closed');

CREATE TABLE pull_request_rounds (
  pull_request_id TEXT NOT NULL,
  number INTEGER NOT NULL,
  start_head TEXT NOT NULL,
  remote_head TEXT NOT NULL,          -- for head_moved
  conditions TEXT NOT NULL,           -- JSON array
  items TEXT NOT NULL,                -- JSON array of item labels
  granted_by TEXT NOT NULL DEFAULT '',
  message TEXT NOT NULL DEFAULT '',   -- admin resume message or agent escalation
  opened_at TEXT NOT NULL,
  submitted_at TEXT,
  submitted_head TEXT,
  PRIMARY KEY (pull_request_id, number)
);

CREATE TABLE pull_request_items (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  pull_request_id TEXT NOT NULL,
  kind TEXT NOT NULL,                 -- thread | comment | check
  label TEXT NOT NULL,                -- T1, C1, K1
  external_id TEXT NOT NULL,          -- thread node ID, comment node ID, or check name + head
  reply_to TEXT NOT NULL DEFAULT '',  -- REST comment ID used to reply to a thread
  url TEXT NOT NULL,
  author TEXT NOT NULL DEFAULT '',
  path TEXT NOT NULL DEFAULT '',
  line INTEGER,
  excerpt TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT '',    -- workflow run of a failed check
  status TEXT NOT NULL,               -- open | answered | rerun | resolved
  last_external_at TEXT NOT NULL,
  last_agent_at TEXT,
  UNIQUE (pull_request_id, label),
  UNIQUE (pull_request_id, kind, external_id)
);

ALTER TABLE agent_handoffs ADD COLUMN pull_request_id TEXT NOT NULL DEFAULT '';
  -- purpose gains: pull_request | pull_request_merged
```

The round limit is `maxRounds` from the applied configuration plus
`extra_rounds`, so a configuration change applies to existing watches.

Replies live on GitHub; Agency stores only what it needs to decide whether an item
is answered. Deleting a ticket deletes its watches, rounds and items. Neither
deleting nor archiving touches the PR on GitHub. Archiving ends the watch with
status `abandoned`.

## API

Update `openapi/openapi.yaml` first and run `mise run generate`.

Project and stage changes:

- `ProjectSpec.repository`, required.
- `Paseo.projectKey` becomes optional, and `agentRuntime.paseo` becomes
  optional.
- Stage schema gains `pullRequest` with `maxRounds`.

Ticket and transition changes:

- `Ticket.pull_request`: summary of the active or latest watch: number, URL,
  agent login, status, round and round limit, check counts, conditions, the
  current round's items, ready flag, merge commit and any merge warning.
- `Ticket.status` gains `awaiting_external`.
- `VerificationResult.status` gains `waiting_for_pull_request`, and
  `VerificationResult.pull_request` holds the summary.

New operations:

| Operation | Method and path |
| --- | --- |
| `listPullRequests` | `GET /api/v1/tickets/{id}/pull-requests` |
| `getPullRequest` | `GET /api/v1/tickets/{id}/pull-requests/{pr}` (watch, observation, rounds, items) |
| `escalatePullRequest` | `POST /api/v1/tickets/{id}/pull-requests/{pr}/escalate` |
| `resumePullRequest` | `POST /api/v1/tickets/{id}/pull-requests/{pr}/resume` |

`{pr}` is the watch ID; the CLI resolves the active one. Starting the watch and
submitting rounds use `transitionTicket`.

## Authorization

No new scope. Agents' existing scopes cover everything, so running sessions do
not need to be dispatched again.

| Operation | Project agent | Admin |
| --- | --- | --- |
| `listPullRequests`, `getPullRequest` | `ticket:read` | `tickets:read` |
| `transitionTicket` (start watch, submit round) | `ticket:transition`, stage agent | `tickets:manage` |
| `escalatePullRequest` | `ticket:transition`, stage agent, round open | denied |
| `resumePullRequest` | denied | `guards:approve` |
| `transitionTicket` (move on without a merge) | denied | `tickets:manage`, no open PR |

Agency does not control what the bot can do on GitHub. Repository rules do; see
Preventing the agent from merging.

## CLI

Stage agent:

```sh
agency ticket transition 42               # start the watch, or end the round
agency ticket show 42                     # includes the PR section and the current round
agency ticket pr escalate 42 -m MESSAGE   # stop and ask an admin for help
```

Admin:

```sh
agency ticket pr resume 42 [--rounds N] [-m MESSAGE]   # continue after escalation, or start over after a closed PR
agency ticket transition 42                            # move on without a merge; only with no open PR
```

The `agency ticket pr` commands support `-o json`.

There is no command to show the PR. The agent reads the PR itself with `gh`.
What Agency adds is its own view: which items and conditions belong to the current
round and what blocks readiness. That goes into `agency ticket show`, which agents
already run at the start of every handoff. It gains a `pull_request` section in
all output formats: PR URL, status, agent login, round and round limit, check
summary, conditions, and the round's items with label, kind, URL and status.
While no round is open, it returns `next_action: yield`. Admins and the board
use `getPullRequest` for the full history.

`agency apply` reports the new `spec.repository` requirement for projects that
lack it. Regenerate `docs/cli.md` with `mise run docs:generate`.

## Agent instructions

Agency adds PR guidance to the stage prompt and the handoff messages, as it does
for reviews:

- On entering the stage: push the branch and open the PR yourself with `gh pr
  create --base BASE`, following the stage prompt for the title, body,
  reviewers and labels. Then run `agency ticket transition` and end the turn.
- On each wake-up: run `agency ticket show` to see the round, then read the
  threads and comments in full with `gh`. Handle conditions first: pull if
  someone else pushed; otherwise merge the base into your branch. Then fix
  failed checks, using `gh run view --log-failed`. Re-run a check only if its
  failure is unrelated to the change, and say why in a PR comment. Then answer
  every item in its thread: either fix it and reply with "Fixed in COMMIT" and
  what changed, or explain why no change is made. Disagree when a suggestion is
  wrong, out of scope or conflicts with the design, and say what would change
  your mind. Never answer only to please the reviewer. Commit and push, then
  run `agency ticket transition` and end the turn.
- Never merge, close or re-target the PR, never resolve other people's threads,
  never change the PR's reviewers after opening it, and never rebase or
  force-push.
- Use `agency ticket pr escalate` when you cannot make progress: a failure not
  caused by this change, a request that contradicts the ticket, or a decision
  only a human can make.
- Use only the GitHub account configured in your environment, and never log in
  to `gh` with another account.
- Never poll GitHub while waiting. Agency wakes you.
- After a "PR merged" notification, stop.

## Board

- Cards in a PR stage show the PR number with a link, the check summary
  (`CI 5/7`, red when a check failed), open items (`2 threads`), and `Ready to
  merge` when ready.
- The ticket details show the PR status, the checks with links, the conditions,
  the items with links to their GitHub threads, the rounds, and any merge
  warning.
- Admin actions: **Resume** (with rounds and message), and for a closed PR,
  **Move on** (the admin transition).
- `awaiting_external` gets its own style: it does not need attention, unlike
  `awaiting_gate` and `awaiting_input`.

## Implementation plan

1. Update `openapi/openapi.yaml` with `spec.repository`, the optional Paseo
   project key, the stage block, statuses, ticket and verification fields, PR
   schemas and operations. Run `mise run generate`.
2. Extend `internal/workflow`: `spec.repository`, project key inference,
   `PullRequest` configuration and validation. Update the examples, test data,
   integration fixtures and the counter demo.
3. Add `internal/github` with the `PullRequestHost` interface and its `gh`
   implementation: find the open PR for a branch, and the batched observation
   query with pagination. Run `gh` with a controlled environment and timeout,
   as `paseoCommand` does.
4. Extend the Git snapshot with the current branch, and derive the base branch
   from the stored dispatch base.
5. Add the migration and implement the watch store: starting the watch,
   observation diffing into items and conditions, rounds, submission rules,
   readiness, escalation, and the merge transition.
6. Add `RunPullRequests` next to `RunHandoffs` in `agency serve`. It polls all
   active watches each interval, applies each observation in its own
   transaction, and queues wake-ups.
7. Integrate the PR stage into `transitionAs` (start and submit), `addGuidance`
   and the handoff message templates, `deriveStatus` (`awaiting_external`), and
   archive and delete.
8. Add the authorization mapping and the handlers.
9. Add the CLI commands and regenerate `docs/cli.md`.
10. Add the board views and admin actions.
11. Add `examples/agency-workflow-pull-request.yaml` and extend `mise run dev:seed`.
12. Tests:
    - Unit, with a fake `PullRequestHost`: configuration, project key
      inference and validation; base branch derivation; observation diffing
      (new thread comments, the agent login, bot conversation comments and bot
      review threads, resolved and outdated threads, failed and re-run checks,
      conflicts, behind, head moved); batching and pagination; round opening
      with pending handoffs and the round limit; submission rules and their
      messages; readiness; merge idempotence and races with running
      transitions; escalation, resume, close, reopen, resume after
      close, and admin transitions with and without an open PR; poll failures
      for a batch and for one PR, and backoff.
    - Integration: as in the review specs, the test acts as the agent. It
      mints the agent's token, runs the real CLI, and changes the worktree
      with Git. A fake `gh` executable on the Agency server's `PATH` answers the
      observation queries from a state file that the test edits to open PRs,
      add comments and threads, set check results, close and merge. A bare
      repository serves as `origin` for the worker workspace, so pushes and
      head checks are real. Cover a full loop on Paseo's mock provider (open,
      failed CI, fix, review thread, dispute, approval, merge, next stage), a
      conflict, someone else pushing, a closed PR followed by resume or an
      admin transition, escalation and resume, the round limit, and a server
      restart during a round.

## Possible extensions

- Agency performs the GitHub actions (opening the PR, posting replies, re-runs)
  through `agency ticket pr` commands. Agency could then verify "fixed" replies
  against commits, and agents would need no GitHub credentials.
- Merging from Agency: a **Merge** action on the board for admins, and later
  automatic merge of ready PRs.
- Webhooks instead of, or in addition to, polling, when Agency has a public URL.
- Settings that were left out of the first increment: checks that never block,
  only checks that branch protection marks as required, a quiet period before
  waking the agent, a limit on agent replies per thread, ignored authors, and
  rebasing instead of merging the base.
- A GitHub App instead of a bot account, with short-lived installation tokens.
- An Agency agent reviewer that reviews the PR on GitHub.
- GitLab and other hosts behind the `PullRequestHost` interface.
- Archive the Paseo workspace automatically after the merge.

## Implementation notes

Differences between this design and the first implementation:

- `pull_requests` has extra columns: `next_poll_at` (backoff and rate-limit
  delay), `no_check_polls` (the extra poll before treating a head without checks
  as green), `warning` (for example a merge by the agent login), and
  `resume_message` and `resume_by` (the admin's message for the next round).
- The watch's `failed` state is derived from five consecutive poll failures and
  reported in the API and the ticket status; it is not stored, so the
  active-watch index still applies.
- A watch belongs to the current visit to the stage, checked against
  `ticket_transitions`, not against the ticket's `updated_at`. Claims and
  similar changes update `updated_at` and would otherwise orphan the watch.
  `stage_version` is still stored.
- `VerificationResult.actor` records who moved the ticket: `agency/pull-request`
  after a merge, or the admin who moved it on without a merge.
- Whether a thread is answered is decided by the order of its comments, not
  only by timestamps, because GitHub timestamps have one-second resolution.
- The workflow run IDs of failed checks are fixed for the duration of a round,
  so a re-run that fails again still counts as the round's re-run.
- A PR that meets the readiness rules but has an unresolved thread waiting for
  the reviewer's answer shows `awaiting_external` ("waiting for alice to answer
  T1"), not `awaiting_gate`. The `ready` flag follows the readiness rules.
- `agentRuntime.paseo` is filled in by normalization, so `agency project show`
  returns the inferred project key.
- Starting a watch also finds a PR that is already merged with the same head;
  the next poll then moves the ticket on.
- The `dev:seed` sample PR project stops before the PR stage, because mock
  agents cannot open real PRs.
- The `gh` implementation is tested against a fake `gh` and unit fakes only.
- `pullRequest.requireUpToDate` adds an optional comparison to the observation
  and previous-stage checks to round submission; see
  [pull-request-up-to-date-design.md](pull-request-up-to-date-design.md).

