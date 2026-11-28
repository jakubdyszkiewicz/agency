---
title: Concepts
weight: 3
---

Agency has a handful of building blocks. This page names them; the [features](/features/_index.md) build on them.

![A ticket moves backlog, design, implement, test, done. The developer continues from design into implement, then hands off to the tester in the same worktree.](/diagrams/workflow.svg)

## Project

A project is one applied Project YAML document, identified by `metadata.project`. It names a repository, the agents, and one or more workflows. Applying the same document again changes nothing; applying a new one replaces the workflows and prompts that tickets read.

Used by: [Project YAML](/reference/project-yaml.md), [Project lead](/features/project-lead.md), [Retros](/features/retros.md).

## Workflow and stage

A workflow is an ordered list of stages. Each stage can name an agent, carry a prompt, and say what must hold before a ticket leaves it. Agency adds `backlog` before the first stage and a terminal `done` after the last. Workflows are sequential: there is no branching and no moving backwards.

Used by: [Stage checks](/features/stage-checks.md), [Agent review](/features/agent-review.md), [Human approval](/features/human-approval.md), [Pull request babysitting](/features/pull-requests.md).

## Ticket

A ticket is a unit of work with a permanent numeric ID, a title, a description, a project, a workflow and a current stage. Its status says what is happening now (working, waiting for a person, failed) and is derived on every read, with a reason. A ticket's trace records everything Agency did for it.

Used by: [Ticket traces](/features/ticket-traces.md), [Agency UI](/features/agency-ui.md).

## Agent

An agent is a named definition in the project: a provider and an optional standing prompt. Providers are Codex, Claude Code and OpenCode, plus a mock provider for development, and run through [Paseo](https://paseo.sh), which owns agent sessions, Git worktrees and terminals. A stage references an agent by name and adds its own prompt. A reviewer or a project lead is also a named agent.

Used by: [Agent review](/features/agent-review.md), [Project lead](/features/project-lead.md).

## Workspace

Dispatching a ticket creates a Git worktree and launches an agent in it. That worktree is the ticket's workspace for its whole life: every stage, check and handoff happens in it, so the next agent sees exactly what the previous one committed. Archiving the ticket archives the workspace.

Used by: [Stage checks](/features/stage-checks.md) (they run in the workspace), [Pull request babysitting](/features/pull-requests.md).

## Transition and handoff

A transition moves a ticket to the next stage and is how an agent says "I'm done". Leaving a stage runs its verification first, in order: command checks, agent review, human gates. When the next stage belongs to the same agent, its session continues. When it belongs to another agent, Agency records a durable handoff, launches or resumes that agent's session in the same workspace and tells the outgoing agent to yield: end its turn.

Used by: [Stage checks](/features/stage-checks.md), [Human approval](/features/human-approval.md).

## Admin and agent tokens

The server is the only writer. Every client sends a bearer token signed with the server's key:

| Token | Held by | Can |
| --- | --- | --- |
| Admin | You, the CLI, the UI | Apply projects, dispatch, accept gates and, with the right scopes, everything else. |
| Agent | One worker, bound to its ticket and current session | Act on its own ticket only: transition, question, review answers. It stops working after a handoff. |
| Lead | A project lead, bound to its project | Groom and dispatch tickets of its project; no approvals or configuration. |

Approvals, review decisions and configuration always stay with an admin.

Used by: [Run Agency in production](/guides/operations.md#credentials), [HTTP API](/reference/api.md).
