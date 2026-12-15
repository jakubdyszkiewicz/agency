---
title: Agency UI
weight: 5
---

The Agency UI is a [Paseo](https://paseo.sh) plugin that shows live tickets from an Agency server and lets you act on them: create and dispatch tickets, open agent threads, accept stages, decide escalated review findings, answer questions and archive finished work. It talks to the server over HTTP with an admin token, like the CLI, and never touches the database.

## Install

Install the plugin into the Paseo daemon on this machine:

```sh
mise run ui:install          # the plugin's dependencies
mise run local:ui:install    # build it into ~/.local/share/agency/ui and install it in Paseo
```

`local:ui:install` uses the `paseo` you run outside the repository (found with `mise -C "$HOME" which paseo`, then `PATH`), even if the repository pins another Node. Set `PASEO_BIN_DIR` to the directory containing `paseo` to override it. Run it again after updating Agency to reload the plugin.

Paseo 0.19 and later asks once per host before it runs a plugin's code: the first time you open Agency UI it shows **Allow plugin in this app?** with the plugin and the host. Choose **Allow** to continue; the answer is stored in that browser or app. The approval is per Paseo app, so each browser, desktop app or device asks once. To skip the prompt for all plugins, turn it off in Paseo's **Settings > General** (it is a client setting, not a daemon one). Only allow plugins you trust: they run unsandboxed in Paseo and can reach your connected hosts.

Open **Agency UI** in Paseo's sidebar, or use **Open Agency UI** in a workspace's Command Center to open it in a tab.

## Connect to a server

Open **Agency settings**, enter the Agency server URL and an admin token, and press **Connect**. When the UI cannot reach its server, the connection form is shown in its place.

- **Where requests come from.** The Paseo daemon makes the HTTP requests, so the address must be reachable from the daemon machine. It defaults to `http://127.0.0.1:8080`.
- **Where settings live.** The URL, token and dispatch base branch are saved per Paseo host in Paseo's plugin settings and shared between the UI's surfaces and authorized clients. Anyone with access to those settings can obtain the token; protect them, and use HTTPS when the connection crosses an untrusted network.
- **Switching servers.** Changing the URL clears the token field, so credentials are not sent to a different server by accident. It also clears the selected ticket and filters and does not reuse data from the previous server.

Issue a token with `agency token issue --name ui` on the server host; see [Credentials](/guides/operations.md#credentials).

## Views

Choose what to show with the project selector in the header:

- **All projects** shows work in progress across every project, grouped by the ticket status Agency reports. Tickets that need a person are listed first under **Needs your attention**: a stage waiting for acceptance, an agent waiting for input or permission, and a failed handoff, wake-up or agent session. The rest appear under **Agents working**, newest first. Each row shows the project and workflow, the title, a progress bar through the workflow's stages with the current stage, and the last update. Project tiles summarize active, backlog and done counts; select one to open it.
- **A project** lists that project's tickets in the same rows, showing the workflow instead of the project, grouped into Needs your attention, Agents working, Backlog, Done and Archived. Select a section heading to collapse or expand it; Archived starts collapsed and loads archived tickets when expanded. Filter to a single workflow when a project has several. Done shows the five most recent tickets; expand it to see all.

Each row ends with one icon action, named on hover: **Dispatch agent** for backlog, **Open agent thread** while active, and **Archive** when done. Tickets in an agent review show a `Review 2/3` badge (round and maximum rounds). Search filters the current view.

The selected project and open ticket are part of the URL (`…/plugin/agency-ui/surface/board?param.project=<name>&param.ticket=<id>`), so reloading or sharing the link reopens them; without parameters the UI opens All projects.

The UI refreshes every five seconds and has a manual refresh. Connection errors are shown explicitly; when refreshing the same server fails, the last snapshot is kept and marked stale.

## Workspace badges

Every dispatched ticket runs in its own Paseo workspace. The plugin adds two badges to that workspace's row in the Paseo sidebar: the ticket and its stage (`#51 design`) and its state (`working`, `needs you`, …). Other workspaces show nothing.

![A Paseo sidebar row with the badges "#1 implement" and "needs you"](/images/ui-workspace-badges.png)

| State badge | Tone | Means |
| --- | --- | --- |
| `needs you` | warning | A stage waits for your acceptance, an escalated review or pull request needs your decision, a ready pull request waits for merge, or an agent asks a question or needs permission |
| `failed` | danger | A handoff, wake-up or agent session failed |
| `working` | info | An agent works on the stage. `checks running`, `review 2/3` and `round 2/5` refine it |
| `asked lead` | muted | A question waits for the project lead |
| `CI 5/7`, `watching PR` | muted | Agency waits for the pull request's checks or reviewers |
| `backlog` | muted | The ticket is claimed but not started |
| `done` | success | The ticket is finished; the ticket badge shows only `#51` |

The badges use the same status as the board and refresh with it, every five seconds while the Paseo app is focused, whether or not the board is open. All rows share one board read per refresh. When the Agency server cannot be reached or rejects the token, the badges disappear without an error, and the plugin retries every 30 seconds; open the board to see the connection error. Archived tickets show no badge, because archiving a ticket archives its workspace. A ticket moved to another workspace by `agency ticket claim --workspace-id` shows its badges only on the new one.

Hide the badges with the sidebar's **Show** menu, item **Agency ticket**. Badges cannot be clicked: pressing the row opens the workspace, and the board opens the ticket. They need Paseo 0.16 or later. The plugin is tested against Paseo 0.21.

## Ticket details

Open a ticket to see its details; click outside them or press Escape to close them. The header shows the project, workflow, ticket number, a **Copy link** action and every workflow stage, with the current one marked. Select a stage to switch the details to it; they open on the current stage. While the current stage is shown, a banner explains anything that needs you.

The main column shows the description and, for the selected stage:

- **Review**: status, round, whose turn it is, the base and head commits and Git range, and every finding with its severity, location, status and thread. Earlier or canceled reviews are listed as history.
- **Checks**: every transition attempt from that stage, newest first, each check with its status, duration and output. Failed checks open automatically.
- **Gates**, **Files** and the **agent instructions**. Agents add files with `agency ticket attachment upload`; they appear under the stage they were recorded for. Open one for a full-window preview; the arrow keys move between attachments. A video (`video/webm` or `video/mp4`) plays in the preview with play, pause and a seekable timeline, and the Markdown file with the same base name from the same stage is shown under it as "How to test". See [QA videos](/guides/qa-evidence.md#watch-it-in-the-agency-ui). The Paseo phone app can't play videos; its rows say to use the desktop app or a browser.
- **Conversation**: every question with its answer and who answered, and every message with its sender and delivery status. Admins can message the ticket's current worker from here, optionally interrupting its running turn.

Below the stage panel, **Retros** lists the ticket's retros and retro requests, and **Trace** shows everything Agency did for the ticket (see [Ticket traces](/guides/ticket-traces.md#on-the-board)).

The side panel has the main action, the ticket status, timestamps and every agent that worked on the ticket; the current agent shows its latest Paseo state, such as running or idle 4m. Named sessions link to both the current and previous agents, and automatic handoffs show their delivery status and errors.

## Create and dispatch

Use **New ticket** to choose a workflow (and a project, from All projects) and enter a title and description. The ticket starts in backlog.

Unclaimed backlog tickets have **Dispatch agent** on their rows and in their details. The server creates a new Paseo worktree agent with the provider, model, thinking and mode from the applied workflow, and links its thread to the ticket; the button then becomes **Open agent thread**. Set the dispatch base branch (`main` by default) in Agency settings. Dispatch returns after launch without waiting for the agent; provider execution approvals still happen in the agent thread.

Creation and dispatch are never retried automatically. If a connection is lost, refresh before trying again: the action may already have succeeded. The server's dispatch reservation prevents duplicate launches across clients, and unconfirmed launches stay reserved while Agency reconciles them with Paseo.

**Open agent thread** opens the conversation on the recorded Paseo host, including for completed tickets. Offline or unknown hosts show an unavailable action.

## Decide what needs you

- **Accept a stage.** When a transition passes its checks and reaches a human gate, the ticket shows **Waiting for your acceptance**, and its details offer **Accept stage** for that exact request. Acceptance is saved before the server queues a message to wake the worker; it does not move the ticket. The worker retries its transition and the server runs the checks again. Accepted gates show wake-up delivery; **Retry wake-up** retries delivery without another decision. See [Human approval](/guides/workflows.md#human-acceptance).
- **Decide escalated findings.** Each escalated review finding offers **Dismiss** and **Uphold** with an optional message, and the same two actions apply to all escalated findings at once. Dismissing everything approves the review; upholding a finding gives the stage agent one more round.
- **Answer questions.** Questions that wait for you appear under Needs your attention with an **Answer** form: questions the project lead escalated, and questions asked while no lead runs. A worker waiting for the lead is listed under **Waiting for the project lead**.
- **Project lead.** A project with `spec.lead` shows a **Project lead** bar with the lead's status, **Open lead thread**, and **Start lead**, **Replace lead** and **Stop lead**. See [Project leads](/guides/project-leads.md).
- **Retros.** With `spec.retro.enabled`, the Retros section shows each asked agent with its request state and **Ask again** while a request failed. The project view also has a **Retros** section listing every retro of the project, newest first.

## Archive and delete

Completed tickets have **Archive**. Any other ticket can be archived from its details after a confirmation. The server archives the ticket, then its Paseo workspace and sessions; a failed workspace cleanup is reported, and so is a worktree that Paseo kept because it has uncommitted changes, while the ticket stays archived, and `agency ticket archive ID` retries it. While a done ticket's retros are still being collected, Archive reads "Collecting retros (N pending)"; the details offer **Archive anyway**, which discards the outstanding requests.

Archived tickets stay readable with their history. An archived ticket's details offer **Delete ticket**, which permanently removes it with its history and files.

Manual stage transitions remain CLI operations.

## Requirements

The plugin requires Paseo 0.16 and an Agency server of the same version; an older server without `GET /api/v1/board` shows an update message. Its browser tests are described in [UI browser tests](/contributing/ui-browser-tests.md).
