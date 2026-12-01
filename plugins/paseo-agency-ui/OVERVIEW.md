Agency UI shows live tickets from an Agency server. Open it from the Paseo sidebar
or as a workspace tab with the Open Agency UI command. Choose what to show with
the project selector in the board header:

- **All projects** shows work in progress across every project, grouped by the
  ticket status Agency reports. Tickets that need a person are listed first under
  Needs your attention. That covers a stage waiting for acceptance, an agent
  waiting for input or permission, and a failed handoff, wake-up or agent
  session. The rest appear under Agents working, newest first. Each row shows the project and workflow, the title, a
  progress bar through the workflow's stages with the current stage, and the
  last update.
  Project tiles summarize active, backlog and done counts; select one to open it.
- **A project** lists that project's tickets in the same rows, showing the
  workflow instead of the project, grouped into Needs your attention, Agents
  working, Backlog, Done and Archived. Select a section heading to collapse or
  expand it; Archived starts collapsed and loads archived tickets when expanded.
  Filter to a single workflow when a project has several. Done shows the five
  most recent tickets; expand it to see all.

Each row ends with one icon action, named on hover: Dispatch agent for backlog,
Open agent thread while active, and Archive when done. On wide layouts a row
fits on one line.

On the board screen the selected project and open ticket are part of the URL
(`…/plugin/agency-ui/surface/board?param.project=<name>&param.ticket=<id>`), so
reloading or sharing the link reopens them; without parameters the board opens
All projects. A linked archived ticket is found as well.

Search filters the current view. Open a ticket to see its details; click
outside them or press Escape to close them. The header shows the project,
workflow, ticket number, a Copy link action and every workflow stage, with the
current one marked. Select a stage in the stepper to switch the
details to it; they open on the current stage. While the current stage is
shown, a banner explains anything that needs you, such as a stage waiting for
acceptance, an agent waiting for input or permission, or an agent session that
stopped. The main column shows the description and the selected stage's
review (see below), checks (every transition attempt from that stage, newest first, each check with
its status, duration and output; failed checks open automatically), gates,
files and agent instructions. Each section can be collapsed; checks, gates and
files start expanded and are hidden when the stage has none. Agents add files
with the Agency CLI; the board shows them under the stage they were recorded for,
and files without a stage appear with the current stage.
Open an attachment for a full-window preview; the left and right
arrow keys move between attachments, and Escape closes the preview while the
ticket stays open. The side panel has the main action (Dispatch agent, Open agent
thread or Archive ticket), the ticket status, timestamps and every agent that
worked on the ticket. The current agent shows its latest Paseo state, such as
running or idle 4m.
The details read the ticket's verification history from Agency while open. This
requires an Agency server with `GET /api/v1/tickets/{id}/verifications`.

Use New ticket to choose a workflow (and a project, from All projects) and
enter a title and description. Tickets are created on the selected Agency server
and start in backlog.

Each dispatched ticket's workspace row in the Paseo sidebar shows two badges, the
ticket with its stage (`#51 design`) and its state (`working`, `needs you`,
`done`, …). They read the board's snapshot, so they refresh with it, and
disappear while the server cannot be reached. Hide them with the sidebar's Show
menu ("Agency ticket").

Tickets claimed by a Paseo agent include an Open agent thread action. It opens
the conversation on the recorded Paseo host, including for completed tickets.
Offline or unconfigured hosts show an unavailable action. Dispatch records the
association when it launches the agent.

Open Agency settings, enter the Agency server URL and press Connect. When the board
cannot reach its server, the connection form is shown in place of the board. The Paseo daemon makes
the HTTP request, so the address must be reachable from the daemon machine.
The chosen URL is saved per Paseo host and shared between the board's surfaces
and authorized clients. It defaults to http://127.0.0.1:8080.

Every workflow includes backlog; new tickets wait there until a dispatched
agent starts their workflow. Backlog, active, and completed counts are shown
separately. `agency ticket dispatch` launches the agent in a new worktree using the
Paseo project configured in the applied workflow.

Unclaimed backlog tickets include a Dispatch agent action on their cards and in
their details. The board asks the Agency server to create a new independent Paseo
worktree agent and link its thread to the ticket. Provider, model, thinking, and mode come from the applied workflow.
Codex workers use Auto-review (`auto-review`) when no mode override is configured.
The button changes to Open agent thread once the association is recorded.

Use Agency settings to set the dispatch base branch (main by default). The Agency server
needs access to the Paseo daemon. Settings are shared per Paseo host.
Dispatch returns after launch, without waiting for the agent to finish. Normal provider execution
approvals still apply in the agent thread.

Creation and dispatch are never automatically retried. If a connection is lost,
refresh the board before trying again: the action may already have succeeded.
The Agency server's dispatch reservation prevents duplicate agent launches across
clients. Unconfirmed launch outcomes remain reserved while Agency reconciles them with Paseo; the ticket shows them and can be archived.

The board refreshes every five seconds and supports manual refresh. It displays
empty stages and unassigned tickets. Connection errors are shown explicitly;
when refreshing the same server fails, any retained snapshot is marked stale.
Switching servers clears ticket selection and filters and does not reuse data
from the previous server.

When a transition passes command checks and reaches a human gate, its card shows
Waiting for your acceptance. Open the ticket to review it; its details include an
Accept stage button for that exact request.
Acceptance is saved on the selected Agency server before the server queues a message
to wake the assigned worker. The button does not move the ticket; the worker
retries its transition and the server runs the required checks again. Accepted
gates show wake-up delivery status. Failed deliveries remain accepted and are
retried by the server; Retry wake-up retries delivery without another decision.
Stale stage visits, workflow changes, and worker handoffs invalidate old gates.

