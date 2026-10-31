import type { PluginClientContext, PluginSidebarItemProps } from "@getpaseo/plugin/client";
import { SidebarRow } from "@getpaseo/plugin/client/ui";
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
    client.addScreen({ id: "board", title: "AWF Board", Component: BoardScreen }),
    client.addSidebarHeaderItem({ id: "board", title: "AWF Board", Component: BoardItem }),
    client.addWorkspacePanel({ id: "board", title: "AWF Board", icon: "Columns3", locations: ["workspace", "explorer"], Component: BoardPanel }),
    client.addCommandCenterItem({ id: "open-board", title: "Open AWF Board", icon: "Columns3", context: "workspace", onSelect({ openPanel }) { openPanel("board"); } }),
  ];
  return () => { for (const remove of cleanup.reverse()) remove(); };
}
