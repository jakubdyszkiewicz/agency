AWF Board shows live tickets from an AWF server, grouped by project, workflow,
and stage. Open it from the Paseo sidebar or as a workspace tab with the
Open AWF Board command. Search tickets, filter projects and workflows, and open
a ticket to read its description and current stage instructions. Use New ticket
to choose a project and workflow and enter a title and description. Tickets are
created on the selected AWF server and start in backlog.

Tickets claimed by a Paseo agent include an Open agent thread action. It opens
the conversation on the recorded Paseo host, including for completed tickets.
Offline or unconfigured hosts show an unavailable action. Agents register their
association with `awf ticket claim` as instructed by the AWF dispatch handoff.

Enter the AWF server URL in the board and press Connect. The Paseo daemon makes
the HTTP request, so the address must be reachable from the daemon machine.
The chosen URL is saved per Paseo host and shared between the board's surfaces
and authorized clients. It defaults to http://127.0.0.1:8080.

Every workflow includes backlog; new tickets wait there until a dispatched
agent starts their workflow. Backlog, active, and completed counts are shown
separately. `awf ticket dispatch` launches the agent in a new worktree using the
Paseo project configured in the applied workflow.

Unclaimed backlog tickets include a Dispatch agent action on their cards and in
their details. The board asks the AWF server to create a new independent Paseo
worktree agent and link its thread to the ticket. Provider, model, thinking, and mode come from the applied workflow.
Codex workers use Auto-review (`auto-review`) when no mode override is configured.
The button changes to Open agent thread once the association is recorded.

Open Dispatch settings to set the base branch (main by default). The Paseo CLI
must be on the AWF server host's PATH. Settings are shared per Paseo host.
Dispatch returns after launch, without waiting for the agent to finish. Normal provider execution
approvals still apply in the agent thread.

Creation and dispatch are never automatically retried. If a connection is lost,
refresh the board before trying again: the action may already have succeeded.
The AWF server's dispatch reservation prevents duplicate agent launches across
clients. Unconfirmed launch outcomes remain reserved for manual inspection.

The board refreshes every five seconds and supports manual refresh. It displays
empty stages and unassigned tickets. Connection errors are shown explicitly;
when refreshing the same server fails, any retained snapshot is marked stale.
Switching servers clears ticket selection and filters and does not reuse data
from the previous server.

When a transition passes command checks and reaches a human gate, its card and details show
Waiting for your acceptance and an Accept stage button for that exact request.
Acceptance is saved on the selected AWF server before the server queues a message
to wake the assigned worker. The button does not move the ticket; the worker
retries its transition and the server runs the required checks again. Accepted
gates show wake-up delivery status. Failed deliveries remain accepted and are
retried by the server; Retry wake-up retries delivery without another decision.
Stale stage visits, workflow changes, and worker handoffs invalidate old gates.

Completed tickets have Archive ticket actions on their cards and in details.
The server first archives the ticket, then archives its saved Paseo workspace
and all owned sessions, removing it from the active sidebar. Workspace cleanup
works even if the agent is already archived or missing. A missing or already
archived workspace does not block ticket archiving. Other runtime failures are
reported while the ticket remains archived; retry `awf ticket archive ID` to
retry workspace cleanup, including for tickets archived by earlier AWF versions.

Archived tickets are hidden by default. Show archived includes them with archive
timestamps while keeping active/done counts separate. Archived records remain
readable, including their history, and cannot be transitioned or reassigned.

Requires Paseo 0.13.x or 0.14.x, an AWF server with GET /api/v1/board support, and
an AWF server with server-side dispatch and access to the Paseo CLI. Deletion and manual stage transitions
remain CLI operations.

Named sessions appear in ticket details with links to both the current and previous
agents. Automatic stage handoffs show pending/failed status and delivery errors.
The outgoing worker yields immediately; AWF does not wait for an idle session.

### Authentication

Enter an AWF admin access token alongside the server URL and select Connect. The board stores the token in Paseo host plugin settings and sends it as a bearer token to the configured AWF server; anyone with access to those settings can obtain it. Changing the server URL clears the token field so credentials are not accidentally sent to a different server. Use HTTPS when the connection crosses an untrusted network.
