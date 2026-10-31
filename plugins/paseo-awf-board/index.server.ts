import type { PluginServerContext } from "@getpaseo/plugin/server";
import { readBoard } from "./server/board";
import { getBoard, preferences } from "./shared/board";

export default function contribute(server: PluginServerContext) {
  server.registerSettings(preferences);
  server.handle(getBoard, readBoard);
  return () => {};
}
