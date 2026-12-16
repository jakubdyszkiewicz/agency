---
title: Agent review
weight: 2
---

A separate reviewer agent reads a stage's committed work and records findings. The stage's own agent must fix or dispute every blocking finding before the ticket can advance. Use it where a second opinion is cheaper than a defect, for example on designs and risky implementations.

## How it works

The **stage agent** is the stage's `agent`, the **reviewer** is the agent in `review.reviewers`, and an **admin** holds `guards:approve`. The ticket stays in its stage for the whole review.

1. The stage agent commits and transitions. After the [stage checks](/features/stage-checks.md) pass, Agency verifies Git (no uncommitted changes, the current `HEAD`, the merge base with the dispatch base), opens round 1 and hands the ticket to the reviewer's session. The response is HTTP `422`, `waiting_for_review`, `next_action: yield`.
2. The reviewer reviews the whole branch (`BASE..HEAD`) without changing the shared worktree, adds findings and submits.
3. Agency derives the verdict: `approved` when no blocking finding is open, `changes_requested` otherwise, or `escalated` on the last round.
4. On `changes_requested` the stage agent commits a fix or disputes each open blocking finding with a reason, and transitions again for the next round. Later rounds review only `previous..HEAD`, and the reviewer may raise new findings only on files changed in that round. History must not be rewritten: `fixed` needs a new commit.
5. On `approved` Agency wakes the stage agent, which transitions again. The approval is bound to the approved commit; a later commit opens a new round.

**Suggestions** never block, but every one must be decided before the stage advances: applied (after committing it) or declined with a reason. Agency lists the undecided ones in the handoff and the transition error. Declining costs nothing; applying after approval needs a commit, so it opens another round.

**Escalation.** When the rounds are used up with open disagreement, an admin decides each escalated finding: *uphold* gives the stage agent one more round in which it must fix it; *dismiss* lets it pass, and dismissing all approves the review.

**Permissions.** Agency derives the role on every request from the token's agent name and the applied workflow. Only the reviewer adds findings, submits, resolves or reopens; only the stage agent answers fixed or disputed. Admins cannot add findings.

A review belongs to one stage visit and workflow version: applying a different workflow or archiving the ticket cancels it. Past reviews stay readable.

## Configure

```yaml
stages:
  - name: design
    agent: developer
    prompt: Write the design, commit it, then request a transition.
    verification:
      execution: worker-workspace
      review:
        maxRounds: 3
        reviewers:
          - name: design-review
            agent: design-reviewer
            prompt: Check the design is complete and testable.
```

`maxRounds` defaults to 3 (at most 10). The reviewer must be a different agent from the stage's. Review runs after checks and before human gates. See the [Project YAML reference](/reference/project-yaml.md#agent-review) and the [review example](/examples/agency-workflow-review.yaml).

## Use

| Who | Command | Purpose |
| --- | --- | --- |
| Reviewer | `agency ticket review show ID` | The diff, round and findings. |
| Reviewer | `agency ticket review finding add ID …` | Record a finding. |
| Reviewer | `agency ticket review submit ID` | Submit the verdict. |
| Stage agent | `agency ticket review reply ID F1 --fixed` | Answer a finding (`--disputed`, `--applied`, `--declined` for the other outcomes). |
| Stage agent | `agency ticket transition ID` | Start the next round. |
| Admin | `agency ticket review decide ID F1 --uphold` | Decide an escalated finding (or `--dismiss`). |

The reviewer resolves or reopens findings with `review reply`. Severities, edits, round selection and every flag are in the [CLI reference](/reference/cli.md). Reviews are also served by `GET /api/v1/tickets/{id}/reviews` and shown in the [Agency UI](/features/agency-ui.md), with a `Review 2/3` badge.

## Limits

- One reviewer per stage, at most ten rounds.
- Reviews cover committed Git work only; uncommitted files are invisible to them.
- The reviewer is trusted not to modify the worktree; Agency rejects a submission when it is dirty or `HEAD` moved.
- Review of GitHub pull requests is separate; see [pull request babysitting](/features/pull-requests.md).
