import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "node:http";
import { once } from "node:events";
import type { AddressInfo } from "node:net";
import { mkdtemp, readFile, writeFile, chmod, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { acceptBoardStage, archiveBoardTicket, createBoardTicket, dispatchBoardTicket } from "./tickets.ts";
import { createTicket } from "../shared/board.ts";

const receipt = { ticket_id: 9, dispatch_id: "dispatch", agent_runtime: "paseo", status: "launched", agent_id: "agent", workspace: { workspace_id: "workspace", directory: "/worktree", branch: "awf/test-9", host_id: "host" } };
const settings = { awfExecutable: "awf", base: "main" };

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

test("dispatch executes the configured AWF CLI with argv and the selected server, returning the linked agent", async t => {
  const dir = await mkdtemp(join(tmpdir(), "awf board dispatch "));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const executable = join(dir, "awf"), argsFile = join(dir, "args.json");
  await writeFile(executable, `#!${process.execPath}\nrequire('node:fs').writeFileSync(${JSON.stringify(argsFile)}, JSON.stringify(process.argv.slice(2)));\nprocess.stdout.write(${JSON.stringify(JSON.stringify(receipt))});\n`);
  await chmod(executable, 0o700);
  const result = await dispatchBoardTicket({ serverUrl: "http://localhost:8080/other/", ticketId: 9 }, { awfExecutable: executable, base: "release/next" });
  assert.deepEqual(result, receipt);
  assert.deepEqual(JSON.parse(await readFile(argsFile, "utf8")), ["ticket", "dispatch", "9", "--server", "http://localhost:8080/other", "--agent-runtime=paseo", "--base", "release/next", "-o", "json"]);
});

test("concurrent dispatches from different board surfaces cannot run twice", async () => {
  let finish!: () => void, calls = 0;
  const ready = new Promise<void>(resolve => { finish = resolve; });
  const execute = async () => { calls++; await ready; return { stdout: JSON.stringify(receipt), stderr: "" }; };
  const input = { serverUrl: "http://localhost:8080/", ticketId: 9 };
  const first = dispatchBoardTicket(input, settings, execute);
  await assert.rejects(dispatchBoardTicket({ ...input, serverUrl: "http://localhost:8080" }, settings, execute), /already being dispatched/);
  assert.equal(calls, 1);
  finish(); await first;
});

test("dispatch reports missing executables, server conflicts, and uncertain outcomes without retrying", async () => {
  const input = { serverUrl: "http://localhost:8081", ticketId: 9 };
  await assert.rejects(dispatchBoardTicket(input, settings, async () => { throw Object.assign(new Error("missing"), { code: "ENOENT" }); }), /Dispatch settings/);
  await assert.rejects(dispatchBoardTicket(input, settings, async () => { throw Object.assign(new Error("exit 1"), { stderr: "awf: HTTP 409: an earlier dispatch is in progress" }); }), /HTTP 409/);
  let calls = 0;
  await assert.rejects(dispatchBoardTicket(input, settings, async () => { calls++; return { stdout: "not JSON", stderr: "" }; }), /outcome could not be confirmed/);
  assert.equal(calls, 1);
  await assert.rejects(dispatchBoardTicket(input, settings, async () => ({ stdout: JSON.stringify({ ...receipt, ticket_id: 10 }), stderr: "" })), /incompatible dispatch receipt/);
});

test("acceptance sends the exact displayed approval ID to the selected server and preserves stale-gate errors", async t => {
  let status = 200;
  const requests: { path: string; body: unknown }[] = [];
  const approval = { id: "gate-9", ticket_id: 9, stage: "design", to: "implement", check_name: "human-acceptance", attempt_id: "attempt", status: "accepted", created_at: "now", accepted_at: "now", wakeup: { status: "pending", attempts: 0 } };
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
