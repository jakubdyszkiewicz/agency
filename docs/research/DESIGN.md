# Agentic Workflow (awf)

Status: initial design notes. This document will evolve through questions, conversation, and research.

## Starting facts

- awf is inspired by the project at `/Users/jakub/dev/ai-workflow-engine`.
- The product has a board that is fully driven by agents.
- Humans do not move issues around the board or progress them through the workflow.
- A human may create an issue or delete it completely. Whether these actions are available to humans remains to be decided.
- Agents use a CLI to progress issues through the workflow.

## Ticket ownership

- Each ticket has only one worker writing to it at a time. Multiple agents must never write to the same ticket concurrently.
- This is a per-ticket rule; it does not establish a limit on workers operating on different tickets.
- How ownership is assigned, transferred, and recovered after a worker stops remains undecided.

## Board backend

- awf implements its own board, backed by SQLite.
- Ticket data is stored in SQLite rather than Markdown files and JSON sidecars.
- `awf serve` starts an HTTP server that hosts the board and exposes an API for managing it.
- Agents use the `awf` CLI to read and modify board data through that API. The server owns access to SQLite.
- Workers on other machines must be able to use the board from day one by connecting to the HTTP server.
- Remote access uses the same server and API as local access. Making the server reachable from other machines is a networking/deployment concern; workers do not need direct access to the database file.

The server owns ticket data and enforces workflow rules. The board displays the resulting state, and the CLI submits agent commands to the server.

### Alternatives considered

- GitHub Issues: dependence on GitHub availability was a concern raised by the user.
- Linear: its scope may exceed our needs, and its flexibility for our workflow was uncertain.
- Markdown files and JSON sidecars: used by the reference project; awf will use SQLite instead.

### Reference project observations

`ai-workflow-engine` stores issues as Markdown files with frontmatter and uses a YAML workflow definition (see its `README.md`). Its per-issue structured data lives in sidecar JSON files. The documentation in `docs/data-store.md` explicitly describes atomic file replacement without locking, with last-write-wins behavior for concurrent writers.

Its core ticket operations are local-file based, not CLI requests to an authoritative server. `cmd/issue-cli/cmd_transition.go` loads the issue and workflow locally and calls the shared tracker library's `ApplyTransitionToFileWithFields`. The web viewer separately accesses the same files and uses the same library for status changes (`handlers_issue_mutate.go`). The CLI can transition tickets without the viewer running. Some CLI features contact the viewer, but it is not the enforcement boundary for ticket transitions. A process with write access to the issue files or workflow can bypass the CLI's checks by editing those files directly.

## Configurable workflow

awf will support a YAML workflow definition inspired by `issue-cli`. The definition describes the workflow stages and the transitions between them, including what happens during a transition. The workflow is configurable rather than a fixed lifecycle built into awf.

The exact YAML schema and supported transition behavior remain to be designed.

### Per-project configuration as code

- Each project has its own configuration containing multiple named workflow definitions, which can be updated dynamically.
- Workflow configuration is managed declaratively in YAML, following an infrastructure-as-code approach.
- `awf apply -f awf-workflow.yaml` submits a definition to the server to create or update a project's workflow without restarting the server.
- The server stores the applied workflow in SQLite and uses it for that project. Workers use the server's applied definition rather than requiring local copies of the YAML file.
- Editing the source file takes effect when it is applied, rather than through automatic file watching.

Agreed apply behavior:

- Validate the complete definition before making changes and apply it atomically.
- Reapplying an unchanged definition is a no-op.
- Treat the submitted project workflow configuration as the desired complete configuration, rather than a patch.
- Identify the target project explicitly; whether this belongs in the YAML, a CLI flag, or project context remains open.
- Reject changes that remove a stage occupied by existing tickets unless an explicit migration is provided. Applying configuration should not silently move tickets.

Existing tickets use the latest applied workflow definition. Applying configuration must not silently move tickets. The exact migration mechanism remains to be designed.

### Reference project observations

In `ai-workflow-engine/workflow.yaml.example` and `docs/workflow.md`:

- `statuses` defines stages, with descriptions and prompts that guide agents working in a stage.
- `transitions` describes moves using `from` and `to`, with an ordered list of `actions`.
- Actions include validation, appending issue sections, setting fields, and providing additional prompts. The reference also supports human approval gates; these are not an awf requirement.

