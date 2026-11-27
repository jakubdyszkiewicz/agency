import { URL } from "node:url";
import { client } from "./api-client.ts";
import type { RpcInput } from "@getpaseo/plugin";
import { getBoard, snapshotSchema } from "../shared/board.ts";

export function normalizeServerUrl(serverUrl: string) {
  let url: URL;
  try { url = new URL(serverUrl.trim()); } catch { throw new Error("Enter an absolute Agency server URL, such as http://127.0.0.1:8080."); }
  if (!["http:", "https:"].includes(url.protocol) || !url.hostname || url.username || url.password || url.search || url.hash) {
    throw new Error("Use an HTTP or HTTPS server URL without credentials, a query, or a fragment.");
  }
  return url.toString().replace(/\/+$/, "");
}

export async function readBoard({ serverUrl, includeArchived = false }: RpcInput<typeof getBoard>, token = "") {
  const parsed = snapshotSchema.safeParse(await client(serverUrl, token).getBoard({ includeArchived: includeArchived || undefined }));
  if (!parsed.success) throw new Error("The server returned an incompatible Agency board response.");
  return { ...parsed.data, serverUrl: normalizeServerUrl(serverUrl) };
}
