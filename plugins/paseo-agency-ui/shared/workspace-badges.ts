import { attentionReason, checksBadge, openItemsLabel, reviewBadge, ticketStatus, type Snapshot, type Ticket } from "./board.ts";

export type BadgeTone = "muted" | "success" | "warning" | "danger" | "info";
export type TicketBadge = { key: "ticket" | "state"; label: string; tone: BadgeTone; icon: string; accessibilityLabel: string };

const indexes = new WeakMap<object, Map<string, Ticket[]>>();

/** Tickets by the Paseo workspace their current agent works in; built once per snapshot. */
export function workspaceTickets(snapshot: Pick<Snapshot, "tickets">): Map<string, Ticket[]> {
  const cached = indexes.get(snapshot);
  if (cached) return cached;
  const index = new Map<string, Ticket[]>();
  for (const ticket of snapshot.tickets) {
    const id = ticket.agent?.workspace_id;
    if (!id || ticket.archived_at) continue;
    index.set(id, [...(index.get(id) ?? []), ticket]);
  }
  indexes.set(snapshot, index);
  return index;
}

const isDone = (t: Ticket) => ticketStatus(t) === "done";

/** The ticket a workspace row shows: one not done, then the most recently updated, then the highest ID. */
export function workspaceTicket(index: Map<string, Ticket[]>, workspaceId: string): Ticket | undefined {
  const tickets = index.get(workspaceId);
  if (!tickets) return undefined;
  return [...tickets].sort((a, b) =>
    Number(isDone(a)) - Number(isDone(b)) || Date.parse(b.updated_at) - Date.parse(a.updated_at) || b.id - a.id)[0];
}

function state(ticket: Ticket): Omit<TicketBadge, "key"> {
  const status = ticketStatus(ticket), pr = ticket.pull_request, reason = attentionReason(ticket);
  switch (status) {
    case "done": return { label: "done", tone: "success", icon: "CircleCheck", accessibilityLabel: "Done" };
    case "failed": return { label: "failed", tone: "danger", icon: "TriangleAlert", accessibilityLabel: reason ?? "Failed" };
    case "awaiting_gate": case "awaiting_input":
      return { label: "needs you", tone: "warning", icon: "CircleAlert", accessibilityLabel: reason ?? "Needs your attention" };
    case "awaiting_lead": return { label: "asked lead", tone: "muted", icon: "MessageCircleQuestion", accessibilityLabel: "Waiting for the project lead" };
    case "awaiting_external": {
      const checks = pr && pr.checks.pending > 0 ? checksBadge(pr) : null;
      const prefix = pr ? `PR #${pr.number}: ` : "";
      return checks
        ? { label: checks.label, tone: "muted", icon: "GitPullRequest", accessibilityLabel: `${prefix}waiting for CI` }
        : { label: "watching PR", tone: "muted", icon: "GitPullRequest", accessibilityLabel: `${prefix}waiting for reviewers` };
    }
    case "backlog": return { label: "backlog", tone: "muted", icon: "Inbox", accessibilityLabel: "Backlog" };
    case "archived": return { label: "archived", tone: "muted", icon: "Inbox", accessibilityLabel: "Archived" };
    default: break;
  }
  const v = ticket.verification;
  if (v?.status === "running" && v.from === ticket.stage)
    return { label: "checks running", tone: "info", icon: "RotateCw", accessibilityLabel: `Agency is running the checks for ${v.from} → ${v.to}` };
  const review = reviewBadge(ticket);
  if (review && ticket.review) return { label: review.toLowerCase(), tone: "info", icon: "Eye", accessibilityLabel: `Review round ${ticket.review.round} of ${ticket.review.max_rounds}` };
  if (pr && pr.round_open && pr.stage === ticket.stage && (pr.status === "watching")) {
    const items = openItemsLabel(pr.items ?? []);
    return { label: `round ${pr.round}/${pr.max_rounds}`, tone: "info", icon: "GitPullRequest", accessibilityLabel: `PR #${pr.number} round ${pr.round} of ${pr.max_rounds}${items ? `: ${items}` : ""}` };
  }
  return { label: "working", tone: "info", icon: "Play", accessibilityLabel: "Agent working" };
}

/** The ticket badge (`#51 design`) and the state badge (`working`, `needs you`, …). */
export function ticketBadges(ticket: Ticket): TicketBadge[] {
  const done = ticketStatus(ticket) === "done" || !ticket.stage;
  return [
    {
      key: "ticket", label: done ? `#${ticket.id}` : `#${ticket.id} ${ticket.stage}`, tone: "muted", icon: "Ticket",
      accessibilityLabel: done ? `Agency ticket ${ticket.id}` : `Agency ticket ${ticket.id}, stage ${ticket.stage}`,
    },
    { key: "state", ...state(ticket) },
  ];
}
