import type { PluginServerContext } from "@getpaseo/plugin/server";
import { readBoard } from "./server/board";
import { acceptBoardStage, createBoardTicket, dispatchBoardTicket } from "./server/tickets";
import { acceptStage, createTicket, dispatchTicket, getBoard, preferences } from "./shared/board";

export default function contribute(server: PluginServerContext) {
  const settings = server.registerSettings(preferences);
  server.handle(getBoard, readBoard);
  server.handle(createTicket, createBoardTicket);
  server.handle(acceptStage, acceptBoardStage);
  server.handle(dispatchTicket, async input => {
    const state = await settings.read();
    if (state.status !== "ready") throw new Error("Could not read dispatch settings. Open Dispatch settings and save them again.");
    return dispatchBoardTicket(input, state.values);
  });
  return () => {};
}
