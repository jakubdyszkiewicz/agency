---
title: Project YAML reference
linkTitle: Project YAML
weight: 1
---

Apply one Project document with `agency apply -f FILE`. The CLI parses YAML strictly: unknown fields and multiple documents are rejected. The server accepts the corresponding JSON object through `PUT /api/v1/projects`; the [OpenAPI reference](/reference/api.md) describes that transport.

## Minimal document

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: my-project
spec:
  repository: github.com/example/project
  workflows:
    task:
      stages:
        - name: implement
          prompt: Complete the task.
```

Agents and the runtime are optional for manual workflows. For dispatch, configure a Paseo project and a named stage agent. See [downloadable examples](/guides/examples.md).

## Document fields

| Field | Required | Meaning |
| --- | --- | --- |
| `apiVersion` | Yes | Exactly `agency/v1`. |
| `kind` | Yes | Exactly `Project`. |
| `metadata.project` | Yes | Project name and identity for apply/show/create. |
| `spec.repository` | Yes | Repository as `HOST/OWNER/NAME`, without a URL scheme or clone syntax. |
| `spec.agentRuntime` | No | Runtime configuration for dispatch. |
| `spec.agents` | No | List of named agent definitions. |
| `spec.lead` | No | Optional project lead configuration. Applying it does not start a session. |
| `spec.retro` | No | Optional automatic retro collection when a ticket reaches `done`. Disabled unless `enabled: true`; `notifyLead: true` also notifies the lead of new retros. |
| `spec.workflows` | Yes | Nonempty map from workflow name to workflow definition. |

Project, workflow, agent, stage, check, gate, and reviewer names match `^[a-zA-Z0-9][a-zA-Z0-9_-]*$`. Names are case sensitive. Agent names are unique in the project; stage names are unique within each workflow. `backlog` and `done` are reserved stage names.

## Runtime

| Field under `spec.agentRuntime` | Required | Meaning |
| --- | --- | --- |
| `type` | Yes, when runtime is present | Exactly `paseo`. |
| `paseo` | No | Runtime settings; may be omitted when the key is inferred. |
| `paseo.projectKey` | No | Paseo project key override. Defaults to `remote:` followed by `spec.repository`. |
| `paseo.host` | No | Reserved host selection. Leave unset: nonempty values are rejected by dispatch because remote Paseo dispatch is not implemented. |

```yaml
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
```

This is a field fragment; include it in a complete Project document. For this repository, Agency infers `remote:github.com/example/project`. Override `paseo.projectKey` only when the registered Paseo project uses another key; Paseo lists its projects and their keys in `$PASEO_HOME/projects/projects.json` (usually `~/.paseo/projects/projects.json`).

## Agents

| Field under `spec.agents[]` | Required | Meaning |
| --- | --- | --- |
| `name` | Yes | Unique agent name used by stages and reviewers. |
| `provider.kind` | Yes | `codex`, `claude`, `opencode`, or development `mock`. |
| `provider.name` | No | Named Paseo provider; defaults to `kind`. No surrounding whitespace. |
| `provider.<kind>` | Yes | Matching settings object, even if empty (`codex: {}`). Settings blocks for other kinds are rejected. |
| `provider.<kind>.model` | No | Model identifier passed to Paseo. |
| `provider.<kind>.thinking` | No | Thinking level passed to Paseo. |
| `provider.<kind>.mode` | No | Permission mode passed to Paseo. Codex dispatch defaults to `auto-review`. |
| `prompt` | No | Standing instructions combined with stage guidance. |

For example, `kind: codex`, `name: isodev-codex` and a `codex` settings block launch Paseo's `isodev-codex` provider with Codex settings. Codex's default `auto-review` mode lets eligible execution approvals be handled automatically.

Model, thinking, and mode values depend on the configured Paseo provider. Agency does not define a fixed model catalog. Dispatch flags override launch settings; later handoffs use each named agent's configured provider. Resumed sessions keep their existing runtime settings.

## Project lead

| Field under `spec.lead` | Required | Meaning |
| --- | --- | --- |
| `agent` | Yes | Reference to an agent in `spec.agents` that no stage or reviewer uses. |
| `prompt` | No | Project-specific lead instructions, added to the named agent's standing prompt. |

A lead requires `spec.agentRuntime.type: paseo`. It runs in the project's main directory, while dispatched workers use ticket worktrees. Start it explicitly with `agency project lead start PROJECT`; apply alone does not launch it.

Removing `spec.lead` or changing `lead.agent` ends the current session and invalidates its credential on subsequent requests. Other prompt/provider changes take effect on the next session; use `agency project lead start PROJECT --replace` to pick them up. See [Project leads](/guides/project-leads.md) for a complete example and collaboration commands.

## Retros

```yaml
spec:
  retro:
    enabled: true
    notifyLead: true
    prompt: |
      Also say whether the design document template fit this ticket.
