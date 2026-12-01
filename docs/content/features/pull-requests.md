---
title: Pull request babysitting
weight: 4
aliases:
  - /guides/pull-requests/
---

A pull request stage keeps an agent responsible for a GitHub PR until a human merges it. Agency watches GitHub read-only and wakes the agent only when there is something to do: failing CI, unanswered review comments, conflicts, or a branch that fell behind. Use it as the last stage of a workflow.

## How it works

![PR lifecycle: the agent opens the PR, Agency watches GitHub, actionable feedback wakes the agent for another round, escalation needs an admin, and a human merge advances the ticket.](/diagrams/pull-request.svg)

1. The agent pushes its branch, opens the PR with `gh` and transitions. Agency finds the PR for the ticket branch, checks head and base and records a durable watch. The agent yields.
2. Agency polls GitHub (`AGENCY_SERVER_GITHUB_POLL_INTERVAL`, default `60s`, at most `15m`; every poll spends rate limit). It opens a **round** for failed checks (`K1`), unanswered review threads (`T1`), conversation comments or review bodies (`C1`), conflicts, a branch behind its base, or a push by someone else.
3. The woken agent first reacts with 👀 to every listed comment and review thread, using ready-made `gh` commands in the wake-up message, so reviewers see it was picked up (failed checks and conditions get none; a failed reaction never blocks the round). It then reads `ticket show`, handles the items with `gh` and `git`, and transitions to submit the round. Agency checks the worktree is clean, the head pushed, history not rewritten, and every item answered or fixed. Merge the base into the branch; never rebase or force-push.
4. A human merges on GitHub. Agency observes it and moves the ticket on, to `done` if this was the last stage. A green check or approval alone does not.

Agency never posts, pushes or merges. The agent uses its own bot credentials; Agency uses a separate read-only token. Review threads count regardless of author; comments and review bodies from GitHub App `Bot` authors are ignored.

| Ticket status | PR meaning |
| --- | --- |
| `working` | The agent handles a round, or a wake-up is pending. |
| `awaiting_external` | Waiting on CI, reviewers, GitHub mergeability or comparison, or an update of a behind branch. |
| `awaiting_gate` | Ready for a human merge, or the watch is escalated. |
| `awaiting_input` | PR closed without merging. |
| `failed` | Repeated observation failures or a delivery failure. |

**Up to date.** GitHub reports `BEHIND` only when branch protection requires it, which personal private repositories cannot enforce. With `requireUpToDate`, Agency compares the base with the PR head on every poll. A PR counts as ready only when the branch contains the base. Once it is otherwise ready (checks green, reviews done, not a draft) the agent is woken to merge the base, and Agency confirms the pushed head contains it and re-runs the previous stage's [checks](/features/stage-checks.md) before closing the round. A busy base does not wake agents whose PR still waits for CI.

**Escalation and rounds.** An agent that cannot progress escalates; exhausting `maxRounds` escalates too. An admin investigates and resumes. Observation failures retry with exponential backoff, and after five in a row the ticket shows `failed` until polling recovers. Watches survive restarts.

## Configure

```yaml
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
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
            requireUpToDate: true   # optional
```

`maxRounds` defaults to 20 (1–100). The PR targets the branch given to `ticket dispatch --base`. Fields are in the [Project YAML reference](/reference/project-yaml.md#pull-request-stages); a complete [example](/examples/agency-workflow-pull-request.yaml) is available.

**Credentials.** The Agency server needs `gh` on its PATH (the Docker image has it) and `AGENCY_SERVER_GITHUB_TOKEN` or `AGENCY_SERVER_GITHUB_TOKEN_FILE`: a read-only token with Metadata, Pull requests, Issues, Checks, Commit statuses, Actions and Contents read access. Applying does not test it; the first watch reports a missing token. The agent needs its own bot credential to push, open PRs, reply and rerun workflows. Configure branch protection so the bot cannot merge or bypass the base.

## Use

| Command | Purpose |
| --- | --- |
| `agency ticket transition ID` | Agent: start the watch, then submit each round. |
| `agency ticket pr escalate ID -m TEXT` | Agent: stop and ask an admin. |
| `agency ticket pr resume ID` | Admin (`guards:approve`): resume after escalation, optionally granting more rounds. |
| `agency ticket show ID` | Round budget, items, checks, readiness and the base's state. |

Resuming polls again and opens a round when there is work; it never merges. `ticket accept` is for [human gates](/features/human-approval.md) and does nothing here. Flags are in the [CLI reference](/reference/cli.md).

**A PR closed without merging** stops wake-ups and leaves the ticket `awaiting_input`. Reopen it on GitHub; or `agency ticket pr resume ID -m "…"` to end the closed watch and wake the agent to start over; or archive the ticket; or, as admin, transition when no PR is open. When the merge finishes the ticket and [retros](/features/retros.md) are enabled, the agent gets one message with both the merge notice and the retro request.

## Limits

- One PR stage per workflow; `github.com` repositories only; a Paseo runtime and an agent are required.
- A PR stage cannot carry `verification`. Put checks, review and gates on an earlier stage.
- Draft status, reviewers and labels are up to the agent's prompt.
- A raised `maxRounds` is the remedy when a busy base makes many update rounds (`requireUpToDate`), up to 100.
- GitHub review threads are distinct from [Agency's agent review](/features/agent-review.md).
