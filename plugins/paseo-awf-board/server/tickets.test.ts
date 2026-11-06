import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "node:http";
import { once } from "node:events";
import type { AddressInfo } from "node:net";
import { acceptBoardStage, archiveBoardTicket, createBoardTicket, dispatchBoardTicket } from "./tickets.ts";
import { createTicket } from "../shared/board.ts";

const receipt = { ticket_id: 9, dispatch_id: "dispatch", agent_runtime: "paseo", status: "launched", agent_id: "agent", workspace: { workspace_id: "workspace", directory: "/worktree", branch: "awf/test-9", host_id: "host" } };

test("creates a ticket on the selected server with project, workflow and description, preserving server errors", async t => {
  let status = 201;
  const requests: { path: string; method: string; body: unknown }[] = [];
  const server = createServer(async (req, res) => {
    let body = "";
    for await (const chunk of req) body += chunk;
    const input = JSON.parse(body);
    requests.push({ path: req.url!, method: req.method!, body: input });
    res.statusCode = status;
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(status === 201 ? { ...input, id: 9, stage: "backlog", created_at: "2026-10-31T12:00:00Z", updated_at: "2026-10-31T12:00:00Z" } : { error: "workflow no longer exists" }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/awf/`;
  const input = createTicket.input.parse({ serverUrl, project: "project", workflow: "feature", title: " Test board creation ", description: "Two lines\nwith **Markdown**." });
  const ticket = await createBoardTicket(input);
  assert.equal(ticket.stage, "backlog");
  assert.deepEqual(requests, [{ path: "/awf/api/v1/tickets", method: "POST", body: { project: "project", workflow: "feature", title: "Test board creation", description: input.description } }]);
  status = 400;
  await assert.rejects(createBoardTicket(input), /HTTP 400: workflow no longer exists/);
  assert.throws(() => createTicket.input.parse({ ...input, title: "  " }));
});

test("dispatch calls the AWF server and preserves conflicts", async t => {
  let status = 200;
  const requests: {path: string; body: unknown}[] = [];
  const server = createServer(async (req, res) => {
    let body = ""; for await (const chunk of req) body += chunk;
    requests.push({path: req.url!, body: JSON.parse(body)});
    res.statusCode = status; res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(status === 200 ? receipt : {error: "an earlier dispatch is in progress"}));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/awf/`;
  assert.deepEqual(await dispatchBoardTicket({serverUrl, ticketId: 9}, {base: "main"}), receipt);
  assert.deepEqual(requests, [{path: "/awf/api/v1/tickets/9/dispatch", body: {server_url: serverUrl.slice(0, -1), base: "main"}}]);
  status = 409;
  await assert.rejects(dispatchBoardTicket({serverUrl, ticketId: 9}, {base: "main"}), /HTTP 409: an earlier dispatch/);
});

test("acceptance sends the exact displayed approval ID to the selected server and preserves stale-gate errors", async t => {
  let status = 200;
  const requests: { path: string; body: unknown }[] = [];
  const approval = { id: "gate-9", ticket_id: 9, stage: "design", to: "implement", name: "human-acceptance", attempt_id: "attempt", status: "accepted", created_at: "now", accepted_at: "now", wakeup: { status: "pending", attempts: 0 } };
  const server = createServer(async (req, res) => {
    let body = ""; for await (const chunk of req) body += chunk;
    requests.push({ path: req.url!, body: JSON.parse(body) });
    res.statusCode = status; res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(status === 200 ? { approval, changed: true } : { error: "this approval no longer matches the current stage" }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/awf/`;
  const result = await acceptBoardStage({ serverUrl, ticketId: 9, approvalId: "gate-9" });
  assert.equal(result.approval.wakeup?.status, "pending");
  assert.deepEqual(requests, [{ path: "/awf/api/v1/tickets/9/accept", body: { approval_id: "gate-9" } }]);
  status = 409;
  await assert.rejects(acceptBoardStage({ serverUrl, ticketId: 9, approvalId: "gate-9" }), /HTTP 409: this approval no longer matches/);
});

test("archiving uses the selected AWF server and accepts a missing Paseo workspace", async t => {
  const paths: string[] = [];
  const ticket = { id: 9, title: "Done", description: "", stage: "done", terminal: true, created_at: "now", updated_at: "now", archived_at: "now" };
  const server = createServer((req, res) => {
    assert.equal(req.method, "POST"); paths.push(req.url!);
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ ticket, changed: true, workspace_archive: { status: "not_active" } }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/awf/`;
  const result = await archiveBoardTicket({ serverUrl, ticketId: 9 });
  assert.equal(result.ticket.archived_at, "now");
  assert.equal(result.workspace_archive.status, "not_active");
  assert.deepEqual(paths, ["/awf/api/v1/tickets/9/archive"]);
});
