---
title: Agency UI
weight: 8
aliases:
  - /guides/ui/
---

The Agency UI is a [Paseo](https://paseo.sh) plugin: a live board of your tickets from an Agency server, where you can also act on them. Use it to see what needs you, and to dispatch, accept, answer and archive without leaving Paseo. It talks to the server over HTTP with an admin token, like the CLI, and never touches the database.

## How it works

The UI refreshes every five seconds and has a manual refresh. When refreshing the same server fails, the last snapshot stays and is marked stale.

**Views.** The project selector in the header chooses:

- **All projects**: work in progress across projects, grouped by status. **Needs your attention** comes first: a stage waiting for acceptance, an agent waiting for input or permission, a failed handoff, wake-up or session, and questions for you. The rest is under **Agents working**. Rows show a progress bar through the workflow's stages; project tiles summarize active, backlog and done counts.
- **A project**: the same rows grouped into Needs your attention, Agents working, Backlog, Done and Archived (collapsed, loaded when expanded), filterable by workflow. A **Project lead** bar shows the lead and offers **Start lead**, **Replace lead**, **Stop lead** and **Open lead thread**. A collapsed **Retros** section lists the project's retros.

The selected project and ticket are in the URL, so a link reopens them. Each row has one icon action: **Dispatch agent** (backlog), **Open agent thread** (active) or **Archive** (done). Reviews show a `Review 2/3` badge.

**Ticket details.** Select a stage to see its:

| Section | Shows |
| --- | --- |
| Review | Status, round, whose turn, commits and every finding with its thread; earlier reviews as history. |
| Checks | Every attempt, each check's status, duration and output; failed checks open themselves. |
| Gates, Files | Pending and accepted gates; attachments with full-window preview. Videos play inline with the steps under "How to test" ([QA videos](/features/human-approval.md#attachments-and-qa-videos)). |
| Conversation | Questions with answers and messages with delivery status; admins can message the current worker, optionally interrupting. |
| Retros, Trace | Retro requests and retros; everything Agency did for the ticket. |

The side panel shows the status, timestamps and every agent that worked on the ticket with its Paseo state, and links to their threads.

**Workspace badges.** Every dispatched ticket runs in its own Paseo workspace, and the plugin adds two badges to that row in Paseo's sidebar: the ticket and stage (`#51 design`) and its state. Other workspaces show nothing.

![A Paseo sidebar row with the badges "#1 implement" and "needs you"](/images/ui-workspace-badges.png)

| State badge | Means |
| --- | --- |
| `needs you` | Waiting for your acceptance, an escalated review or PR, a PR ready to merge, or an agent's question or permission request. |
| `failed` | A handoff, wake-up or agent session failed. |
| `working` | An agent works; `checks running`, `review 2/3` and `round 2/5` refine it. |
| `asked lead` | A question waits for the project lead. |
| `CI 5/7`, `watching PR` | Waiting for the PR's checks or reviewers. |
| `backlog`, `done` | Claimed but not started; finished (the ticket badge shows only `#51`). |

The badges share the board's status and refresh with it every five seconds while Paseo is focused, whether or not the board is open. If the server is unreachable or rejects the token they disappear without an error. Archived tickets show none, because archiving removes the workspace. Hide them with the sidebar's **Show** menu, item **Agency ticket**. They cannot be clicked and need Paseo 0.16 or later.

**Acting.**

| Action | What happens |
| --- | --- |
| **New ticket** | Choose a workflow, a title and description; the ticket starts in backlog. |
| **Dispatch agent** | Creates the worktree agent from the applied workflow and links its thread. Returns without waiting; provider approvals happen in the agent thread. The base branch comes from Agency settings (`main`). |
| **Accept stage** | Accepts a [human gate](/features/human-approval.md); **Retry wake-up** redelivers. |
| **Dismiss / Uphold** | Decide escalated [review](/features/agent-review.md) findings, one or all. |
| **Answer** | Answer [questions](/features/project-lead.md) escalated to you or asked with no lead running. |
| **Ask again** | Retry a failed [retro](/features/retros.md) request. |
| **Archive**, **Archive anyway**, **Delete ticket** | Archive keeps history and cleans up the workspace (a worktree with uncommitted changes is kept and reported); **Archive anyway** discards outstanding retro requests; delete (archived tickets only) removes everything. |

Creation and dispatch are never retried automatically: after a lost connection, refresh before trying again. The server's dispatch reservation prevents duplicate launches. Stage transitions stay CLI operations.

**Trace.** The collapsed **Trace** section loads when expanded. It lists spans in start order with duration bars, an errors-only filter, **All / 24 h / 1 h** windows and a details panel; failed checks link to their output, reviews, PRs and agent threads. Up to 5,000 spans load at a time, with **Load more**. See [ticket traces](/features/ticket-traces.md).

## Configure

Install the plugin into the Paseo daemon on this machine:

```sh
mise run ui:install          # the plugin's dependencies
mise run local:ui:install    # build it and install it in Paseo
```

`local:ui:install` uses the `paseo` you run outside the repository; set `PASEO_BIN_DIR` to the directory containing `paseo` to override it. Run it again after updating Agency. Then open **Agency UI** in Paseo's sidebar (or **Open Agency UI** in a workspace's Command Center).

Paseo 0.19 and later asks once per app before it runs a plugin: the first time you open Agency UI it shows **Allow plugin in this app?**. Choose **Allow**; the answer is stored per browser, app or device (or turn the prompt off for all plugins in Paseo's **Settings > General**). Only allow plugins you trust.

Open **Agency settings**, enter the server URL and an admin token (`agency token issue --name ui`, see [credentials](/guides/operations.md#credentials)) and press **Connect**.

- The Paseo daemon makes the requests, so the URL must be reachable from the daemon's machine (default `http://127.0.0.1:8080`).
- URL, token and base branch are saved per Paseo host in plugin settings. Anyone with access to them can obtain the token; use HTTPS across untrusted networks.
- Changing the URL clears the token, selection and filters, so credentials are not sent to another server by accident.

There is no Project YAML for the UI.

## Use

The UI is the alternative to the commands used in the other features; each action above maps to a CLI command or API endpoint in the [CLI](/reference/cli.md) and [API](/reference/api.md) references.

## Limits

- Requires Paseo 0.16 (tested against 0.21) and an Agency server of the same version; an older server without `GET /api/v1/board` shows an update message.
- Manual stage transitions remain CLI operations.
- Refresh is polling every five seconds; there are no push updates.
- Browser tests of the plugin are described in [`plugins/paseo-agency-ui/e2e/README.md`](https://github.com/jakubdyszkiewicz/agency/blob/main/plugins/paseo-agency-ui/e2e/README.md).
