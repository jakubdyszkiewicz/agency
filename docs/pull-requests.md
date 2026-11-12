# Pull request stages

A pull request stage keeps an agent responsible for a GitHub PR until a human merges it. AWF watches GitHub with read-only access and wakes the agent only when there is actionable work. The ticket stays in that stage during CI, review, fixes, and escalation.

![PR lifecycle: agent opens the PR, AWF watches GitHub, actionable feedback wakes the agent for another round, escalation requires an admin, and a human merge advances the ticket.](diagrams/pull-request.svg)

## Configure the project

Start from the [complete PR workflow example](../examples/awf-workflow-pull-request.yaml). Set `spec.repository` to your repository and adapt the agent and test commands. A minimal complete project is:

```yaml
apiVersion: awf/v1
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
        Follow AGENTS.md. End your turn when AWF returns next_action: yield.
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

Each workflow may contain one PR stage. It requires an agent, a Paseo runtime, and a `github.com` repository. It cannot combine `pullRequest` with nonempty `verification`; put command checks, AWF agent review, and human gates on an earlier stage. `maxRounds` defaults to 20 and accepts 1–100; it limits how often AWF wakes the agent before asking an admin. See [Project YAML](project-yaml.md) for validation details.

The agent controls draft status, requested reviewers, and labels using `gh`; describe those choices in its prompt. The PR targets the branch used by `ticket dispatch --base` (default `main`). Branch forms such as `origin/main` normalize to `main`. When dispatched from a tag or commit, AWF accepts any PR base and asks the agent to use the repository's default branch.

## Configure two sets of credentials

The AWF server needs `gh` on PATH and `AWF_SERVER_GITHUB_TOKEN` or `AWF_SERVER_GITHUB_TOKEN_FILE` with read-only access to the relevant repositories. For a fine-grained token, grant these repository permissions:

| Permission | Access |
| --- | --- |
| Metadata | Read |
| Pull requests | Read |
| Issues | Read |
| Checks | Read |
| Commit statuses | Read |
| Actions | Read |
| Contents | Read |

The server uses that token for its own `gh` observations, independently of a saved host login. For a persistent local service, set it in `~/.config/awf/server.env` and restart AWF. A successful apply does not test GitHub access; missing credentials or `gh` block the first watch with an error.

The agent needs its own bot credentials and `gh`/`git` in its runtime environment. Its account needs permission to push branches, open PRs, reply to feedback, and rerun workflows. Configure the repository's rules to require approval and prevent the bot from merging or bypassing base-branch protection. AWF does not configure the agent's GitHub credentials. It never posts, pushes, or merges on GitHub.

## Open a PR and submit rounds

After dispatch, the agent implements the task and enters the PR stage. It pushes its branch and opens the PR with `gh`, then runs:

```sh
awf ticket transition 42
```

Replace `42` with the ticket's ID. AWF discovers the PR for the ticket branch, checks the head and base, and records a durable watch. Once told to yield, the agent ends its turn.

AWF polls on `AWF_SERVER_GITHUB_POLL_INTERVAL` (default `60s`, at most `15m`; every poll spends GitHub rate limit), processing watches in batches of up to 20. It wakes the agent for failed checks, unanswered review threads/comments, conflicts, a branch behind its base, or a push by someone else. Between rounds, an idle agent is expected.

On wake-up, the agent reads `awf ticket show 42` for the current round's items and conditions. Item labels identify review threads (`T1`), conversation comments or review bodies (`C1`), and failed checks (`K1`). It handles them with `gh` and `git`, then calls `ticket transition` again to submit the round. AWF checks that the worktree is clean, the head is pushed, history was not rewritten, and every item has an answer or a new commit.

Merge the base branch into the ticket branch when needed. Do not rebase or force-push. Review threads count regardless of author; conversation comments and review bodies from GitHub App `Bot` authors are ignored. GitHub review activity is separate from AWF's configured agent-review verification.

## Read status and merge

| Ticket status | PR meaning |
| --- | --- |
| `working` | Agent handles a round or a wake-up is pending. |
| `awaiting_external` | Waiting on CI, reviewers, a thread response, or GitHub mergeability. |
| `awaiting_gate` | PR is ready for human merge, or the watch is escalated. |
| `awaiting_input` | PR closed without merging. |
| `failed` | Repeated observation failures, or a runtime/delivery failure. |

When the PR is ready, a human merges it on GitHub. AWF observes the merge and moves the ticket to its next stage, or to `done` if this was the last stage. When the merge finishes the ticket and [`spec.retro.enabled`](project-yaml.md#retros) is set, the stage agent gets one message that carries both the merge notice and the retro request, instead of the "stop working" notification followed by a second message. A green check or an approval alone does not move the ticket. `ticket accept` is for AWF human gates; it does not merge PRs or resume an escalated watch.

The board and `ticket show` expose PR state, round budget, checks, feedback, readiness, and observation errors. The [API reference](api.md) includes list/detail, escalation, and resume endpoints for watches.

## Escalate and resume

A stage agent that cannot make progress stops and asks an admin:

```sh
awf ticket pr escalate 42 -m "CI also fails on the base branch; needs investigation."
```

The agent ends its turn. Exhausting the round budget also escalates. An admin investigates and resumes with a token carrying `guards:approve`:

```sh
awf ticket pr resume 42 --rounds 3 -m "The CI outage is resolved; retry the failing checks."
```

`--rounds` grants extra rounds. When omitted after the budget is exhausted, it grants one. Resuming a watch polls it again and opens a round when there is work; it does not merge the PR. See the generated [CLI reference](cli.md) for flags and output formats.

## Closed PRs and recovery

A PR closed without merging stops agent wake-ups and leaves the ticket `awaiting_input`. An operator can:

- Reopen the PR on GitHub and let AWF observe it.
- Run `awf ticket pr resume 42 -m "Use a different approach and open a new PR."` to end the closed watch and wake the stage agent to start over with fresh rounds.
- Archive the ticket to stop work.
- Run `awf ticket transition 42` as an admin to advance without a merge, only when no PR is open.

Archiving ends the watch without modifying the GitHub PR. Observation failures retry with exponential backoff; after five consecutive failures the ticket reports `failed` until polling recovers. Fix the observer's token or connectivity rather than opening duplicate PRs. Watches survive server restarts.
