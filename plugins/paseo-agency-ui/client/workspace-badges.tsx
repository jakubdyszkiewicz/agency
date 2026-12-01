import type { PluginWorkspaceRowBadgeItemProps } from "@getpaseo/plugin/client";
import { useRpc, useSettings } from "@getpaseo/plugin/client";
import { WorkspaceRowBadge } from "@getpaseo/plugin/client/ui";
import { useQuery } from "@tanstack/react-query";
import { getBoard, preferences } from "../shared/board";
import { ticketBadges, workspaceTicket, workspaceTickets } from "../shared/workspace-badges";
import { badgeRefetchInterval, boardQuery } from "./queries";

/**
 * The ticket and state badges of a workspace row, or nothing. Every row observes the board's own query,
 * so the sidebar costs one board read per refresh however many workspaces it lists.
 */
export function TicketBadges({ host, workspaceId }: PluginWorkspaceRowBadgeItemProps) {
  const settings = useSettings(preferences);
  const read = useRpc(getBoard);
  const ready = settings.status === "ready";
  const board = useQuery({
    ...boardQuery(read, host.id, ready ? settings.values.serverUrl : "", ready ? settings.revision : "", false),
    enabled: ready,
    staleTime: 4000,
    refetchInterval: query => badgeRefetchInterval(query.state.status),
  });
  const ticket = board.data && workspaceTicket(workspaceTickets(board.data), workspaceId);
  if (!ticket) return null;
  return <>{ticketBadges(ticket).map(({ key, ...badge }) => <WorkspaceRowBadge key={key} {...badge} />)}</>;
}
