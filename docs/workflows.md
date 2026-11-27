# Workflow guide

## Create and inspect work

Apply your [Project YAML](project-yaml.md), then create a workflow ticket:

```sh
agency apply -f examples/agency-workflow.yaml
agency ticket create --project example-project --workflow feature \
  --title "Add dark mode" --description "Support the system color preference."
agency ticket show 1
agency ticket instructions 1
```

Use the ID returned by creation throughout this guide. `instructions` prints guidance without launching an agent. Every data command supports `-o json`; the default is Markdown with YAML frontmatter. Flags can appear before or after positional arguments.

## List and refine backlog tickets

```sh
agency ticket list --project example-project --status backlog
agency ticket edit 1 --title "Follow the system color preference" --description-file task.md
```

Edits are limited to unclaimed backlog tickets, before dispatch starts. For a linked worker, send a message instead of rewriting the task it already read. An optional [project lead](project-leads.md) can groom, create, edit, and dispatch tickets in its own project.

## Dispatch

Set `spec.repository` before applying; Agency infers the Paseo project key unless explicitly overridden, then launch:

```sh
agency ticket dispatch 1 --base main
```

Dispatch requires an unclaimed backlog ticket. It creates the workspace and agent association and moves the ticket from backlog into the workflow's first stage, so the worker starts in that stage with its instructions and its work is shown there (the ticket trace ends the `backlog` stage with `end=dispatched`). The move runs no checks, gates or review. An admin's `agency ticket transition` right after dispatch therefore leaves the first stage and runs its checks; an agent that still asks for the first stage gets that stage's instructions and nothing changes. It returns a receipt identifying the runtime, workspace, branch, and agent, without waiting for completion.

### Where the worktree starts

Nobody pulls in the project's main checkout, so its local `main` falls behind `origin/main`. Dispatch therefore runs `git fetch origin` in the project's repository on the Paseo host before it creates the worktree. The fetch only updates remote-tracking refs: it never checks out, resets, pulls or merges, so the checkout's working tree, index, HEAD and local branches stay as they are.

What `--base` branches from:

| `--base` | Worktree starts at |
| --- | --- |
| a branch that exists on `origin` (`main`) | the freshly fetched `origin/main`, even when local `main` is behind or ahead |
| an explicit remote ref (`origin/release`) | that ref, freshly fetched |
| a tag or a commit | that tag or commit, as before (a tag wins over a same-named branch) |
| a branch that exists only locally | the local branch, as before |

If `origin` cannot be fetched (network, authentication), dispatch does not fail: it branches from the local ref and reports a warning in the dispatch output and on the ticket's trace, because that ref may be behind the remote. A repository without an `origin` remote has nothing to fetch and no warning.

Agency stores the commit the worktree started from. Reviews compute the merge base against that commit, so a review diff holds only the ticket's own commits, not pull requests already merged on `origin/main` that local `main` lacks. The pull request still targets the branch name you gave (`main`; `origin/main` normalizes to `main`). The dispatch receipt and `-o json` output carry `base` (`requested`, `ref`, `commit`, `warning`). The trace shows the fetch (`paseo.git.fetch`) and the resolved base (`paseo.git.resolve_base`, with `agency.git.base.ref` and `agency.git.base.commit`). Worktrees that are already dispatched are not moved when the base advances later; the pull-request stage's up-to-date handling covers that.

Launch settings default to the first stage's named agent. Optional overrides include `--agent-runtime`, `--paseo-provider`, `--paseo-model`, `--paseo-thinking`, and `--paseo-mode`. The base branch defaults to `main`. There is no workspace selector or `--wait` option.

Once Agency has reserved a dispatch it finishes or fails it on its own: an interrupted `agency ticket dispatch` (Ctrl-C, a dropped connection) does not abort the launch, the claim or the delivery of instructions. Preparation failures release the reservation.

If the launch outcome cannot be confirmed (a Paseo error, or a server restart mid-dispatch), the dispatch stays reserved as _unconfirmed_ so that a retry cannot launch a duplicate agent, and `agency ticket dispatch` returns `409`. The ticket shows status `failed` with a reason that names the dispatch, instead of looking like an ordinary backlog ticket. Agency reconciles it with Paseo in the background, without a new command, by looking for active agents labelled with the dispatch ID:

