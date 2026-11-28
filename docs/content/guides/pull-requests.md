---
title: Pull request stages
weight: 3
---

A pull request stage keeps an agent responsible for a GitHub PR until a human merges it. Agency watches GitHub with read-only access and wakes the agent only when there is actionable work. The ticket stays in that stage during CI, review, fixes, and escalation.

![PR lifecycle: agent opens the PR, Agency watches GitHub, actionable feedback wakes the agent for another round, escalation requires an admin, and a human merge advances the ticket.](/diagrams/pull-request.svg)

## Configure the project

Start from the [complete PR workflow example](/examples/agency-workflow-pull-request.yaml). Set `spec.repository` to your repository and adapt the agent and test commands. A minimal complete project is:

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: my-project
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
  agents:
    - name: developer
      provider:
        kind: codex
        codex: {}
      prompt: |
        Follow AGENTS.md. End your turn when Agency returns next_action: yield.
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
          prompt: Implement and test the change, then commit it.
        - name: pull-request
          agent: developer
          prompt: Open a PR using the repository template and address review feedback.
          pullRequest:
            maxRounds: 20
```

The Paseo project key defaults to `remote:github.com/example/project`. Override `agentRuntime.paseo.projectKey` only if your registered project uses a different key.

Each workflow may contain one PR stage. It requires an agent, a Paseo runtime, and a `github.com` repository. It cannot combine `pullRequest` with nonempty `verification`; put command checks, Agency agent review, and human gates on an earlier stage. `maxRounds` defaults to 20 and accepts 1–100; it limits how often Agency wakes the agent before asking an admin. See [Project YAML](/reference/project-yaml.md) for validation details.

The agent controls draft status, requested reviewers, and labels using `gh`; describe those choices in its prompt. The PR targets the branch used by `ticket dispatch --base` (default `main`). Branch forms such as `origin/main` normalize to `main`. When dispatched from a tag or commit, Agency accepts any PR base and asks the agent to use the repository's default branch.

## Configure two sets of credentials

The Agency server needs `gh` on PATH and `AGENCY_SERVER_GITHUB_TOKEN` or `AGENCY_SERVER_GITHUB_TOKEN_FILE` with read-only access to the relevant repositories. For a fine-grained token, grant these repository permissions:

| Permission | Access |
| --- | --- |
| Metadata | Read |
| Pull requests | Read |
| Issues | Read |
| Checks | Read |
| Commit statuses | Read |
| Actions | Read |
| Contents | Read |

The server uses that token for its own `gh` observations, independently of a saved host login. For a persistent local service, set it in `~/.config/agency/server.env` and restart Agency. A successful apply does not test GitHub access; missing credentials or `gh` block the first watch with an error.

The agent needs its own bot credentials and `gh`/`git` in its runtime environment. Its account needs permission to push branches, open PRs, reply to feedback, and rerun workflows. Configure the repository's rules to require approval and prevent the bot from merging or bypassing base-branch protection. Agency does not configure the agent's GitHub credentials. It never posts, pushes, or merges on GitHub.

## Open a PR and submit rounds

After dispatch, the agent implements the task and enters the PR stage. It pushes its branch and opens the PR with `gh`, then runs:

```sh
agency ticket transition 42
```

Replace `42` with the ticket's ID. Agency discovers the PR for the ticket branch, checks the head and base, and records a durable watch. Once told to yield, the agent ends its turn.

Agency polls on `AGENCY_SERVER_GITHUB_POLL_INTERVAL` (default `60s`, at most `15m`; every poll spends GitHub rate limit), processing watches in batches of up to 20. It wakes the agent for failed checks, unanswered review threads/comments, conflicts, a branch behind its base, or a push by someone else. Between rounds, an idle agent is expected.

A branch counts as behind when GitHub reports `mergeStateStatus: BEHIND` (branch protection requires up-to-date branches) or, with [`requireUpToDate`](#keep-the-branch-up-to-date), when Agency's own comparison shows the PR head lacks commits of its base branch. Both give the same `behind` condition and one wake-up.

On wake-up, the agent first reacts with 👀 to every listed comment and review thread, using ready-made `gh` commands in the wake-up message, so the reviewer can see the comment was picked up (failed checks and conditions get no reaction; a failed reaction never blocks the round, and the agent mentions it in its reply). Agency's own GitHub access stays read-only. The agent then reads `agency ticket show 42` for the current round's items and conditions. Item labels identify review threads (`T1`), conversation comments or review bodies (`C1`), and failed checks (`K1`). It handles them with `gh` and `git`, then calls `ticket transition` again to submit the round. Agency checks that the worktree is clean, the head is pushed, history was not rewritten, and every item has an answer or a new commit.

Merge the base branch into the ticket branch when needed. Do not rebase or force-push. Review threads count regardless of author; conversation comments and review bodies from GitHub App `Bot` authors are ignored. GitHub review activity is separate from Agency's configured agent-review verification.

## Keep the branch up to date

GitHub reports a branch as `BEHIND` only when branch protection or a ruleset requires branches to be up to date before merging. Private repositories of personal GitHub Free accounts cannot enforce either. There, a PR that is behind its base but merges cleanly shows as ready, and with several tickets in flight and no CI it can be merged after being verified only against an older base. Set `requireUpToDate` to make Agency enforce it itself:

```yaml
pullRequest:
  maxRounds: 40
  requireUpToDate: true