### Proposed direction

Pending discussion:

- Use stages to describe where a ticket is and give the worker guidance for that stage.
- Use explicit transitions to describe allowed moves, their prerequisites, and their effects. Board column order alone should not grant permission to move between stages.
- Enforce the configured rules on the server so local and remote workers use the same workflow. The CLI should expose the current stage, available transitions, and reasons a transition is blocked.
- Keep the source workflow configuration in YAML, with the applied definition and ticket state stored in SQLite. Configuration is loaded through `awf apply`; the effect of updates on existing tickets remains open.

## Ticket contents — exploration

Agreed core fields: stable ID, project, title, stage, owning worker, and creation/update timestamps. Detailed types and the rest of the ticket schema remain open.

History is required. awf needs full observability, including every agent transition and telemetry. The history, event, and telemetry models remain to be designed.

Illustrative ticket YAML snapshots live in `examples/tickets/feature.yaml` and `examples/tickets/bug.yaml`, explained in `examples/tickets/README.md`. They make ownership, repository context, concrete artifact submissions, and server-produced check results visible. This is a modeling aid, not a decision to store tickets as YAML or expose all related records inline. SQLite remains the backend; relational tables versus JSON documents versus a hybrid remains open.

### Reference project observations

Based on `ai-workflow-engine/docs/issue-format.md` and `docs/data-store.md`, an issue contains:

- Metadata: title, workflow status, system/category, version, labels, priority, creation date, assignee, slug, and optional work type. GitHub references use `repo` and `number`.
- A Markdown body containing the description and workflow-defined sections, such as design, acceptance criteria, implementation notes, and test plans. These sections are content rather than separate database fields.
- Arbitrary custom metadata, including PR URLs, parent/epic links, dependencies, blocking markers, due dates, and scoring adjustments.
- Comments with an ID, text, status, source, and date.
- Decisions recorded as numbered entries in the body, with support for references and replacement of earlier decisions.
- Optional structured sidecar data: finding rows with descriptions, statuses, tiers, and comments, plus proof links for acceptance criteria.
- Workflow bookkeeping such as approval fields and start/completion timestamps.

These are reference capabilities, not an agreed awf feature set. SQLite storage does not prevent awf from using Markdown for ticket text.

### How reference checks target content

- Checks have different scopes: `body_not_empty` and `all_checkboxes_checked` operate on the whole body; section-specific rules target a named section.
- `has_section` and `section_min_length` use `findSectionContent` in `internal/tracker/validations/helpers.go`: find the first matching `## <name>` heading (case-insensitive), then extract text after it up to the next `## ` heading or end of body. Nested `###` headings remain inside the section. This helper is a line-based scanner.
- `has_section` only requires the heading to exist. `section_min_length` measures `len(strings.TrimSpace(content))`: byte length after trimming leading/trailing whitespace, despite documentation describing non-whitespace characters. Internal whitespace and Markdown syntax still count.
- `section_checkboxes_checked: Design` scopes checkbox counting to Design and requires at least one checkbox, with all checked; a missing or checkbox-free section fails.
- These checks validate structure and recorded completion. A heading, length threshold, or checked checklist does not establish that the design is substantively correct.

### Reference check catalog

The reference uses transition actions with `type: validate` and a named `rule`. Based on `internal/tracker/workflow_schema.go`, `workflow_validate.go`, and the registered implementations under `validations/`:

- Body/sections: `body_not_empty`, `has_section`, `section_min_length`, `section_max_length`, `no_todo_markers`, `has_test_plan`.
- Checklists/evidence: `has_checkboxes`, `section_has_checkboxes`, `all_checkboxes_checked`, `section_checkboxes_checked`, `criteria_checkboxes`, `criteria_proven`.
- Metadata: `has_assignee`, `field_present`, `field_not_empty`, `field_in`, `field_matches`, `has_label`, `has_any_label`, `has_pr_url`.
- Relationships: `linked_issue_in_status`, `children_closed` (registered in code although absent from the schema catalog).
- Comments: `has_comment_prefix`.
- Approval: `approved_for` / `human_approval` rules, plus the separate `require_human_approval` action.
- External execution: `command_succeeds`, opt-in through `allow_shell: true`, checks a shell command's exit code with a configurable timeout.