```

| Field under `spec.retro` | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | Ask each stage agent of a ticket for a retro when the ticket reaches `done`. |
| `prompt` | empty | Extra instructions appended to Agency's built-in retro prompt under "Project instructions for this retro:". |
| `notifyLead` | `false` | Send the project lead a notice in its thread when retros are recorded, batched by `AGENCY_SERVER_RETRO_NOTIFY_DELAY`. Requires `spec.lead`. With `false`, retros are still recorded and the lead reads them when the admin asks. |

Without `spec.retro`, or with `enabled: false`, nothing changes: no agent is asked. `enabled: true` requires `spec.agentRuntime.type: paseo`, like `spec.lead`. `spec.retro` with `enabled: false` and a `prompt` is valid and does nothing. Turning it off later does not cancel requests that are already queued; archiving the ticket does. `notifyLead` is independent of `enabled`: it covers every retro recorded in the project, including those submitted with `agency ticket retro submit` when `enabled` is false, so `notifyLead: true` without `enabled` is valid. It does need `spec.lead`; applying it without one is rejected. **Behavior change:** projects used to notify the lead of every retro; add `notifyLead: true` to keep that. Setting it to `false` or removing it cancels notices that are still queued; they are not delivered. See [Collect retros automatically](/guides/workflows.md#collect-retros-automatically) for what the agents are asked and how failures are handled.

## Workflows and stages

| Field | Required | Meaning |
| --- | --- | --- |
| `spec.workflows.<name>.stages` | Yes | Nonempty ordered list of working stages. |
| `stages[].name` | Yes | Unique working stage name. |
| `stages[].agent` | No | Reference to a defined agent. A stage without an agent can be operated manually. |
| `stages[].prompt` | No | Stage instructions; YAML `|` supports multiline text. |
| `stages[].verification` | No | Requirements for leaving a regular stage; cannot be combined with `pullRequest`. |
| `stages[].pullRequest` | No | Watch a GitHub PR until a human merges it; see below. |

New tickets start in `backlog`, then advance through the list to `done`. Do not supply `initialStage`, `startStage`, `transitions`, or `terminal`; Agency derives the route. Verification on a stage applies to its outgoing transition.

## Command checks

| Field under `stages[].verification` | Required | Meaning |
| --- | --- | --- |
| `execution` | For command checks and review | `worker-workspace`. Other modes are rejected. May be omitted for gates and attachment checks alone. |
| `checks` | No | Up to 16 checks; names must be unique in this list. |
| `checks[].name` | Yes | Check identifier. |
| `checks[].kind` | Yes | `command` or `attachment` (see [Attachment checks](#attachment-checks)). |
| `checks[].command.run` | Yes | Nonblank shell command executed in the worker workspace. It is typed into a Paseo terminal, so it is limited to about 2 KB (less with many single quotes); apply refuses a longer one. Put longer scripts in the repository and run them. |
| `checks[].command.workingDirectory` | No | Relative directory inside the workspace; defaults to workspace root. Absolute paths and paths escaping through `..` are rejected. |
| `checks[].command.timeout` | No | Positive Go duration, at most `30m`; default `10m`. Examples: `30s`, `5m`, `1m30s`. |
| (all checks of a stage) | — | The timeouts of a stage's checks, defaults included, may add up to at most `2h`; a longer total is rejected when the project is applied. Agency allows the checks' timeouts plus 5 minutes for the work around them (workspace lookup, Git snapshot, gates), so a check is never cut off before its own timeout. `agency ticket transition` and the transition API request block for as long as the checks run, up to about 2h 5m. Verification does not depend on that request: if the client disconnects (for example an agent's shell tool times out), the attempt still runs to completion and its outcome is applied. The ticket's agent can repeat `agency ticket transition` while the attempt runs to wait for its result; check `agency ticket show` for the outcome. A server restart or shutdown during verification records the attempt as failed ("request the transition again"). |

```yaml
verification:
  execution: worker-workspace
  checks:
    - name: tests
      kind: command
      command:
        run: mise run test
        workingDirectory: .
        timeout: 10m