Completed tickets have Archive ticket actions on their cards and in details.
While a done ticket's retros are still being collected (`retro_pending` on the
ticket: requests that are queued, being delivered or sent without an answer and
younger than `AGENCY_SERVER_RETRO_ARCHIVE_TIMEOUT`), Archive is disabled and reads
"Collecting retros (N pending)". The details offer Archive anyway, after a
confirmation, which archives with `force` and discards the outstanding requests.
Archive returns when the retros arrive, fail or time out.
Any other ticket can be archived from its details with Archive ticket, after a
confirmation, for example a backlog ticket you no longer want or an agent that
failed or is waiting on work you are abandoning. The server first archives the ticket, then archives its saved Paseo workspace
and all owned sessions, removing it from the active sidebar. Workspace cleanup
works even if the agent is already archived or missing. A missing or already
archived workspace does not block ticket archiving. Other runtime failures are
reported while the ticket remains archived; retry `agency ticket archive ID` to
retry workspace cleanup, including for tickets archived by earlier Agency versions.

Archived tickets are hidden by default. Expanding the Archived section shows them with archive
timestamps while keeping active/done counts separate. Archived records remain
readable, including their history, and cannot be transitioned or reassigned.
An archived ticket's details offer Delete ticket, which asks for confirmation and
then permanently removes the ticket with its history and files.

The Trace section below the stage panel (collapsed until opened) lists every
operation Agency performed for the ticket as a nested timeline: start time, name
and key attributes, status, duration and a bar. Errors and running spans open
by themselves, consecutive unchanged GitHub polls fold into one row that
expands, Errors only keeps failed spans and their ancestors, and window chips
narrow what is loaded, 5,000 spans at a time with Load more. It refreshes
every five seconds while open. Selecting a row shows all its attributes,
events, links and error; a check links to its output in Checks, and review,
pull request and agent spans link to those panels. A server with tracing
disabled shows a muted message. See the Ticket traces guide in the Agency docs.

Requires Paseo 0.16 or later, an Agency server with GET /api/v1/board support, and
an Agency server with server-side dispatch and access to the Paseo daemon. Manual
stage transitions remain CLI operations.

Named sessions appear in ticket details with links to both the current and previous
agents. Automatic stage handoffs show pending/failed status and delivery errors.
The outgoing worker yields immediately; Agency does not wait for an idle session.

### Authentication

Enter an Agency admin access token alongside the server URL in Agency settings and select Connect. The board stores the token in Paseo host plugin settings and sends it as a bearer token to the configured Agency server; anyone with access to those settings can obtain it. Changing the server URL clears the token field so credentials are not accidentally sent to a different server. Use HTTPS when the connection crosses an untrusted network.

Tickets in an agent review show a `Review 2/3` badge (round and maximum rounds)
on their rows. The ticket details show the selected stage's review: its status,
round, whose turn it is, the base and head commits and Git range, and every
finding with its severity, location, status and thread. Earlier or canceled
reviews of the stage, and reviews of other stages, are listed as history. When a
review is escalated the ticket needs your decision: each escalated finding offers
**Dismiss** and **Uphold** with an optional message, and the same two actions
apply to all escalated findings at once. Decisions use the board's admin
credential (`guards:approve`), like accepting a stage. Dismissing everything
approves the review; upholding a finding gives the stage agent one more round.

### Project lead, questions and messages

A project whose configuration has `spec.lead` shows a **Project lead** bar in its header: the lead's status (starting, working, idle, waiting for permission, or stopped), **Open lead thread** to groom features with it in Paseo, and **Start lead**, **Replace lead** and **Stop lead**. The lead runs in the project's main directory, is started only from here or the CLI, and is never started by applying a configuration. Projects without `spec.lead` show no lead UI at all. The actions use the board's admin credential and are never retried automatically; refresh before trying again.

A worker that asks the project lead a question has the status `awaiting_lead`. It needs no person, so it is listed under **Waiting for the project lead**, in the same calm style as waiting for CI. A question that waits for you appears under **Needs your attention** with an **Answer** form: questions the lead escalated, and questions asked while no lead is running (or in a project without a lead). Open questions can be answered too, which overrides the lead. The ticket details show the selected stage's **Conversation**: every question with its answer and who answered, and every message with the sender Agency recorded and its delivery status (pending, delivered, canceled, or kept on the ticket when no lead was running). Admins can message the ticket's current worker from there, optionally interrupting its running turn. The **Retros** section below the conversation lists every retro recorded on the ticket, oldest first, with its author, the stage it was written in and the time. It covers the whole ticket, ignores the selected stage, can be collapsed and is hidden while the ticket has no retros and no retro requests. With `spec.retro.enabled`, Agency asks the stage agents of a finished ticket for a retro; the section then lists each asked agent with a chip (`answered R1`, `asked`, `asking`, `failed`, with the delivery error as its title) and an **Ask again** button while a request failed, which asks the failed sessions again without asking anyone twice. A done ticket whose retro request failed also shows a warning banner with the reason. The project view also has a **Retros** section after **Archived**. It starts collapsed and loads only while expanded, refreshing every 15 seconds; its count appears once loaded. It lists the retros of every ticket of the project, including archived tickets, newest first, each with the ticket (`#42 Add CSV export`, an `archived` chip when it is archived; press it to open the ticket), the label, the author, the stage and the time. Bodies longer than six lines are clamped with **Show all**, and the 20 newest entries show before **Show N more**. The workflow filter and search apply; search matches the ticket ID and title, the label, the author and the body. "Created by" in the side panel says when the project lead created a ticket.