These validate the current issue and related state, rather than an immutable Stage Artifact submission. There is no built-in `agent-review` transition action in the inspected action catalog; awf's managed asynchronous reviewer is a separate proposed capability.

Repository inspection exists through two mechanisms:

- `command_succeeds` can invoke Git, tests, or file checks. It runs locally where validation executes, from the configured issue root; the workflow command must arrange any required repository working directory.
- `criteria_proven` uses `internal/proof` to inspect the work branch and proof records. Test links require a whole-word match in a test-like file at the branch ref plus a sufficiently recent `tests:` comment; commit links verify reachability; screenshot links check local file existence; playtest-step links read recorded verdicts. Reported values pass without independent verification. See `docs/Workflow/proof.md`.

The test-link check does not execute the test or establish that the match is a test definition. Repository inspection here is narrower than an independent review or a trusted test run.

### Stage Artifacts

- A workflow state is called a **stage**.
- The work product associated with a stage is called a **Stage Artifact**, replacing the generic section terminology for awf.
- When requesting a transition out of a stage, the worker must present that stage's artifact for validation.
- Artifacts can include repository content and evidence stored outside the repository; they are not limited to ticket text or a single Markdown section.

### Repository work and external evidence

Requirements established in discussion:

- When a worker starts work, it receives a branch to which it can push. Branch provisioning and naming remain to be designed.
- Repository artifacts, such as design documents and implementation code, are committed and pushed to that branch.
- awf fetches the submitted repository revision, verifies the required content, and reviews it.
- Design can continue to evolve during implementation; an accepted design is not frozen forever.
- Completion must verify the final branch content, including the design, and merge the work into the target branch (initially `main`).
- Evidence such as UI screenshots need not be committed to the repository.

Proposed artifact model, pending discussion:

- A Stage Artifact is a submission manifest that can combine repository references, uploaded evidence, and inline structured/text content.
- Repository references identify the repository, exact commit SHA, and relevant paths or changes. The branch identifies the ongoing work; a commit identifies the immutable snapshot being checked.
- Uploaded evidence is stored by awf outside the repository and receives an immutable ID and content digest. Storage location and retention policy remain open; SQLite can hold metadata without requiring binary files to live in the database.
- Evidence records which repository commit it relates to, plus available execution provenance. A worker-supplied screenshot alone does not prove how it was produced.
- awf verifies that the submitted commit belongs to the ticket's assigned repository/branch when accepting a submission. Review uses that exact commit, not a moving branch head.
- Earlier approvals remain historical evidence for their submitted revisions. A final check verifies the current design and implementation together; existence of an earlier design commit in the history is insufficient because later commits can alter or remove it.
- Changes to the design may require renewed review according to workflow policy; the invalidation scope remains open.
- Completion checks and merge must be tied to an exact final revision. Branch movement or changes to the target branch must not allow unchecked content to be merged. Merge strategy, integration checks, and recovery if merge succeeds before ticket completion is recorded remain to be designed.

### Check execution — proposed direction

- The awf server is authoritative for checks and transition acceptance. CLI checks may provide early feedback, but a client-reported pass cannot authorize a transition.
- The server validates the submitted artifact and transition prerequisites against the applied workflow. Failed checks leave the ticket in its current stage.
- Acceptance must refer to the exact artifact revision and workflow revision checked. A changed artifact or workflow must not reuse an obsolete validation result.
- Transition attempts and check outcomes should be observable, including failed attempts; the detailed event model remains open.
- Checks that require a worker's repository or execution environment need a separate execution/evidence model. Worker-submitted logs alone are claims, not independently verified execution. The server could obtain results from a trusted runner or CI integration; this remains undecided.
- Server-side enforcement prevents bypassing configured checks through a modified CLI. Structural checks alone do not establish the substantive quality of an artifact.
- Workflow administration is a separate authority to design: workers must not be able to weaken their own checks by applying a changed workflow.

## Asynchronous transition requests

