import type { PluginClientContext, PluginSidebarItemProps } from "@getpaseo/plugin/client";
import { SidebarRow } from "@getpaseo/plugin/client/ui";
import { TicketBadges } from "./client/workspace-badges";
import { BoardScreen, BoardPanel } from "./client/board";

function BoardItem({ currentScreen, openScreen }: PluginSidebarItemProps) {
  return (
    <SidebarRow
      icon="Columns3"
      active={currentScreen?.screenId === "board"}
      onPress={() => openScreen({ screenId: "board" })}
    />
  );
}

export default function contribute(client: PluginClientContext) {
  const cleanup = [
    client.addScreen({ id: "board", title: "Agency UI", Component: BoardScreen }),
    client.addSidebarHeaderItem({ id: "board", title: "Agency UI", Component: BoardItem }),
    client.addWorkspacePanel({ id: "board", title: "Agency UI", icon: "Columns3", locations: ["workspace", "explorer"], Component: BoardPanel }),
    client.addCommandCenterItem({ id: "open-board", title: "Open Agency UI", icon: "Columns3", context: "workspace", onSelect({ openPanel }) { openPanel("board"); } }),
  ];
  // Paseo 0.16 added workspace row badges; the app loading this bundle can be older than the daemon.
  if (typeof client.addWorkspaceRowBadgeItem === "function")
    cleanup.push(client.addWorkspaceRowBadgeItem({ id: "ticket", title: "Agency ticket", icon: "Columns3", Component: TicketBadges }));
  return () => { for (const remove of cleanup.reverse()) remove(); };
}
