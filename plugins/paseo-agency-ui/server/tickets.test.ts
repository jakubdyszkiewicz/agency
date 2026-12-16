import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "node:http";
import { once } from "node:events";
import type { AddressInfo } from "node:net";
import { answerBoardQuestion, readConversation, readProjectRetros, readRetroRequests, readRetros, requestBoardRetros, sendBoardMessage, startBoardLead, stopBoardLead, acceptBoardStage, archiveBoardTicket, createBoardTicket, decideReviewFinding, deleteBoardTicket, dispatchBoardTicket, getTicketPullRequest, listTicketReviews, listTicketVerifications, moveOnBoardTicket, resumeTicketPullRequest } from "./tickets.ts";
import { createTicket } from "../shared/board.ts";
import { AgencyHttpError } from "./api-client.ts";
import { readTicketTrace } from "./tickets.ts";

const receipt = { ticket_id: 9, dispatch_id: "dispatch", agent_runtime: "paseo", status: "launched", agent_id: "agent", workspace: { workspace_id: "workspace", directory: "/worktree", branch: "agency/test-9", host_id: "host" } };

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
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const input = createTicket.input.parse({ serverUrl, project: "project", workflow: "feature", title: " Test board creation ", description: "Two lines\nwith **Markdown**." });
  const ticket = await createBoardTicket(input);
  assert.equal(ticket.stage, "backlog");
  assert.deepEqual(requests, [{ path: "/agency/api/v1/tickets", method: "POST", body: { project: "project", workflow: "feature", title: "Test board creation", description: input.description } }]);
  status = 400;
  await assert.rejects(createBoardTicket(input), /HTTP 400: workflow no longer exists/);
  assert.throws(() => createTicket.input.parse({ ...input, title: "  " }));
});

test("dispatch calls the Agency server and preserves conflicts", async t => {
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
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  assert.deepEqual(await dispatchBoardTicket({serverUrl, ticketId: 9}, {base: "main"}), receipt);
  assert.deepEqual(requests, [{path: "/agency/api/v1/tickets/9/dispatch", body: {server_url: serverUrl.slice(0, -1), base: "main"}}]);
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
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const result = await acceptBoardStage({ serverUrl, ticketId: 9, approvalId: "gate-9" });
  assert.equal(result.approval.wakeup?.status, "pending");
  assert.deepEqual(requests, [{ path: "/agency/api/v1/tickets/9/accept", body: { approval_id: "gate-9" } }]);
  status = 409;
  await assert.rejects(acceptBoardStage({ serverUrl, ticketId: 9, approvalId: "gate-9" }), /HTTP 409: this approval no longer matches/);
});