Reference human-approval handoff: `ai-workflow-engine/docs/agent-dispatch.md` and `handlers_issue_mutate.go` describe a stop-and-resume model. A missing approval makes `issue-cli` fail with an approval link; the agent asks the human and ends its turn rather than polling. Clicking Approve persists approval, then the viewer attempts to send a conversational nudge into the assigned agent's tmux session. The agent reruns the transition/start command; the click does not itself perform that transition. If the session is unreachable, approval remains recorded and the human must notify the agent separately. The old `start`/`transition --wait` polling behavior was removed in v0.49.0. awf's notification/wakeup transport remains undecided and is separate from durable transition-request status.

Agreed interaction model:

- The worker submits an intention to transition to a target stage, together with the current stage's Stage Artifact.
- The server accepts the request for evaluation and returns a stable transition request ID. Accepting a request does not mean the transition has been approved or completed.
- The worker uses that ID to wait for or retrieve the request's status and eventual result.
- The awf server judges whether the requested transition is allowed, runs the required checks/reviews, and performs the transition only when accepted.
- The ticket stays in its current stage while the decision is pending. Request evaluation status is separate from the ticket's workflow stage.
- Asynchronous review is part of evaluating the transition request. The worker-facing ID identifies the overall transition request; internal review attempts can have their own IDs.

The exact CLI commands, status names, waiting mechanism, and result schema remain to be designed.

### Human approval: push notification

Agreed direction: human approval uses push to resume the worker, rather than requiring the worker to poll for approval.

- When a transition request is waiting for human approval, the worker can end its turn.
- The server persists the human's decision against the exact transition request/submission, then continues evaluation and performs any accepted transition/actions.
- The server pushes the resulting request status and next instructions to the owning worker through the runtime adapter. If processing is still pending, a human approval notification must not imply the transition has completed.
- Notifications identify the request and ticket. Persisted server state remains authoritative; receiving a notification does not itself authorize the worker to advance the ticket.
- Proposed reliability behavior: persist delivery intent with the status change, retry failed delivery, and tolerate duplicate notifications. A worker reconnecting after a missed notification can retrieve current request status.
- Runtime/session registration, delivery acknowledgment, behavior when a worker is busy or its session is gone, and recovery/reassignment remain open. Paseo is the first runtime backend proposed for evaluation, not yet an adopted dependency.

CLI status/wait operations can remain useful for inspection and recovery; polling is not the primary human-approval handoff.

## Agent runtime dependencies

Runtime-backend evaluation (2026-10-29): see [RUNTIME-EVALUATION.md](RUNTIME-EVALUATION.md) for the delegated Paseo/T3 Code comparison. The research recommendation is to test Paseo's public SDK as the first runtime adapter, with awf retaining workflow and acceptance authority. T3 Code has genuine external orchestration and remote capabilities and remains an alternative. No runtime backend has been selected; restart recovery, structured verdicts, exact-commit execution, permissions, and multi-host behavior need a version-pinned integration spike.

The comparison was extended on 2026-10-31 with Paradev (formerly Superset). It provides headless hosts, CLI/MCP control, and an early-alpha SDK, but its structured-review integration, recovery, telemetry coverage, and ELv2 licensing need further evaluation. The recommendation to test Paseo first remains provisional.

Human-approval handoff uses runtime-backed push notification as described above. This supersedes the earlier recommendation to rely on CLI polling for approval. A CLI wait command may still be useful for other checks and recovery; a timeout must not cancel the durable request.

Inspection of the reference project identifies these runtime/session integrations:

- Dispatch workers and project leads: `internal/agentrun/agentrun.go` builds Claude/Codex launch commands, passes model flags and initial prompts, and creates tmux sessions/windows. `cmd/issue-cli/cmd_health_review.go` also uses this launcher for project health review agents, distinct from awf's proposed stage review checks.
- Re-send a briefing into a live worker: `internal/agentrun/dispatch.go` and `agentrun.Paste` use tmux paste/Enter and pane capture to check prompt delivery.
- Approval wakeups: the viewer writes approval then sends a tmux nudge.
- Lead-to-agent communication: `cmd/issue-cli/cmd_lead.go` routes Codex messages through tmux paste, while directing Claude callers to runtime-native SendMessage/ListAgents tools.
- Session monitoring and terminal attachment: `internal/agentrun/tmux.go` lists sessions/windows, detects agent processes, captures panes, and opens/attaches terminals. Session existence alone does not establish worker progress.

