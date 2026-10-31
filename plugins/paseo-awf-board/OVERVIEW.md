AWF Board shows live tickets from an AWF server, grouped by project, workflow,
and stage. Open it from the Paseo sidebar or as a workspace tab with the
Open AWF Board command. Search tickets, filter projects and workflows, and open
a ticket to read its description and current stage instructions.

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

The board refreshes every five seconds and supports manual refresh. It displays
empty stages and unassigned tickets. Connection errors are shown explicitly;
when refreshing the same server fails, any retained snapshot is marked stale.
Switching servers clears ticket selection and filters and does not reuse data
from the previous server.

Requires Paseo 0.13.x and an AWF server with GET /api/board support. This version
views data only: agents continue to create, delete, and transition tickets through
the AWF CLI. AWF server authentication is not implemented yet.
