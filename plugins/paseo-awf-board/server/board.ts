import { URL } from "node:url";
import { setTimeout, clearTimeout } from "node:timers";
import type { RpcInput } from "@getpaseo/plugin";
import { getBoard, snapshotSchema } from "../shared/board.ts";

export function normalizeServerUrl(serverUrl: string) {
  let url: URL;
  try { url = new URL(serverUrl.trim()); } catch { throw new Error("Enter an absolute AWF server URL, such as http://127.0.0.1:8080."); }
  if (!["http:", "https:"].includes(url.protocol) || !url.hostname || url.username || url.password || url.search || url.hash) {
    throw new Error("Use an HTTP or HTTPS server URL without credentials, a query, or a fragment.");
  }
  return url.toString().replace(/\/+$/, "");
}

export async function awfRequest(serverUrl: string, path: string, body?: unknown) {
  const base = normalizeServerUrl(serverUrl);
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 8000);
  try {
    const response = await fetch(`${base}${path}`, {
      signal: controller.signal, method: body === undefined ? "GET" : "POST",
      headers: { Accept: "application/json", ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    if (!response.ok) {
      if (response.status === 404 && path.split("?")[0] === "/api/board") throw new Error("This server has no board endpoint. Rebuild and restart AWF with GET /api/board support.");
      const error = await response.json().catch(() => null) as { error?: unknown } | null;
      throw new Error(`AWF server returned HTTP ${response.status}${typeof error?.error === "string" ? `: ${error.error}` : "."}`);
    }
    return await response.json() as unknown;
  } catch (error) {
    if (controller.signal.aborted) throw new Error("AWF did not respond within 8 seconds. Check the server URL and connection.");
    if (error instanceof TypeError) throw new Error("Cannot connect to AWF. Check that the server is running and reachable from the Paseo host.");
    if (error instanceof SyntaxError) throw new Error("The server did not return an AWF JSON response.");
    throw error;
  } finally { clearTimeout(timer); }
}

export async function readBoard({ serverUrl, includeArchived = false }: RpcInput<typeof getBoard>) {
  const parsed = snapshotSchema.safeParse(await awfRequest(serverUrl, includeArchived ? "/api/board?include_archived=true" : "/api/board"));
  if (!parsed.success) throw new Error("The server returned an incompatible AWF board response.");
  return { ...parsed.data, serverUrl: normalizeServerUrl(serverUrl) };
}