Proposed awf boundary:

- Keep ticket, artifact, transition, and stage-guidance contracts independent of a specific runtime. Expose guidance through CLI/API responses and deliver human-approval wakeups through the runtime adapter.
- Server-managed reviewer execution necessarily needs a model-provider/runtime adapter. Keep it separate from optional control of worker runtimes. Whether fix verification reuses a reviewer session remains open.
- Worker wakeup requires runtime integration and is now part of the human-approval direction. Worker launch, forced interruption, automatic restart/resume, and enforced subagent/model selection may require further capabilities. Prompt guidance alone does not enforce Sonnet delegation.
- Workflow events and command-check telemetry can be recorded directly by awf. Complete worker transcripts, internal tool/subagent activity, and token/cost data require runtime-reported events or adapters; polling transition status does not provide these. Define observability coverage explicitly rather than inferring it from session/process existence.
- Local workspace coordination is a separate execution concern: API ownership/heartbeats can support a cooperative protocol, while forcibly pausing a running worker requires process/runtime control.

## Agent review — proposed execution details

Stage Artifact review acts like CI for intermediate work. The server coordinates review and enforces its result; a reviewer agent evaluates the submission. Asynchronous transition evaluation is agreed; the execution details below remain proposals.

- A transition submission captures an immutable artifact revision and the workflow/check configuration used for review, along with relevant context references (such as a repository commit).
- Cheap structural checks run first. If they pass, the server creates a durable review job and dispatches a fresh reviewer execution.
- Initially, a server-managed runner could launch reviewer processes on the same machine. Execution should have a distinct interface so a runner can later live on another machine without changing transition semantics.
- Reviewers receive the submitted artifact, requirements, review instructions, and required project context. A design review may need repository access, not just the artifact text.
- The reviewer returns a structured verdict and findings through the review-job interface. It does not edit the ticket or take ownership from its worker. The server records the review result, preserving the single-worker rule.
- The submitting worker cannot supply the authoritative verdict or select weaker review criteria.
- Review runs asynchronously within the transition request. A CLI wait mode could provide convenience without keeping an HTTP request open for the entire review.
- A passing review permits the server to complete the requested transition only if its artifact, source stage, ownership, and workflow configuration are still applicable. Stale results cannot authorize a changed submission.
- Requested changes keep the ticket in its stage and return actionable findings. Reviewer errors/timeouts are execution failures, not substantive rejection or approval.
- Review attempts, verdicts, findings, timing, and available agent telemetry must be observable. Retry limits and review cost budgets remain to be designed.

Open decisions include reviewer runtime/provider, context delivery, isolation, result schema, worker notification, and revision/resubmission behavior while a review is running.

### Bounded review and remediation — proposal

Problem: running a fresh open-ended review on every corrected submission can produce an unbounded stream of new findings and prevent stage completion.

Proposed direction, pending discussion:

- Keep review/remediation within transition evaluation rather than adding mandatory Review and Fix stages to every workflow. Use separate stages only when they represent distinct work products or responsibilities.
- One full review establishes a recorded set of findings with stable IDs against a submitted artifact revision. Findings distinguish blockers from advisory suggestions.
- Corrections produce new immutable submissions linked to the original review and identify which findings they address. Findings and earlier verdicts are preserved.
- Follow-up evaluation verifies resolution of the original blockers and checks for regressions introduced by the correction; it does not start another unrestricted review of unchanged material.
- Material changes outside the reviewed scope can require a new full review. Scope rules remain to be designed; the worker cannot unilaterally declare changes exempt from review.
- An initial policy could permit one full review and one automated remediation verification. If blockers remain, the verification fails, or a new full review is required after the budget is exhausted, stop automatic progression and require an explicit decision. Never pass merely because a review budget was exhausted.
- Count the budget across the stage's review cycle, not independently per transition request, so resubmission cannot reset it. Re-entry, cancellation, workflow updates, and authorization to reset/extend a budget remain open.
- Runtime retries for reviewer failures are distinct from substantive review rounds and need their own finite limit.