- one agent: Agency assigns it to the ticket and delivers the instructions, as if the request had finished;
- none, after the launch budget (three minutes) has passed: nothing can still appear, so Agency abandons the dispatch, archives its workspace and releases the ticket for a new dispatch;
- several agents, or Paseo unreachable: the dispatch stays unconfirmed and Agency retries with backoff.

Reconciliation never launches an agent. To give up on an unconfirmed dispatch, archive the ticket: archiving abandons the dispatch and archives the agents and workspace it created. If Paseo is unavailable, repeat archive to retry that cleanup.

## Advance stages

```sh
agency ticket transition 1
```

The next stage comes from the ordered YAML stage list. For a regular stage, Agency runs the outgoing stage's checks, review, and gates. For a PR stage, transition starts the watch or submits the current round; observing a merge advances the ticket. See [Pull request stages](pull-requests.md). Before transitioning, `ticket show` lists what leaving the stage verifies. Read the response for instructions, verification output, and `next_action`. An agent receiving `next_action: yield` must finish its turn so the destination agent can take over.

A transition that runs checks blocks until they finish, which can take several minutes, often longer than an agent's shell tool waits. Agency's instructions to stage agents (`ticket show`, `ticket instructions`, handoff and review wake-up messages) therefore tell them to:

- run `agency ticket transition ID` as a single command, not chained with other commands, as a foreground command with a shell timeout long enough for the checks, and leave repository files alone while it runs;
- if the shell tool stops the CLI, run the same transition again: the verification keeps running on the server, and the repeated request from the same agent session waits for that attempt and returns its result;
- read the whole response of `agency ticket transition` and not truncate it (for example with `| head`), because it contains the next step and the next stage's instructions;
- treat `409 transition verification is already running` (a verification started by another request or session is still running) as a signal to wait a few minutes, then read the result under **Last transition verification** in `agency ticket show ID` and follow it. The 409 message says the same.

When the destination has another named agent, Agency records a durable handoff, then launches or resumes that ticket's session in the same worktree. The current assignment protects against stale-session transitions. A failed handoff can be retried by an operator with the same transition command; this retries delivery without repeating stage checks.

## Check failures

Commands run in the assigned worker workspace through Paseo. A nonzero exit or timeout blocks advancement. Fix the problem, then retry the transition.

`agency ticket show` summarizes the checks of the last verification attempt in one line, without their output:

```text
Checks: check passed 5.9s · test failed (exit 2) 3.4s · integration not run
```

A check's output is the terminal output, stdout and stderr combined. When it is longer than 32 KiB, or longer than the terminal's scrollback, Agency keeps the end, where failures appear, from a line start, and marks the output as truncated (`stdout_truncated`); the CLI, the board and the verification history say that earlier output was dropped. A check stopped by its timeout or by cancellation keeps the end of what it printed so far.

Checks stop at the first failure, so later ones read `not run`. A timeout shows the configured limit, as in `integration timed_out (30m0s)`. The full result of a failed transition, including each check's output, is in the transition response. To read the history later, including older attempts, use:

```sh
agency ticket verification list 1
agency ticket verification list 1 -o json
```

The list shows every attempt, oldest first: each check's status, exit code, duration, command and error, the review and the gates. For checks that did not pass it prints the last 20 lines (at most 2 KiB) of stdout and stderr and points to `-o json`, which has the complete output (the last 32 KiB per stream). The same history is served by `GET /api/v1/tickets/{id}/verifications`, the board. Admins, the project's lead and the ticket's own worker may read it; a worker never needs read access to the project.

A stage with a review runs its checks when it hands the work to the reviewer. After the reviewer approves the same commit, the next transition does not repeat them: `ticket show` then says `not rerun` and names the attempt that ran them (`checks_from` in the API). Run `agency ticket verification list` to see that attempt's results.

