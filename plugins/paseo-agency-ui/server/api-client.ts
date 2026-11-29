import { AgencyClient } from "./generated/api/AgencyClient.ts";
import { BaseHttpRequest } from "./generated/api/core/BaseHttpRequest.ts";
import { CancelablePromise } from "./generated/api/core/CancelablePromise.ts";
import type { ApiRequestOptions } from "./generated/api/core/ApiRequestOptions.ts";
import { normalizeServerUrl } from "./board.ts";

const maxAttachmentSize = 10 * 1024 * 1024;

/** An HTTP error answer from Agency; the message is the one the board shows. */
export class AgencyHttpError extends Error {
  constructor(readonly status: number, message: string) { super(message); this.name = "AgencyHttpError"; }
}

// Preserve Agency's timeout, error messages and binary attachment handling while
// letting generated services own endpoint paths and request parameters.
class AgencyHttpRequest extends BaseHttpRequest {
  override request<T>(options: ApiRequestOptions): CancelablePromise<T> {
    return new CancelablePromise<T>(async (resolve, reject, onCancel) => {
      const controller = new AbortController();
      // Dispatch and lead start launch an agent, and archive and lead stop stop
      // agents in Paseo; all can take far longer than an ordinary request.
      const lead = options.url === "/api/v1/projects/{project}/lead";
      const timeout = options.url === "/api/v1/tickets/{id}/dispatch" || (lead && options.method === "POST") ? 600_000 : options.url === "/api/v1/tickets/{id}/archive" || (lead && options.method === "DELETE") ? 90_000 : 8000;
      const timer = setTimeout(() => controller.abort(), timeout);
      onCancel(() => controller.abort());
      const binary = options.method === "GET" && options.url === "/api/v1/tickets/{id}/attachments/{attachment}";
      try {
        const body = options.body instanceof Blob ? options.body : options.body === undefined ? undefined : JSON.stringify(options.body);
        const headers: Record<string, string> = { Accept: "application/json" };
        for (const [key, value] of Object.entries(options.headers ?? {})) if (typeof value === "string" && value) headers[key] = value;
        if (typeof this.config.TOKEN === "string" && this.config.TOKEN) headers.Authorization = `Bearer ${this.config.TOKEN}`;
        if (body instanceof Blob) headers["Content-Type"] = body.type || "application/octet-stream";
        else if (body !== undefined) headers["Content-Type"] = "application/json";
        let path = options.url.replace(/\{([^}]+)\}/g, (_, key: string) => encodeURIComponent(String(options.path?.[key])));
        const query = new URLSearchParams();
        for (const [key, value] of Object.entries(options.query ?? {})) if (value !== undefined && value !== null) query.append(key, String(value));
        if (query.size) path += `?${query}`;
        const response = await fetch(`${this.config.BASE}${path}`, { method: options.method, headers, body, signal: controller.signal, redirect: "error" });
        if (!response.ok) {
          if (response.status === 404 && options.url === "/api/v1/board") throw new Error("This server has no board endpoint. Rebuild and restart Agency with GET /api/v1/board support.");
          const error = await response.json().catch(() => null) as { error?: unknown } | null;
          throw new AgencyHttpError(response.status, `Agency server returned HTTP ${response.status}${typeof error?.error === "string" ? `: ${error.error}` : "."}`);
        }
        if (response.status === 204) { resolve(undefined as T); return; }
        if (binary) {
          if (Number(response.headers.get("content-length")) > maxAttachmentSize) throw new Error("Attachment exceeds 10 MiB.");
          const data = await response.arrayBuffer();
          if (data.byteLength > maxAttachmentSize) throw new Error("Attachment exceeds 10 MiB.");
          resolve(data as T); return;
        }
        resolve(await response.json() as T);
      } catch (error) {
        if (controller.signal.aborted) reject(new Error("Agency did not respond in time. Check the server URL and inspect the ticket before retrying."));
        else if (error instanceof TypeError) reject(new Error("Cannot connect to Agency. Check that the server is running and reachable from the Paseo host."));
        else if (error instanceof SyntaxError) reject(new Error("The server did not return an Agency JSON response."));
        else reject(error);
      } finally { clearTimeout(timer); }
    });
  }
}

export function client(serverUrl: string, token = "") {
  return new AgencyClient({ BASE: normalizeServerUrl(serverUrl), TOKEN: token }, AgencyHttpRequest).default;
}