The example now illustrates `fullReviews: 1`, `fixVerifications: 1`, and `onExhausted: require-human-decision`, with separate full-review and fix-verification prompts. The precise escalation/resumption API and runtime retry limits remain open. Exhaustion pauses automatic progression; it does not approve the submission.

Open questions:

- For fix verification, should awf resume the original Opus review session or start a fresh Opus session supplied with the original artifact, findings, corrected artifact, diff, and worker responses? No choice has been made. Consider context continuity, session recovery, reproducibility, cost, and keeping verification focused on the original findings and correction-induced regressions.

## Command checks and repository execution

Requirements from discussion:

- Implement → Test must support running `mise run test:unit` as a server-managed check.
- Support running directly in the worker's working directory for quick iteration. Initially, awf and workers are expected to commonly share a machine.
- Also support fetching the repository and checking out the submitted revision in a separate execution directory, including when awf runs on a different machine.

Proposed YAML and execution semantics:

- Each transition groups its checks under `verification`, with one `execution` setting and an ordered `checks` list. Execution is configured once for the verification group, not repeated per check. All checks remain server-managed; reviewer entries no longer need a redundant `runner: server` field.
- Every check has an explicit `name` alongside `kind`, unique within its transition's verification group. Check results, logs, and review attempts identify the check by this name, not its list position. Names are user-defined and do not determine check behavior.
- A `kind: command` check holds settings under `command`, including `run`, `workingDirectory`, and `timeout`.
- `execution: worker-workspace` runs in the ticket's registered worker workspace, resolved by awf. `workingDirectory: .` means that workspace's repository root. Workspace registration and path validation remain to be designed.
- `execution: git-checkout` fetches the repository and creates a separate checkout at the exact submitted commit SHA, not a moving branch head. Dependency setup, environment configuration, caching, and cleanup remain open; a checkout alone is not a sandbox.
- Local workspace execution must match the submitted commit and reject conflicting local source changes. awf must coordinate exclusive use of the workspace during checks: the worker pauses repository writes, and command checks/review execution cannot race each other. Ticket ownership alone does not coordinate filesystem access. Enforcement and recovery of this workspace coordination remain open.
- Check commands may write generated output. Record source-state checks before/after execution and reject results if source changes invalidate the submitted snapshot. Local execution can still depend on ignored files, existing dependencies, and machine state, so it has weaker reproducibility than a separately prepared checkout. Exact dirty/untracked-file policy remains open.
- Never silently run in an unrelated server directory if a remote worker's workspace is unavailable. Select checkout execution or report a configuration error.
- The example runs command checks before agent review, avoiding a review invocation when unit tests already fail. Commands must rerun against corrected submissions; their executions do not consume the full-review/fix-verification budget.
- A command passes on exit code zero; nonzero exit, timeout, or execution failure prevents transition acceptance. Capture logs, exit status, duration, execution location/mode, and commit SHA for observability.

The initial example selects `worker-workspace`; switching to `git-checkout` keeps the command and transition policy intact. Checkout mode still needs a suitable toolchain and dependencies on its execution machine.

The verification execution setting selects repository context for checks that need it. Human approval remains a recorded server-side decision and does not execute in that directory. Waiting for human approval should not hold a local workspace exclusively; the server must revalidate submission applicability before completion.

## Multiple workflows per project

Agreed direction:

- A project can define multiple named workflows, such as `feature` and `bugfix`.
- Each ticket is assigned a workflow within its project.
- Each workflow defines its own stages, transitions, Stage Artifact requirements, and checks. Workflows do not need to fit into one shared ordered list of stages.
- Project workflows are managed through the YAML configuration and `awf apply -f` model described above.

Use cases raised in discussion:

- Feature: Design → Implement → Test → Done.
- Bug: Reproduce → Find Root Cause → Implement Fix → Test, with completion handling still to be defined.

### Reference project behavior

`docs/Workflow/types.md` and `internal/tracker/workflow_types.go` implement work types in `issue-cli`:

- One base workflow declares all statuses and their board order. Each type selects a `path` through that shared vocabulary.
- A ticket's `type` selects its path; `default_type` handles tickets without an explicit type.
- Type overlays customize stage prompts/templates and transition actions/checks. Base transitions are inherited when both endpoints are on the path; overlay actions normally append, while `replace: true` replaces an edge's actions and fields.
- Paths select statuses but do not reorder them: base status order wins. Type-specific statuses must still be declared in the base list.
- Resolution order is base → type → system/category overlay.
- The board retains the full base columns and supports filtering by type.

### Open decisions

- Exact YAML structure and how the target project is identified.
- Workflow selection when creating a ticket, including whether a project has a default workflow.
- Whether and how an existing ticket can switch workflows.
- Reuse of definitions between workflows.
- Board presentation: separate workflow views, a combined view, or both.
- Apply validation and migration rules for removing a workflow that has existing tickets.

## Feature workflow YAML sketch

See `examples/awf-workflow.yaml` for an illustrative configuration, not an implemented or finalized schema.

Example requirements:

- Design → Implement → Test → Done.
- Opus reviews the Design submission through awf server-managed execution.
- Codex Sol reviews the Implement submission through awf server-managed execution.
- Leaving Test requires human approval.

Proposed semantics illustrated by the file:

- Project configuration contains named workflows. Stage maps declare prompts and artifact requirements; explicit transitions declare checks and acceptance actions.
- Each stage declares an `artifacts` list. Each entry has an explicit user-defined `name` alongside `kind`; names are unique within a stage and have no built-in semantics. Checks reference these names through their `artifact` field.
- Artifacts follow the same kind-specific nesting convention as checks and actions: `kind: repository-file` stores `path` inside `repository-file`, and `kind: upload` stores `mediaType` inside `upload`. Artifact-wide fields (`name`, `kind`, `required`, `multiple`) stay at the entry's top level. Artifact kinds without additional settings use an explicit empty object, such as `repository-change: {}`.
- Declared artifacts are required by default; `required: false` explicitly makes an artifact optional. The server validates required artifact presence and declared kind constraints before running transition checks. A separate `artifact-present` check is redundant and is not part of the proposed schema. For optional artifacts, declared constraints still apply when supplied.
- Each stage's `prompt` defines instructions supplied to the worker on entry and when resuming work in that stage, alongside ticket context, accepted artifact references, and relevant review results. Transition-request status/result responses should make the resulting stage guidance available to the worker; this does not require awf to launch the worker itself.
- The example Implement prompt tells the worker to use a Sonnet subagent for implementation while remaining the sole ticket writer. This is worker guidance, not a server-executed reviewer job or an enforced model-selection policy. Runtime support and model resolution for worker subagents remain to be designed.
- `opus` and `codex-sol` are server-configured reviewer aliases, not claims about provider API model IDs. Runtime credentials and alias resolution belong to server configuration.
- Repository artifact declarations specify what is expected. The transition request supplies the exact commit SHA; upload declarations receive immutable upload IDs from that submission. All repository content in a submission resolves against that commit.
- A repository-change artifact denotes the ticket's changes against its recorded base revision. How that base is captured/updated remains open.
- A human approval authorizes a specific transition request and its exact submission. The server then performs the transition; the human does not directly move the ticket. This expands the initial human interaction model to include approval gates.
- `onAccept` runs only after checks pass. Completion is recorded only after the checked work merges successfully. Merge failure must not mark the ticket Done, and retries must not duplicate a completed merge.
- The sketch does not yet encode final integration revalidation or upstream review invalidation policy. An approval at one commit must not implicitly approve later code changes. Changed submissions or target-branch updates require applicability checks before completion.
- Required-by-default artifacts are agreed. Template syntax, remaining check kinds, and the rest of the schema remain proposals.
- Kind-specific check/action settings are nested under a field matching `kind`: for example, `kind: agent-review` uses an `agent-review` settings object. The example applies the same convention to `repository-file-present` and `merge`. Kinds without settings, such as the current `human-approval` example, need no settings object.

## Design process

We will develop this design incrementally, recording decisions as we discuss them. Research into `ai-workflow-engine` will inform the design; its behavior and architecture are not automatically requirements for awf.

Workflow stages, detailed board behavior, CLI commands beyond `awf serve` and `awf apply -f`, agent coordination, and remaining implementation choices have not been decided yet.
