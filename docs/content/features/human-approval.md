---
title: Human approval
weight: 3
---

A human gate stops a ticket at the end of a stage until a person accepts it. Use gates where a decision is not for an agent to make: approving a design, accepting a release. Evidence such as reports, screenshots and QA videos can be attached to the ticket for the person to read.

## How it works

Gates run last, after the [stage checks](/features/stage-checks.md) and any [agent review](/features/agent-review.md) pass. A transition that reaches an unaccepted gate returns HTTP `422` with `waiting_for_human`, the pending gates with stable IDs, and tells the agent to end its turn. The ticket stays in its stage and shows `awaiting_gate`.

![Acceptance: the worker requests a transition, Agency exposes a gate, the operator accepts, Agency queues and delivers a wake-up, and the worker retries before the ticket advances.](/diagrams/acceptance.svg)

- **Accepting does not move the ticket.** Agency stores the decision and a wake-up record in one transaction, then wakes the worker, which retries the transition. A delivery failure does not lose the approval; accept again or use the UI's **Retry wake-up**.
- **Exact gates.** Each gate needs its own acceptance. Decisions are scoped to the stage visit, workflow, route and worker assignment, so a stale approval cannot approve a later visit.
- **While waiting** the agent must not approve its own gate, poll or change files: gates do not pin an immutable artifact.
- Repeated acceptance is idempotent. A message can arrive twice after a connection loss, so it carries the approval ID. A queued wake-up is cancelled when its stage or assignment becomes stale.
- Without an assigned agent, an operator transitions manually after accepting.

Acceptance needs an admin token with `guards:approve`. Holding it is the authority: Agency does not verify that a person made the decision.

## Configure

```yaml
stages:
  - name: design
    agent: developer
    prompt: Write the design and commit it.
    verification:
      gates:
        - name: human-acceptance
```

Up to 16 gates per stage. A stage with only gates needs no command execution or workspace. See the [Project YAML reference](/reference/project-yaml.md#human-gates) and the [human acceptance example](/examples/agency-workflow-human.yaml).

## Use

| Command | Purpose |
| --- | --- |
| `agency ticket accept ID` | Accept the single pending gate (add `--approval APPROVAL_ID` when there are several or to name one exactly). |
| `agency ticket attachment upload ID FILE` | Attach evidence: a report, screenshot, log or video. |
| `agency ticket attachment list ID` | List attachments; `download` and `delete` take an attachment ID. |

You can also accept in the [Agency UI](/features/agency-ui.md) (**Accept stage**). The API is `POST /api/v1/tickets/{id}/accept`. Flags are in the [CLI reference](/reference/cli.md).

## Attachments and QA videos

Attachments are stored in SQLite, up to 10 MiB each, with the stage and an optional commit as context. Keep designs, code and tests in the repository; attachments are evidence. They do not run or satisfy command checks. A stage can require them with an [attachment check](/features/stage-checks.md#configure).

A **QA video** is a short recording of a changed flow that the agent attaches with a Markdown file of the same base name holding the steps to repeat it by hand. The admin watches it in the [Agency UI](/features/agency-ui.md) before accepting the stage.

- **Record.** Drive the flow with Playwright's `recordVideo` from a script kept outside the repository: one flow, about 60 seconds, 1280×720, on a free port, waiting for the app first. Save it with `page.video().saveAs("qa-flow.webm")` and write `qa-flow.md`. A minute is a few MB; a larger file needs a shorter flow or a smaller viewport. For a CLI flow, attach a Markdown transcript and require `text/markdown`.
- **Upload** both files in the stage that asks for them.
- **Server.** Agency accepts `video/webm` and `video/mp4` after checking the content matches (`400` otherwise) and serves them inline with a media-only content security policy; other files download only. Downloads honour a single `Range` request.
- **Play.** The UI plays them inline with a seekable timeline and the steps under "How to test". WebM plays in Chromium and Firefox, MP4 where H.264 is available, and the native Paseo phone app cannot play videos.
- **In a workflow**, a QA stage with its own prompt sits between implement and the human decision, with a `kind: attachment` check and a `human` gate. Fixes made there are not covered by the earlier stage's checks. See the [QA video example](/examples/agency-workflow-qa.yaml).

To record the Agency UI itself, see `plugins/paseo-agency-ui/e2e/README.md` in the repository.

## Limits

- Gates have no approver identity, roles or quorum beyond holding the scope.
- A gate pins no artifact; changes made while waiting are not detected.
- Acceptance never merges a pull request or resumes an escalated one; see [pull request babysitting](/features/pull-requests.md).
