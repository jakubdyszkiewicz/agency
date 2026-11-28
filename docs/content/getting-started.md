---
title: Quick start
weight: 2
aliases:
  - /getting-started/
---

This page takes one ticket from creation to `done` with one agent. You need [Agency installed](/installation.md), a Paseo daemon (0.15.0 or later) with your Git repository registered as a project and a provider configured, and `agency` on the PATH of the machine where Paseo runs the agents.

## Start the server

Generate a signing key and run the server in one terminal. Keep the key: it signs every token.

```sh
export AGENCY_SIGNING_KEY="$(openssl rand -hex 32)"
agency serve
```

The server listens on `http://127.0.0.1:8080` and stores `agency.db` in the current directory. The Paseo daemon is found at `AGENCY_SERVER_PASEO_HOST`; the server does not need the `paseo` CLI. When agents run on another machine or in containers, set `AGENCY_SERVER_ADVERTISED_URL` to an address they can reach. See [environment variables](/reference/environment.md).

In another terminal, with the same key, issue an admin token:

```sh
export AGENCY_TOKEN="$(agency token issue --name operator)"
export AGENCY_SERVER=http://127.0.0.1:8080
```

## Describe a workflow

Save this as `project.yaml`, replacing `repository` with `HOST/OWNER/NAME` of your repository:

```yaml
apiVersion: agency/v1
kind: Project
metadata:
  project: hello
spec:
  repository: github.com/example/project
  agentRuntime:
    type: paseo
  agents:
    - name: developer
      provider:
        kind: codex
        codex: {}
      prompt: Follow AGENTS.md. When Agency returns next_action yield, end your turn.
  workflows:
    task:
      stages:
        - name: implement
          agent: developer
          prompt: Implement the task and commit it.
```

Agency infers the Paseo project key as `remote:` plus the repository; set `spec.agentRuntime.paseo.projectKey` only if Paseo uses another key.

```sh
agency apply -f project.yaml
```

## Run a ticket

Create a ticket and dispatch it. Use the ID the first command prints.

```sh
agency ticket create --project hello --workflow task --title "Add a README badge"
agency ticket dispatch 1
```

Dispatch creates a Git worktree, launches the developer in it and moves the ticket into `implement`. It returns without waiting. Follow the work with:

```sh
agency ticket show 1
```

The status reads `working` while the agent works. When it finishes, the agent runs `agency ticket transition 1`, the ticket reaches `done` and `ticket show` says so. The agent's thread is in Paseo, and `agency ticket trace 1` lists everything Agency did.

## Where next

Your workflow does nothing beyond running an agent. Add what you need, one feature at a time:

| To… | Read |
| --- | --- |
| Run tests before a stage can end | [Stage checks](/features/stage-checks.md) |
| Have a second agent review the work | [Agent review](/features/agent-review.md) |
| Wait for your approval | [Human approval](/features/human-approval.md) |
| Carry the work to a merged PR | [Pull request babysitting](/features/pull-requests.md) |
| See the board in Paseo | [Agency UI](/features/agency-ui.md) |
| Build all of this into one workflow | [Design a workflow](/guides/design-a-workflow.md) |

Without Paseo you can still try the mechanics: leave out `agentRuntime`, `agents` and the stage's `agent` (keep `repository`, which is always required), create a ticket and move it with `agency ticket transition 1` yourself.
