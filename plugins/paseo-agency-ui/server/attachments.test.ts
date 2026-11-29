import { test } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { once } from "node:events";
import type { AddressInfo } from "node:net";
import { list, upload, read, readRange, remove } from "./attachments.ts";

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

test("reads a byte range with a Range header, or slices a whole-file answer", async t => {
 const file = Buffer.from("0123456789");
 const seen: Array<string | undefined> = [];
 let honourRange = true;
 const server = createServer((req, res) => {
  seen.push(req.headers.range);
  const m = /^bytes=(\d+)-(\d+)$/.exec(req.headers.range ?? "");
  if (honourRange && m) { const part = file.subarray(Number(m[1]), Number(m[2]) + 1); res.writeHead(206, { "Content-Range": `bytes ${m[1]}-${Number(m[1]) + part.length - 1}/10` }).end(part); }
  else res.end(file);
 });
 server.listen(0, "127.0.0.1"); await once(server, "listening"); t.after(() => { server.closeAllConnections(); server.close(); });
 const input = { serverUrl: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, ticketId: 7, attachmentId: 3, size: 10 };
 assert.equal(Buffer.from((await readRange({ ...input, offset: 2, length: 4 })).data, "base64").toString(), "2345");
 assert.equal(Buffer.from((await readRange({ ...input, offset: 8, length: 100 })).data, "base64").toString(), "89");
 assert.deepEqual(seen, ["bytes=2-5", "bytes=8-107"]);
 honourRange = false;
 assert.equal(Buffer.from((await readRange({ ...input, offset: 4, length: 3 })).data, "base64").toString(), "456");
 await assert.rejects(readRange({ ...input, offset: 10, length: 1 }), /outside/);
 await assert.rejects(readRange({ ...input, size: 99, offset: 0, length: 4 }), /different part/);
});