test("archiving uses the selected Agency server and accepts a missing Paseo workspace", async t => {
  const paths: string[] = [];
  const ticket = { id: 9, title: "Done", description: "", stage: "done", terminal: true, created_at: "now", updated_at: "now", archived_at: "now" };
  const server = createServer((req, res) => {
    assert.equal(req.method, "POST"); paths.push(req.url!);
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ ticket, changed: true, workspace_archive: { status: "archived", directory_left_behind: "/w", directory_left_behind_reason: "uncommitted_changes" } }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const result = await archiveBoardTicket({ serverUrl, ticketId: 9 });
  assert.equal(result.ticket.archived_at, "now");
  assert.equal(result.workspace_archive.status, "archived");
  assert.equal(result.workspace_archive.directory_left_behind, "/w");
  assert.equal(result.workspace_archive.directory_left_behind_reason, "uncommitted_changes");
  await archiveBoardTicket({ serverUrl, ticketId: 9, force: true });
  assert.deepEqual(paths, ["/agency/api/v1/tickets/9/archive", "/agency/api/v1/tickets/9/archive?force=true"]);
});

test("verification history lists every attempt with its check output", async t => {
  const attempt = (id: string, status: string, stdout: string) => ({
    id, ticket_id: 9, from: "implement", to: "review", status, workflow_digest: "digest", definition: {},
    started_at: "2026-11-07T12:00:00Z", finished_at: "2026-11-07T12:00:02Z",
    checks: [{ name: "unit-tests", kind: "command", command: "sh scripts/check.sh unit", status, duration_ms: 2059, exit_code: status === "failed" ? 1 : 0, working_directory: ".", stdout, stderr: "" }],
  });
  const paths: string[] = [];
  const server = createServer((req, res) => {
    paths.push(`${req.method} ${req.url}`);
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify([attempt("first", "failed", "1 failing"), attempt("second", "passed", "42 passing")]));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const history = await listTicketVerifications({ serverUrl, ticketId: 9 });
  assert.deepEqual(paths, ["GET /agency/api/v1/tickets/9/verifications"]);
  assert.deepEqual(history.map(v => [v.id, v.status, v.checks?.[0]?.stdout]), [["first", "failed", "1 failing"], ["second", "passed", "42 passing"]]);
  assert.equal(history[0].checks?.[0]?.exit_code, 1);
});

test("deletes only archived tickets on the selected server", async t => {
  let archived = false;
  const requests: string[] = [];
  const server = createServer((req, res) => {
    requests.push(`${req.method} ${req.url}`);
    if (req.method === "DELETE") { res.statusCode = 204; res.end(); return; }
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ id: 9, title: "Abandoned", description: "", created_at: "now", updated_at: "now", status: archived ? "archived" : "backlog", ...(archived ? { archived_at: "now" } : {}) }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  await assert.rejects(deleteBoardTicket({ serverUrl, ticketId: 9 }), /not archived/);
  assert.deepEqual(requests, ["GET /agency/api/v1/tickets/9"]);
  archived = true;
  assert.deepEqual(await deleteBoardTicket({ serverUrl, ticketId: 9 }), { deleted: true });
  assert.deepEqual(requests.slice(1), ["GET /agency/api/v1/tickets/9", "DELETE /agency/api/v1/tickets/9"]);
});

const review = (status: string) => ({
  id: "review-1", ticket_id: 9, stage: "design", status, round: 1, max_rounds: 1, turn: "admin", stage_agent: "developer", reviewer: "design-review", reviewer_agent: "reviewer",
  open_blocking_findings: 1, base_commit: "0".repeat(40), head_commit: "a".repeat(40), created_at: "2026-11-09T10:00:00Z", rounds: [],
  findings: [{ number: 2, reviewer: "design-review", round_opened: 1, severity: "blocking", status: status === "approved" ? "dismissed" : "escalated", title: "No rollback plan", body: "Explain it.", reopen_count: 0, comments: [] }],
});

test("review history comes from the selected server", async t => {
  const paths: string[] = [];
  const server = createServer((req, res) => { paths.push(`${req.method} ${req.url}`); res.setHeader("Content-Type", "application/json"); res.end(JSON.stringify([review("escalated")])); });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const reviews = await listTicketReviews({ serverUrl, ticketId: 9 });
  assert.deepEqual(paths, ["GET /agency/api/v1/tickets/9/reviews"]);
  assert.equal(reviews[0]!.findings[0]!.status, "escalated");
});

test("an admin decision names the exact review and finding and keeps the server's refusal", async t => {
  let status = 200;
  const requests: { method: string; path: string; body: unknown }[] = [];
  const server = createServer(async (req, res) => {
    let body = ""; for await (const chunk of req) body += chunk;
    requests.push({ method: req.method!, path: req.url!, body: JSON.parse(body) });
    res.statusCode = status; res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(status === 200 ? review("approved") : { error: "F2 is dismissed, not escalated" }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const result = await decideReviewFinding({ serverUrl, ticketId: 9, reviewId: "review-1", finding: 2, decision: "dismiss", message: "  Fine as is  " });
  assert.equal(result.status, "approved");
  await decideReviewFinding({ serverUrl, ticketId: 9, reviewId: "review-1", finding: 2, decision: "uphold" });
  assert.deepEqual(requests, [
    { method: "POST", path: "/agency/api/v1/tickets/9/reviews/review-1/findings/2/decision", body: { decision: "dismiss", message: "Fine as is" } },
    { method: "POST", path: "/agency/api/v1/tickets/9/reviews/review-1/findings/2/decision", body: { decision: "uphold" } },
  ]);
  status = 409;
  await assert.rejects(decideReviewFinding({ serverUrl, ticketId: 9, reviewId: "review-1", finding: 2, decision: "dismiss" }), /HTTP 409: F2 is dismissed, not escalated/);
});

test("pull request detail, resume and move on use the Agency endpoints", async t => {
  const summary = { id: "w1", ticket_id: 9, stage: "pr", repository: "acme/a", number: 12, url: "https://github.com/acme/a/pull/12", status: "watching", agent_login: "bot", head_branch: "f", base_branch: "main", round: 2, max_rounds: 22, round_open: false, ready: false, checks: { total: 1, passed: 1, failed: 0, pending: 0 }, conditions: [], items: [] };
  const requests: { path: string; method: string; body: string }[] = [];
  const server = createServer(async (req, res) => {
    let body = ""; for await (const chunk of req) body += chunk;
    requests.push({ path: req.url!, method: req.method!, body });
    res.setHeader("Content-Type", "application/json");
    if (req.url!.endsWith("/transitions")) res.end(JSON.stringify({ id: 9, title: "T", description: "", created_at: "2026-11-01T09:00:00Z", updated_at: "2026-11-01T09:00:00Z", stage: "done" }));
    else if (req.url!.endsWith("/resume")) res.end(JSON.stringify(summary));
    else res.end(JSON.stringify({ summary, check_runs: [{ name: "build", status: "completed", conclusion: "success" }], rounds: [], items: [] }));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  assert.equal((await getTicketPullRequest({ serverUrl, ticketId: 9, watchId: "w1" })).check_runs?.[0]?.name, "build");
  await resumeTicketPullRequest({ serverUrl, ticketId: 9, watchId: "w1", rounds: 2, message: " fix main " });
  await resumeTicketPullRequest({ serverUrl, ticketId: 9, watchId: "w1" });
  assert.equal((await moveOnBoardTicket({ serverUrl, ticketId: 9 })).stage, "done");
  assert.deepEqual(requests.map(r => [r.method, r.path, r.body]), [
    ["GET", "/api/v1/tickets/9/pull-requests/w1", ""],
    ["POST", "/api/v1/tickets/9/pull-requests/w1/resume", JSON.stringify({ rounds: 2, message: "fix main" })],
    ["POST", "/api/v1/tickets/9/pull-requests/w1/resume", "{}"],
    ["POST", "/api/v1/tickets/9/transitions", "{}"],
  ]);
});

test("answers, messages and the lead use the admin endpoints with the right bodies", async t => {
  const requests: { path: string; method: string; auth?: string; body: unknown }[] = [];
  const question = { ticket_id: 9, number: 2, label: "Q2", stage: "design", agent_name: "developer", body: "Which wins?", status: "answered", answer: "The design.", answered_by: "admin/alice", created_at: "2026-11-01T10:00:00Z" };
  const message = { ticket_id: 9, number: 1, label: "M1", stage: "design", sender: "admin/alice", direction: "to_worker", body: "Hello", interrupt: true, status: "pending", created_at: "2026-11-01T10:00:00Z" };
  const session = { id: "s", project: "p", agent_name: "lead", status: "ended", host_id: "h", workspace_id: "w", agent_id: "a", started_by: "admin/alice", created_at: "2026-11-01T10:00:00Z" };
  const lead = { project: "p", session_id: "s", agent_runtime: "paseo", status: "active", agent_id: "a", workspace: { workspace_id: "w", directory: "/repo", host_id: "h" } };
  const server = createServer(async (req, res) => {
    let body = ""; for await (const chunk of req) body += chunk;
    requests.push({ path: req.url!, method: req.method!, auth: req.headers.authorization, body: body ? JSON.parse(body) : undefined });
    res.setHeader("Content-Type", "application/json");
    const url = req.url!;
    res.statusCode = url.endsWith("/messages") && req.method === "POST" ? 201 : 200;
    res.end(JSON.stringify(url.endsWith("/answer") ? question : url.endsWith("/questions") ? [question] : url.endsWith("/messages") ? (req.method === "POST" ? message : [message]) : req.method === "DELETE" ? session : lead));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  assert.equal((await answerBoardQuestion({ serverUrl, ticketId: 9, number: 2, body: "The design." }, "admin-token")).status, "answered");
  assert.equal((await sendBoardMessage({ serverUrl, ticketId: 9, body: "Hello", interrupt: true })).label, "M1");
  const conversation = await readConversation({ serverUrl, ticketId: 9 });
  assert.deepEqual([conversation.questions.length, conversation.messages.length], [1, 1]);
  assert.equal((await startBoardLead({ serverUrl, project: "p", replace: true })).session_id, "s");
  assert.equal((await stopBoardLead({ serverUrl, project: "p" })).status, "ended");
  assert.deepEqual(requests.map(r => [r.method, r.path]), [
    ["POST", "/agency/api/v1/tickets/9/questions/Q2/answer"], ["POST", "/agency/api/v1/tickets/9/messages"],
    ["GET", "/agency/api/v1/tickets/9/questions"], ["GET", "/agency/api/v1/tickets/9/messages"],
    ["POST", "/agency/api/v1/projects/p/lead"], ["DELETE", "/agency/api/v1/projects/p/lead"],
  ]);
  assert.deepEqual(requests[0]!.body, { body: "The design." });
  assert.equal(requests[0]!.auth, "Bearer admin-token");
  assert.deepEqual(requests[1]!.body, { body: "Hello", interrupt: true });
  assert.deepEqual(requests[4]!.body, { server_url: serverUrl.slice(0, -1), replace: true });
});

test("reads a ticket's retros with the admin token and rejects an incompatible response", async t => {
  const requests: { path: string; auth?: string }[] = [];
  let body: unknown = [{ ticket_id: 9, number: 1, label: "R1", stage: "design", author: "admin/alice", body: "Operator view.", created_at: "2026-11-12T18:40:00Z" }];
  const server = createServer((req, res) => {
    requests.push({ path: req.url!, auth: req.headers.authorization });
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(body));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const retros = await readRetros({ serverUrl, ticketId: 9 }, "admin-token");
  assert.deepEqual(retros.map(r => r.label), ["R1"]);
  assert.deepEqual(requests, [{ path: "/agency/api/v1/tickets/9/retros", auth: "Bearer admin-token" }]);
  body = [{ label: 1 }];
  await assert.rejects(readRetros({ serverUrl, ticketId: 9 }), /incompatible retros/);
});

test("reads retro requests from the ticket and asks for retros with the admin token", async t => {
  const requests: { method?: string; path: string; auth?: string }[] = [];
  const request = { id: "A", agent_name: "developer", agent_id: "s1", status: "failed", attempts: 3, error: "paseo: agent not found", retros: [], created_at: "2026-11-12T18:40:00Z" };
  let ticket: unknown = { id: 9, title: "t", description: "", created_at: "2026-11-12T18:40:00Z", updated_at: "2026-11-12T18:40:00Z", retro_requests: [request] };
  const server = createServer((req, res) => {
    requests.push({ method: req.method, path: req.url!, auth: req.headers.authorization });
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(req.method === "POST" ? [{ ...request, status: "pending", attempts: 0, error: undefined }] : ticket));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const read = await readRetroRequests({ serverUrl, ticketId: 9 }, "admin-token");
  assert.deepEqual(read.map(r => [r.agent_name, r.status]), [["developer", "failed"]]);
  const asked = await requestBoardRetros({ serverUrl, ticketId: 9 }, "admin-token");
  assert.deepEqual(asked.map(r => r.status), ["pending"]);
  assert.deepEqual(requests, [{ method: "GET", path: "/agency/api/v1/tickets/9", auth: "Bearer admin-token" }, { method: "POST", path: "/agency/api/v1/tickets/9/retros/requests", auth: "Bearer admin-token" }]);
  ticket = { id: 9, title: "t", description: "", created_at: "x", updated_at: "x" };
  assert.deepEqual(await readRetroRequests({ serverUrl, ticketId: 9 }), []);
  ticket = { id: 9, retro_requests: [{ id: 1 }] };
  await assert.rejects(readRetroRequests({ serverUrl, ticketId: 9 }), /incompatible retro requests/);
});

test("reads a project's retros with the admin token and rejects an incompatible response", async t => {
  const requests: { path: string; auth?: string }[] = [];
  let body: unknown = [{ ticket_id: 9, ticket_title: "t", ticket_workflow: "feature", ticket_archived: true, number: 1, label: "R1", stage: "done", author: "admin/alice", body: "x", created_at: "2026-11-12T18:40:00Z" }];
  const server = createServer((req, res) => {
    requests.push({ path: req.url!, auth: req.headers.authorization });
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(body));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const retros = await readProjectRetros({ serverUrl, project: "example project" }, "admin-token");
  assert.deepEqual(retros.map(r => [r.ticket_id, r.ticket_archived]), [[9, true]]);
  assert.deepEqual(requests, [{ path: "/agency/api/v1/projects/example%20project/retros", auth: "Bearer admin-token" }]);
  body = [{ ticket_id: 9, label: "R1" }];
  await assert.rejects(readProjectRetros({ serverUrl, project: "p" }), /incompatible project retros/);
});

test("reads one page of a ticket's trace, maps 503 to disabled and explains the other failures", async t => {
  const requests: { path: string; auth?: string }[] = [];
  let status = 200;
  let body: unknown = { ticket_id: 9, spans: [{ trace_id: "a".repeat(32), span_id: "b".repeat(16), name: "POST /x", kind: "server", start_time: "2026-11-13T21:06:56.045123456Z", status: "ok", attributes: [{ key: "agency.operation", type: "string", value: "createTicket" }] }], next_page_token: "next" };
  const server = createServer((req, res) => {
    requests.push({ path: req.url!, auth: req.headers.authorization });
    res.statusCode = status;
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify(body));
  });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const traceId = "c".repeat(32);
  const page = await readTicketTrace({ serverUrl, ticketId: 9, since: "2026-11-13T21:00:00Z", traceId, pageToken: "tok" }, "admin-token");
  assert.equal(page.disabled, false);
  assert.equal(page.spans.length, 1);
  assert.equal(page.next_page_token, "next");
  const url = new URL(requests[0].path, "http://x");
  assert.equal(url.pathname, "/agency/api/v1/tickets/9/trace");
  assert.deepEqual(Object.fromEntries(url.searchParams), { since: "2026-11-13T21:00:00Z", trace_id: traceId, page_token: "tok", limit: "1000" });
  assert.equal(requests[0].auth, "Bearer admin-token");

  status = 503; body = { error: "ticket trace disabled" };
  assert.deepEqual(await readTicketTrace({ serverUrl, ticketId: 9 }), { disabled: true, spans: [] });
  status = 404; body = { error: "not found" };
  await assert.rejects(readTicketTrace({ serverUrl, ticketId: 9 }), /server predates ticket traces/);
  status = 400; body = { error: "invalid since" };
  await assert.rejects(readTicketTrace({ serverUrl, ticketId: 9 }), /HTTP 400: invalid since/);
  status = 200; body = { ticket_id: 9 };
  await assert.rejects(readTicketTrace({ serverUrl, ticketId: 9 }), /incompatible trace/);
  body = { ticket_id: 9, spans: [{ trace_id: "a", name: "x" }] };
  await assert.rejects(readTicketTrace({ serverUrl, ticketId: 9 }), /incompatible trace/);
});

test("HTTP errors carry the status and keep their message", async t => {
  const server = createServer((_req, res) => { res.statusCode = 409; res.setHeader("Content-Type", "application/json"); res.end(JSON.stringify({ error: "busy" })); });
  server.listen(0, "127.0.0.1"); await once(server, "listening");
  t.after(() => { server.closeAllConnections(); server.close(); });
  const serverUrl = `http://127.0.0.1:${(server.address() as AddressInfo).port}/agency/`;
  const error = await listTicketVerifications({ serverUrl, ticketId: 9 }).catch(e => e);
  assert.ok(error instanceof AgencyHttpError);
  assert.equal(error.status, 409);
  assert.equal(error.message, "Agency server returned HTTP 409: busy");
});
