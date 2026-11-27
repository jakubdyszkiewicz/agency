import { test } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { once } from "node:events";
import type { AddressInfo } from "node:net";
import { list, upload, read, remove } from "./attachments.ts";

test("transfers attachment bytes and scopes operations to ticket", async t => {
 const meta = { id: 3, ticket_id: 7, filename: "report.md", mime: "text/markdown", size: 3, created_at: "2026-01-01T00:00:00Z" };
 const requests: string[] = [];
 const server = createServer(async (req, res) => {
  requests.push(`${req.method} ${req.url}`); const chunks: Buffer[] = []; for await (const chunk of req) chunks.push(chunk);
  if (req.method === "POST") { assert.equal(Buffer.concat(chunks).toString(), "abc"); res.writeHead(201, { "Content-Type": "application/json" }).end(JSON.stringify(meta)); }
  else if (req.method === "DELETE") res.writeHead(204).end();
  else if (req.url?.endsWith("/3")) res.end("abc");
  else res.setHeader("Content-Type", "application/json").end(JSON.stringify([meta]));
 });
 server.listen(0, "127.0.0.1"); await once(server, "listening"); t.after(() => { server.closeAllConnections(); server.close(); });
 const input = { serverUrl: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, ticketId: 7 };
 assert.equal((await list(input))[0].filename, "report.md");
 assert.equal((await upload({ ...input, filename: "report.md", mime: "text/markdown", data: "YWJj" })).id, 3);
 assert.equal((await read({ ...input, attachmentId: 3 })).data, "YWJj");
 assert.deepEqual(await remove({ ...input, attachmentId: 3 }), { deleted: true });
 assert.deepEqual(requests, ["GET /api/v1/tickets/7/attachments", "POST /api/v1/tickets/7/attachments?filename=report.md", "GET /api/v1/tickets/7/attachments/3", "DELETE /api/v1/tickets/7/attachments/3"]);
});
