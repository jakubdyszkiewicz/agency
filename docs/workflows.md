# Workflow guide

## Create and inspect work

Apply your [Project YAML](project-yaml.md), then create a workflow ticket:

```sh
awf apply -f examples/awf-workflow.yaml
awf ticket create --project example-project --workflow feature \
  --title "Add dark mode" --description "Support the system color preference."
awf ticket show 1
awf ticket instructions 1
```

Use the ID returned by creation throughout this guide. `instructions` prints guidance without launching an agent. Every data command supports `-o json`; the default is Markdown with YAML frontmatter. Flags can appear before or after positional arguments.

## List and refine backlog tickets

```sh
awf ticket list --project example-project --status backlog
awf ticket edit 1 --title "Follow the system color preference" --description-file task.md
```

Edits are limited to unclaimed backlog tickets, before dispatch starts. For a linked worker, send a message instead of rewriting the task it already read. An optional [project lead](project-leads.md) can groom, create, edit, and dispatch tickets in its own project.

## Dispatch

Set `spec.repository` before applying; AWF infers the Paseo project key unless explicitly overridden, then launch:

```sh
awf ticket dispatch 1 --base main
```

Dispatch requires an unclaimed backlog ticket. It creates the workspace and agent association but leaves the stage in backlog; the worker enters the first stage. It returns a receipt identifying the runtime, workspace, branch, and agent, without waiting for completion.

Launch settings default to the first stage's named agent. Optional overrides include `--agent-runtime`, `--paseo-provider`, `--paseo-model`, `--paseo-thinking`, and `--paseo-mode`. The base branch defaults to `main`. There is no workspace selector or `--wait` option.

Preparation failures release the reservation. An unconfirmed launch retains it and reports the dispatch/workspace to inspect. Inspect Paseo before retrying; repeated blind dispatch can create ambiguity. Recovery of unconfirmed dispatches is manual.

## Advance stages

```sh
awf ticket transition 1
```

The next stage comes from the ordered YAML stage list. For a regular stage, AWF runs the outgoing stage's checks, review, and gates. For a PR stage, transition starts the watch or submits the current round; observing a merge advances the ticket. See [Pull request stages](pull-requests.md). Read the response for instructions, verification output, and `next_action`. An agent receiving `next_action: yield` must finish its turn so the destination agent can take over.

When the destination has another named agent, AWF records a durable handoff, then launches or resumes that ticket's session in the same worktree. The current assignment protects against stale-session transitions. A failed handoff can be retried by an operator with the same transition command; this retries delivery without repeating stage checks.

## Check failures

Commands run in the assigned worker workspace through Paseo. A nonzero exit or timeout blocks advancement. Inspect results in `ticket show`, the board, or `GET /api/v1/tickets/{id}/verifications`. Fix the problem, then retry the transition. The verification endpoint retains all attempts, oldest first.

## Agent review

For a configured review, commit the stage's work before requesting advancement. AWF checks the Git snapshot. The ticket remains in its current stage throughout review.

The reviewer records findings and submits a verdict using its own session credential:

```sh
awf ticket review finding add 1 --severity blocking --title "Handle empty input" \
  --file src/parser.go --line 42 -m "Empty input reaches an unchecked index."
awf ticket review submit 1 -m "One issue requires a fix."
```

The stage agent reads and responds to findings, commits fixes, and submits another round:

```sh
awf ticket review show 1
awf ticket review reply 1 F1 --fixed -m "Added validation and a regression test."
awf ticket review submit 1 -m "Fix committed; ready for another review."
```

A reviewer resolves or reopens findings with `review reply --resolve` or `--reopen`. The stage agent may use `--dispute` to explain disagreement. Once the round limit is exhausted, an admin decides escalated findings:

```sh
awf ticket review decide 1 F1 --uphold -m "This must be fixed."
# Or --dismiss when the finding should not block advancement.
```

See the [CLI reference](cli.md) for severity values, finding edits/deletion, round selection, and all review flags.

## Human acceptance

A transition that passes earlier verification exposes pending `human_gates`. Accept on the board or use:

```sh
awf ticket accept 1
awf ticket accept 1 --approval APPROVAL_ID -o json
```

Omit the ID only when the CLI can resolve a single pending gate. Exact IDs protect against approving a later stage visit. Each gate requires its own acceptance. Acceptance leaves the stage unchanged and queues a wake-up; the agent confirms its current assignment and retries the transition. Without an assigned agent, an operator transitions manually.

Repeated acceptance is idempotent. Wake-up failures keep the decision and expose the delivery error; repeat acceptance or use the board's **Retry wake-up** action. Workers must leave files unchanged while awaiting acceptance: human gates do not pin an immutable artifact.

## Attach evidence

```sh
awf ticket attachment upload 1 report.txt --commit COMMIT_SHA
awf ticket attachment list 1
awf ticket attachment download 1 ATTACHMENT_ID --file report-copy.txt
awf ticket attachment delete 1 ATTACHMENT_ID
```

Each upload is limited to 10 MiB. Evidence does not run checks or satisfy them by itself.

## Questions and messages

A worker asks a blocking question with `awf ticket question ask ID -m "Question"` and ends its turn. The active lead answers or escalates to the admin; without a lead, it goes straight to the admin. Read the queue with `awf ticket question list`, then answer with `awf ticket question answer ID Q1 -m "Answer"`.

Use `awf ticket message send ID -m "Guidance"` for nonblocking communication and `awf ticket message list ID` for the recorded conversation. Lead/admin messages queue behind the worker's turn unless sent with `--interrupt`. See [the collaboration guide](project-leads.md) for routing, permissions, and stale-question handling.

## Keep a pull request moving

Use a stage with `pullRequest` to open a PR and wait for human merge. AWF polls GitHub and wakes the agent for actionable feedback, while the idle ticket reports `awaiting_external` during CI and review. The [pull request guide](pull-requests.md) explains credentials, round submission, escalation, resume, and closed PRs.

## Archive and delete

```sh
awf ticket archive 1
awf ticket show 1
awf ticket delete 1
```

Archive preserves history, prevents transitions/dispatch/reassignment, cancels queued handoffs and wake-ups, and attempts to archive the linked Paseo workspace. That cleanup also stops unfinished agents. If Paseo is unavailable, the ticket stays archived; repeat archive to retry cleanup. There is no automatic cleanup retry or restore operation.

Archive may return `409` while dispatch, checks, or handoff delivery is in flight. Retry when that operation finishes. Delete permanently removes ticket data, history, and attachments. The board offers Delete only for archived tickets. To stop workers and clean up workspaces, archive before deleting.