```

Checks require an assigned worker workspace and run through Paseo, not in the Agency server checkout. Use commands appropriate for the target repository.

## Attachment checks

An attachment check requires evidence, such as a [QA video](/guides/qa-evidence.md), before the stage can be left. It shares the `checks` list, its limit of 16 and the unique names with command checks.

| Field under `checks[]` | Required | Meaning |
| --- | --- | --- |
| `kind` | Yes | `attachment`. |
| `attachment.types` | Yes | One to eight media types, each `type/subtype` or `type/*`, compared case-insensitively and without parameters. `command` is not allowed on an attachment check, and `attachment` is not allowed on a command check. |

```yaml
verification:
  checks:
    - name: qa-video
      kind: attachment
      attachment:
        types: [video/webm, video/mp4]
```

The check passes when the ticket has at least one attachment of one of the types that was uploaded while the ticket was in the stage being left; the uploader doesn't matter. It needs no `execution` and no workspace, adds nothing to the `2h` timeout total and always runs before the stage's command checks, even when they are skipped after an approved review. The first failing check stops the attempt.

## Agent review

| Field under `verification.review` | Required | Meaning |
| --- | --- | --- |
| `maxRounds` | No | Reviewer verdict limit before escalation; default 3, maximum 10. Omitted or zero selects the default; explicit positive values are 1–10. |
| `reviewers` | Yes | Exactly one reviewer in the current implementation. |
| `reviewers[].name` | Yes | Review requirement identifier. |
| `reviewers[].agent` | Yes | Defined named agent, different from the stage's agent. |
| `reviewers[].prompt` | No | Instructions for this review requirement. |

Review requires `execution: worker-workspace` and a stage with an `agent`. Workers commit changes before requesting review. The reviewer inspects committed work and does not modify the repository. Review runs after attachment and command checks and before human gates.

## Human gates

| Field under `verification` | Required | Meaning |
| --- | --- | --- |
| `gates` | No | Up to 16 human gates, all requiring acceptance. |
| `gates[].name` | Yes | Gate identifier, unique in the gate list. |

```yaml
verification:
  gates:
    - name: human-acceptance
```

A stage with only gates needs no command execution and no workspace. A pending gate is created only after earlier verification succeeds. Accept with `agency ticket accept ID`, or specify `--approval APPROVAL_ID` for an exact gate. Acceptance wakes the agent to retry; it does not advance the ticket.

## Pull request stages

A `pullRequest` block makes the stage agent open and maintain a PR until a human merges it. It is a stage, separate from command checks and Agency agent review. See [the pull request guide](/guides/pull-requests.md).

| Field under `stages[].pullRequest` | Required | Meaning |
| --- | --- | --- |
| `maxRounds` | No | Maximum agent wake-up rounds before admin escalation. Defaults to 20; positive values are 1–100. Omitted or zero selects the default. |
| `requireUpToDate` | No | When `true`, the PR is ready to merge only when its branch contains the current head of its base branch, whether or not GitHub requires it. When the branch is behind, Agency wakes the agent to merge the base, then runs the previous stage's command checks on the result before it accepts the round. Defaults to `false`: only GitHub's own `BEHIND` state wakes the agent. |

```yaml
- name: pull-request
  agent: developer
  prompt: Open the PR using the repository template and address review feedback.
  pullRequest:
    maxRounds: 20
    requireUpToDate: true   # optional; default false
```

This is a stage-list fragment. The project must declare `spec.repository` on `github.com`, a Paseo `agentRuntime`, and the referenced agent. At most one PR stage is allowed per workflow. A PR stage cannot have nonempty `verification`; put checks, agent review, and human gates on earlier stages. Draft status, labels, and reviewers belong in the agent's prompt rather than YAML fields. The dispatch base determines the PR's target branch; no `base` field is supported here.

Applying YAML does not contact GitHub. A missing server token or `gh` executable is reported when starting the watch. An empty `pullRequest: {}` enables the stage with defaults.

`requireUpToDate` must be a boolean. It takes effect at the next poll of existing watches, like `maxRounds`: turning it off makes a PR that was only behind by Agency's measure ready again, and an update round that is already open stays open until the agent submits it. A previous stage without command checks is allowed; the update then only has to contain the base. See [Keep the branch up to date](/guides/pull-requests.md#keep-the-branch-up-to-date).

## Migration from earlier documents

Every newly applied Project now requires `spec.repository`, including manual workflows. Existing stored configurations can infer it from a stored `remote:HOST/OWNER/NAME` project key; stored projects without such a key retain compatibility but need an explicit repository on their next apply. Add the repository to your versioned YAML before reapplying. Provider settings belong to `spec.agents[].provider`, not `agentRuntime.paseo`.

## Apply and replacement

```sh
agency apply -f project.yaml
agency apply -f project.yaml -o json
agency project show my-project
```

Apply replaces the definition identified by `metadata.project`, without restarting the server; it is not a field merge. An unchanged normalized definition returns `changed: false`, so changes to formatting or comments alone are no-ops. `project show` prints the applied definition, including every prompt and check, in a fenced YAML block.

Existing tickets use the latest definition but keep their current stage; changing the first stage updates the guidance of backlog tickets. Removing a workflow or stage that tickets occupy is rejected with `409` and leaves the definition unchanged; unoccupied stages and workflows can be removed. Inspect and migrate affected work before removing those definitions.

Changes can invalidate pending verification, reviews, or approvals tied to the previous workflow digest. Existing PR watches survive digest changes while their stage remains a PR stage; updated PR configuration takes effect on observation. Version and review your YAML alongside the repository. A successful apply validates the document; it does not establish that the selected Paseo project, provider, commands, or model are available at runtime.
