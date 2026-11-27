import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "node:http";
import { once } from "node:events";
import type { AddressInfo } from "node:net";
import { readBoard } from "./board.ts";

test("reads live snapshots from the selected server, including a path prefix", async t => {
  const paths: string[] = [];
  async function start(title: string) {
    const server = createServer((req, res) => {
      paths.push(req.url!);
      res.setHeader("Content-Type", "application/json");
      res.end(JSON.stringify({ projects: [], tickets: [{ id: 1, title, description: "", created_at: "2026-10-31T09:00:00Z", updated_at: "2026-10-31T09:00:00Z" }] }));
    });
    server.listen(0, "127.0.0.1"); await once(server, "listening");
    t.after(() => { server.closeAllConnections(); server.close(); });
    return `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  }
  const first = await start("First server"), second = await start("Second server");
  const a = await readBoard({ serverUrl: `${first}/agency/` });
  const b = await readBoard({ serverUrl: second });
  await readBoard({ serverUrl: second, includeArchived: true });
  assert.equal(a.tickets[0]?.title, "First server");
  assert.equal(a.serverUrl, `${first}/agency`);
  assert.equal(b.tickets[0]?.title, "Second server");
  assert.deepEqual(paths, ["/agency/api/v1/board", "/api/v1/board", "/api/v1/board?include_archived=true"]);
});

test("invalid URLs and incompatible servers give actionable errors", async t => {
  for (const url of ["not a URL", "file:///etc/passwd", "http://localhost?x=1", "http://user:password@localhost", "http://localhost#fragment"]) {
    await assert.rejects(readBoard({ serverUrl: url }), /URL/);
  }
  let status = 404, body = "missing";
  const server = createServer((_req, res) => { res.statusCode = status; res.end(body); });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  await assert.rejects(readBoard({ serverUrl }), /Rebuild and restart Agency/);
  status = 500; await assert.rejects(readBoard({ serverUrl }), /HTTP 500/);
  status = 200; await assert.rejects(readBoard({ serverUrl }), /JSON response/);
  body = "{}"; await assert.rejects(readBoard({ serverUrl }), /incompatible Agency board/);
});

test("sends the supplied bearer token to Agency", async t => {
  const seen: (string | undefined)[] = [];
  const server = createServer((req, res) => {
    seen.push(req.headers.authorization);
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ projects: [], tickets: [] }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  await readBoard({ serverUrl }, "test-admin-token");
  await readBoard({ serverUrl });
  assert.deepEqual(seen, ["Bearer test-admin-token", undefined]);
});