```

With the setting on (default `false`, which changes nothing):

- **Detection.** Every poll also asks GitHub, in the same GraphQL request and with the same read-only token, to compare the base branch with the PR's head branch. It does not rely on `mergeStateStatus`, so it works with and without branch protection. Where GitHub also reports `BEHIND`, the agent is still woken once.
- **Readiness.** A PR is ready only when that comparison is known, belongs to the PR's current head, and shows the branch contains the base. A behind PR never shows "ready to merge". If GitHub has not compared the branch yet, the ticket is `awaiting_external` with `PR #7: waiting for GitHub to compare the branch with main`; the next poll normally resolves it.
- **Wake-up.** The agent is woken with the `behind` condition only once the PR is otherwise ready (checks green, reviews done, no open items, not a draft), or folded into a round that opens anyway (a failed check, a thread, a conflict). A PR that still waits for CI or reviewers is not woken just because the base moved, so a busy base branch does not wake every agent on every merge. The ticket shows `PR #7 round 2/20: the developer agent is updating the branch with main`, or `PR #7: waiting for the developer agent to update the branch with main` while the round cannot open yet.
- **Update and checks.** The agent merges the base into its branch (never rebases or force-pushes), runs the checks the wake-up names, and pushes. When it submits the round, Agency confirms on GitHub that the pushed head contains the base. A new commit that does not merge the base is rejected. Agency then runs the command checks of the stage before the PR stage (for `implement → pull-request`, the `implement` stage's checks) in the worker workspace, on the merged result, and closes the round only when they pass. A failing check keeps the round open and names the check. Agent review and human gates of that stage are not repeated. If the previous stage has no command checks, up to date only means the branch contains the base. Rounds for review threads, comments, failed CI or someone else's push run no checks. Because the checks can take minutes, a submission that runs them continues even if the agent's shell tool gives up: run `agency ticket transition` again to wait for the same attempt.
- **Rounds.** An update round counts against `maxRounds` like any other, and a round that opens anyway carries the update at no extra cost. A PR uses one round per base move that happens while it is otherwise ready, plus its CI and review rounds. With several PRs ready at once, each merge makes the others behind again. Projects where the base moves often while PRs wait for a human should raise `maxRounds` (up to 100); an admin can grant more with `agency ticket pr resume --rounds N`.

`agency ticket show` prints the base's state (`Base main at e2b3e2a: the branch is 3 commits behind; Agency wakes the agent to merge it once the PR is otherwise ready.`).

## Read status and merge

| Ticket status | PR meaning |
| --- | --- |
| `working` | Agent handles a round or a wake-up is pending. |
| `awaiting_external` | Waiting on CI, reviewers, a thread response, GitHub mergeability or comparison, or the agent to update a branch that is behind its base. |
| `awaiting_gate` | PR is ready for human merge, or the watch is escalated. |
| `awaiting_input` | PR closed without merging. |
| `failed` | Repeated observation failures, or a runtime/delivery failure. |

When the PR is ready, a human merges it on GitHub. Agency observes the merge and moves the ticket to its next stage, or to `done` if this was the last stage. When the merge finishes the ticket and [`spec.retro.enabled`](/reference/project-yaml.md#retros) is set, the stage agent gets one message that carries both the merge notice and the retro request, instead of the "stop working" notification followed by a second message. A green check or an approval alone does not move the ticket. `ticket accept` is for Agency human gates; it does not merge PRs or resume an escalated watch.

The board and `ticket show` expose PR state, round budget, checks, feedback, readiness, and observation errors. The [API reference](/reference/api.md) includes list/detail, escalation, and resume endpoints for watches.

## Escalate and resume

A stage agent that cannot make progress stops and asks an admin:

```sh
agency ticket pr escalate 42 -m "CI also fails on the base branch; needs investigation."
```

The agent ends its turn. Exhausting the round budget also escalates. An admin investigates and resumes with a token carrying `guards:approve`:

```sh
agency ticket pr resume 42 --rounds 3 -m "The CI outage is resolved; retry the failing checks."
```

`--rounds` grants extra rounds. When omitted after the budget is exhausted, it grants one. Resuming a watch polls it again and opens a round when there is work; it does not merge the PR. See the generated [CLI reference](/reference/cli.md) for flags and output formats.

## Closed PRs and recovery

A PR closed without merging stops agent wake-ups and leaves the ticket `awaiting_input`. An operator can:

- Reopen the PR on GitHub and let Agency observe it.
- Run `agency ticket pr resume 42 -m "Use a different approach and open a new PR."` to end the closed watch and wake the stage agent to start over with fresh rounds.
- Archive the ticket to stop work.
- Run `agency ticket transition 42` as an admin to advance without a merge, only when no PR is open.

Archiving ends the watch without modifying the GitHub PR. Observation failures retry with exponential backoff; after five consecutive failures the ticket reports `failed` until polling recovers. Fix the observer's token or connectivity rather than opening duplicate PRs. Watches survive server restarts.