Before leaving a stage, the worker sees what the transition will verify in `ticket show`, under *Verification when leaving STAGE*: the checks with their commands, working directories and timeouts, the reviewer and the gates (`stage_verification` in the ticket response). Because Agency runs these checks itself when the worker transitions and reports every result, the worker does not need to repeat checks that already passed; it still runs whatever it needs while working.

## Agent review

For a configured review, commit the stage's work before requesting advancement. Agency checks the Git snapshot. The ticket remains in its current stage throughout review.

The reviewer records findings and submits a verdict using its own session credential:

```sh
agency ticket review finding add 1 --severity blocking --title "Handle empty input" \
  --file src/parser.go --line 42 -m "Empty input reaches an unchecked index."
agency ticket review submit 1 -m "One issue requires a fix."
```

The stage agent reads and responds to findings, commits fixes, and submits another round:

```sh
agency ticket review show 1
agency ticket review reply 1 F1 --fixed -m "Added validation and a regression test."
agency ticket review submit 1 -m "Fix committed; ready for another review."
```

A reviewer resolves or reopens findings with `review reply --resolve` or `--reopen`. The stage agent may use `--dispute` to explain disagreement.

Suggestions never block approval, but the stage agent must decide each one before the stage can advance: apply it or decline it with a reason. Agency lists every undecided suggestion, with its body, in the handoff and in the transition error. The agent can decide while the review is `changes_requested` or already `approved`; a decision on an approved review does not reopen it.

```sh
agency ticket review reply 1 F2 --declined -m "Out of scope for this ticket."
agency ticket review reply 1 F3 --applied -m "Added the diagram."   # after committing the change
```

Declining costs nothing: with every suggestion decided and nothing committed, the transition advances without another review round. Applying after approval needs a commit, so the transition opens another review round (or a new review when the rounds are used up). Decline when a suggestion is wrong, out of scope or not worth that round, and say why; apply it when it is worth the round. `agency ticket review show` and `agency ticket show` count applied, declined and undecided suggestions, and the board shows each decision and its reason. Once the round limit is exhausted, an admin decides escalated findings:

```sh
agency ticket review decide 1 F1 --uphold -m "This must be fixed."
# Or --dismiss when the finding should not block advancement.
```

See the [CLI reference](cli.md) for severity values, finding edits/deletion, round selection, and all review flags.

## Human acceptance

A transition that passes earlier verification exposes pending `human_gates`. Accept on the board or use:

```sh
agency ticket accept 1
agency ticket accept 1 --approval APPROVAL_ID -o json
```

Omit the ID only when the CLI can resolve a single pending gate. Exact IDs protect against approving a later stage visit. Each gate requires its own acceptance. Acceptance leaves the stage unchanged and queues a wake-up; the agent confirms its current assignment and retries the transition. Without an assigned agent, an operator transitions manually.

Repeated acceptance is idempotent. Wake-up failures keep the decision and expose the delivery error; repeat acceptance or use the board's **Retry wake-up** action. Workers must leave files unchanged while awaiting acceptance: human gates do not pin an immutable artifact.

## Attach evidence

```sh
agency ticket attachment upload 1 report.txt --commit COMMIT_SHA
agency ticket attachment list 1
agency ticket attachment download 1 ATTACHMENT_ID --file report-copy.txt
agency ticket attachment delete 1 ATTACHMENT_ID
```

Each upload is limited to 10 MiB. Evidence does not run checks or satisfy them by itself.

## Questions and messages

A worker asks a blocking question with `agency ticket question ask ID -m "Question"` and ends its turn. The active lead answers or escalates to the admin; without a lead, it goes straight to the admin. Read the queue with `agency ticket question list`, then answer with `agency ticket question answer ID Q1 -m "Answer"`.

Use `agency ticket message send ID -m "Guidance"` for nonblocking communication and `agency ticket message list ID` for the recorded conversation. Lead/admin messages queue behind the worker's turn unless sent with `--interrupt`. See [the collaboration guide](project-leads.md) for routing, permissions, and stale-question handling.

## Record a retro

The ticket's current agent records feedback on how the work went:

```sh
agency ticket retro submit 42 -m "The design prompt does not say where docs live."
agency ticket retro submit 42 --file retro.md
agency ticket retro submit 42 --file - <<'END'
Multi-line retro from standard input.
END
```

Pass exactly one of `-m` and `--file` (`--file -` reads standard input). The text is trimmed; an empty retro is rejected, and a retro is limited to 16384 bytes (16 KiB) of UTF-8. Retros can be recorded in any stage, including `done`, but not on an archived ticket. They are append-only: submit another retro to correct one. Recording a retro does not end the agent's turn or move the ticket.

Agency can ask for retros itself when a ticket reaches `done`; see [Collect retros automatically](#collect-retros-automatically). Otherwise, say so in a stage prompt, for example: "Before you finish, record a retro with `agency ticket retro submit ID -m TEXT`: what went wrong, where you were blocked or confused, what wasted effort, and what would help next time."

The admin and the project's lead (for its own project) read them:

```sh
agency ticket retro list 42
agency ticket retro list 42 -o json
```

To review a whole project at once, including archived tickets:

```sh
agency project retro list example-project
agency project retro list example-project --since 7d
agency project retro list example-project --since 2026-11-12T18:40:00Z -o json
```

The project's lead can omit the project name. `--since` takes an RFC 3339 time or a duration (`36h`, `90m`, `7d`). The list groups retros by ticket, with the ticket's title and an `archived` marker, and `-o json` prints each retro with its ticket's ID, title, workflow and archived state. The board's project view shows the same retros in a **Retros** section, newest first. With `spec.retro.notifyLead: true`, Agency notifies a running project lead when a retro is recorded; see [Review retros](project-leads.md#review-retros).

`list` shows the retros oldest first with label, author, stage and time. `agency ticket show` adds a **Retros** pointer with the count, and the board's ticket details show a **Retros** section. Workers cannot read retros, and leads cannot record them; an admin can do both. Retros stay when a ticket is archived and are removed when it is deleted.

## Collect retros automatically

Enable retro collection in the Project YAML (see [`spec.retro`](project-yaml.md#retros)):

```yaml
spec:
  retro:
    enabled: true
    prompt: Also say whether the design document template fit this ticket.
```

When a ticket reaches `done`, Agency sends each distinct stage agent session that worked on it, once, this message. It is not a new assignment: the agent must not change files, branches, pull requests or the ticket, and ends its turn after submitting. Reviewers are never asked.

```text
Agency retro request ID: ticket 42 "Add CSV export" is done.
You worked on it as the developer agent (stages design and implement).
Agency asks every stage agent of a ticket once for a retro. This is not a new
assignment: do not change files, branches, pull requests or the ticket.
If you have already answered this request ID, end your turn now. If you
submitted a retro earlier, add only what is new.

Write an honest retrospective of your work on this ticket, for the people who
maintain this project and Agency. Its purpose is to make the next ticket go
better, not to grade you. Cover, briefly and concretely:
- where you were blocked, confused, or missing information, and what you
  needed;
- what wasted time or effort, including repeated attempts, dead ends and
  waiting;
- what would have helped: changes to the prompts and instructions, AGENTS.md,
  the repository and its documentation, tooling and environment, or Agency
  itself (its CLI, workflow, messages and guidance).
Name specific files, commands, messages or steps. Say so if something worked
well and should stay. Do not repeat the facts below; explain them.

Project instructions for this retro:
<spec.retro.prompt, when set>

Facts Agency recorded for this ticket:
- Stages: design 1h12m (developer), implement 3h40m (developer), test 25m (tester). Total 5h17m from start to done.
- Failed transition attempts: implement → test 2 (check go-test failed 2 times).
- Review of design: 3 rounds of 3; 4 findings: 1 dismissed, 2 fixed, 1 upheld.
- Human gates: design-approval waited 2h5m.
- Questions: Q1 in design, answered after 4m; Q2 in implement, escalated to an admin, answered after 1h10m.
- Messages: 1 to the agent from the lead or an admin, 2 from agents.
- Pull request #123: 4 rounds; items: 1 check, 3 thread; merged by alice 6h after it was opened.
- Not recorded by Agency: tool permission prompts and idle time.

Submit the retro with:
agency ticket retro submit 42 --file - <<'EOF'
YOUR RETRO
EOF
Submit once, at most 16384 bytes. Then end your turn without further work.
Other agency ticket commands may be denied to you now; you do not need them.
```

The facts are built when the request is sent, from what Agency already stores. Kinds with nothing to report are left out, each list is capped at ten entries, and permission prompts and idle time are listed as not recorded. The message does not ask the agent to run `agency ticket show`: a released session cannot read the ticket.

Details:

- **Normal transition or merged PR.** Requests are queued in the transaction that moves the ticket to `done`. A pull request merge into `done` sends the PR stage agent one message that starts with the merge notice ("PR #7 … was MERGED. Stop working on it") and continues with the retro request, in place of the separate "ticket is done" notification. Other agents get the normal request. With retros disabled, the merge notice is unchanged.
- **Waiting.** A request is queued behind a recipient's running turn, so the agent that finished the ticket is asked once its turn ends. Released sessions are idle and are asked at once.
- **Submitting.** The asked sessions submit with `agency ticket retro submit` as described above, using the credential they already have, even though they were released from the ticket. They may submit more than one retro. They cannot read the ticket or do anything else, and they lose this permission when the ticket is archived.
- **Failure and retry.** If a send fails, Agency retries twice more, then marks the request failed. The ticket stays in `done` and its status reason reads `Retro request to the tester agent failed: …`. `agency ticket show` lists each request and whether it was answered, and the board's Retros section shows them with an **Ask again** button. An admin can also run:

  ```sh
  agency ticket retro request 42
  ```

  It creates the requests that are missing (for example when the ticket reached `done` before `spec.retro` was enabled) and retries the failed ones. It never asks a session that was already asked, works without `spec.retro.enabled`, and is refused on archived or unfinished tickets (`409`).
- **Archiving waits for the retros.** Archiving cancels outstanding requests and archives the ticket's Paseo workspace and its sessions, which would lose the retros, so `agency ticket archive` (and the board's Archive) is refused with `409` while a request is outstanding: queued, being delivered, or sent without a retro from the asked session, and created less than `AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT` ago (default `15m`). The error names the number of outstanding requests and the agents. Requests that failed or were answered, and requests older than the timeout, do not block, so a silent agent cannot block archiving forever. `agency ticket archive ID --force` (API `force=true`) archives anyway and discards the requests. Tickets without retro requests archive as before. Archived tickets are never asked.

Read the retros as described in [Record a retro](#record-a-retro).

## Keep a pull request moving

Use a stage with `pullRequest` to open a PR and wait for human merge. Agency polls GitHub and wakes the agent for actionable feedback, while the idle ticket reports `awaiting_external` during CI and review. The [pull request guide](pull-requests.md) explains credentials, round submission, escalation, resume, and closed PRs.

## Inspect what Agency did

`agency ticket trace ID` prints every operation Agency performed for a ticket as a tree, with who asked for it, durations and failures: transition attempts and each check, handoff deliveries and their retries, Paseo calls, pull request polls and agent state changes. Use `--errors` to see only what failed. See [Ticket traces](ticket-traces.md).

## Archive and delete

```sh
agency ticket archive 1
agency ticket show 1
agency ticket delete 1
```

Archive preserves history, prevents transitions/dispatch/reassignment, cancels queued handoffs and wake-ups, and attempts to archive the linked Paseo workspace. That cleanup also stops unfinished agents. Archiving a ticket whose dispatch is unconfirmed abandons the dispatch and archives the agent it created (a dispatch that is still in flight returns `409` for a moment). If Paseo is unavailable, the ticket stays archived; repeat archive to retry cleanup. There is no automatic cleanup retry or restore operation.

Archive may return `409` while dispatch, checks, or handoff delivery is in flight, or while a done ticket's retros are still being collected (`--force` archives anyway; see [Collect retros automatically](#collect-retros-automatically)). Retry when that operation finishes. Delete permanently removes ticket data, history, attachments, and retros. The board offers Delete only for archived tickets. To stop workers and clean up workspaces, archive before deleting.
