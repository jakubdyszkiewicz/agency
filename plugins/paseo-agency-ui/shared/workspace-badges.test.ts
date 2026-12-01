import assert from "node:assert/strict";
import { test } from "node:test";
import type { Ticket } from "./board.ts";
import { ticketBadges, workspaceTicket, workspaceTickets } from "./workspace-badges.ts";

const at = "2026-11-29T10:00:00Z";
const session = (workspace_id?: string, name = "developer") => ({ name, runtime: "paseo" as const, host_id: "h", workspace_id, agent_id: `a-${name}-${workspace_id}`, claimed_at: at });
const ticket = (id: number, extra: Partial<Ticket> = {}): Ticket => ({ id, title: `T${id}`, description: "", stage: "design", created_at: at, updated_at: at, agent: session("wks_1"), ...extra });
const find = (tickets: Ticket[], ws: string) => workspaceTicket(workspaceTickets({ tickets }), ws)?.id;
const badges = (t: Ticket) => ticketBadges(t).map(({ label, tone, icon, accessibilityLabel }) => ({ label, tone, icon, accessibilityLabel }));

test("a workspace maps to the ticket its current agent works in", () => {
  const tickets = [ticket(1), ticket(2, { agent: session("wks_2") }), ticket(3, { agent: undefined }), ticket(4, { agent: session(undefined) })];
  assert.equal(find(tickets, "wks_1"), 1);
  assert.equal(find(tickets, "wks_2"), 2);
  assert.equal(find(tickets, "wks_other"), undefined);
  assert.equal(find(tickets, ""), undefined);
});

test("a ticket claimed into a second workspace leaves the first one empty", () => {
  const moved = ticket(1, { agent: session("wks_2"), agents: [session("wks_2"), session("wks_1", "reviewer")] });
  assert.equal(find([moved], "wks_2"), 1);
  assert.equal(find([moved], "wks_1"), undefined);
});

test("archived tickets show nothing", () => {
  assert.equal(find([ticket(1, { archived_at: at })], "wks_1"), undefined);
});

test("tickets sharing a workspace: not done first, then newest update, then highest ID", () => {
  const done = ticket(9, { status: "done", terminal: true, stage: "done", updated_at: "2026-11-29T12:00:00Z" });
  assert.equal(find([done, ticket(1)], "wks_1"), 1);
  assert.equal(find([ticket(1), ticket(2, { updated_at: "2026-11-29T11:00:00Z" })], "wks_1"), 2);
  assert.equal(find([ticket(3), ticket(4)], "wks_1"), 4);
});

test("the index is built once per snapshot", () => {
  const snapshot = { tickets: [ticket(1)] };
  assert.equal(workspaceTickets(snapshot), workspaceTickets(snapshot));
  assert.notEqual(workspaceTickets(snapshot), workspaceTickets({ tickets: snapshot.tickets }));
});

test("ticket badge shows ID and stage; done shows the ID only", () => {
  assert.deepEqual(ticketBadges(ticket(51))[0], { key: "ticket", label: "#51 design", tone: "muted", icon: "Ticket", accessibilityLabel: "Agency ticket 51, stage design" });
  const done = ticketBadges(ticket(45, { status: "done", terminal: true, stage: "done" }))[0]!;
  assert.equal(done.label, "#45");
  assert.equal(done.accessibilityLabel, "Agency ticket 45");
});

test("working states", () => {
  assert.deepEqual(badges(ticket(1, { status: "working" }))[1], { label: "working", tone: "info", icon: "Play", accessibilityLabel: "Agent working" });
  assert.deepEqual(badges(ticket(1))[1], { label: "working", tone: "info", icon: "Play", accessibilityLabel: "Agent working" }); // no server status
  const verification = (from: string) => ({ id: "v", from, to: "implement", status: "running", started_at: at });
  assert.deepEqual(badges(ticket(1, { status: "working", verification: verification("design") }))[1], { label: "checks running", tone: "info", icon: "RotateCw", accessibilityLabel: "Agency is running the checks for design → implement" });
  assert.equal(badges(ticket(1, { status: "working", verification: verification("earlier") }))[1]!.label, "working");
  const review = { id: "r", status: "reviewing" as const, round: 2, max_rounds: 3 } as NonNullable<Ticket["review"]>;
  assert.deepEqual(badges(ticket(1, { status: "working", review }))[1], { label: "review 2/3", tone: "info", icon: "Eye", accessibilityLabel: "Review round 2 of 3" });
  const pr = { number: 49, stage: "design", status: "watching", round: 2, max_rounds: 5, round_open: true, ready: false, checks: { total: 0, passed: 0, failed: 0, pending: 0 },
    items: [{ label: "a", kind: "thread", url: "", status: "open" }, { label: "b", kind: "thread", url: "", status: "open" }, { label: "c", kind: "check", url: "", status: "open" }] } as unknown as NonNullable<Ticket["pull_request"]>;
  assert.deepEqual(badges(ticket(1, { status: "working", pull_request: pr }))[1], { label: "round 2/5", tone: "info", icon: "GitPullRequest", accessibilityLabel: "PR #49 round 2 of 5: 2 threads, 1 failed check" });
});

test("needs you states are warnings with the board's reason", () => {
  const needs = (accessibilityLabel: string) => ({ label: "needs you", tone: "warning", icon: "CircleAlert", accessibilityLabel });
  assert.deepEqual(badges(ticket(1, { status: "awaiting_gate" }))[1], needs("Waiting for your acceptance"));
  assert.deepEqual(badges(ticket(1, { status: "awaiting_gate", review: { status: "escalated", round: 1, max_rounds: 3 } as NonNullable<Ticket["review"]> }))[1], needs("Review needs your decision"));
  assert.deepEqual(badges(ticket(1, { status: "awaiting_gate", pull_request: { status: "escalated" } as NonNullable<Ticket["pull_request"]> }))[1], needs("Pull request needs your decision"));
  assert.deepEqual(badges(ticket(1, { status: "awaiting_gate", pull_request: { status: "watching", ready: true } as NonNullable<Ticket["pull_request"]> }))[1], needs("Waiting for merge"));
  assert.deepEqual(badges(ticket(1, { status: "awaiting_input", question: { needs_admin: true } as NonNullable<Ticket["question"]> }))[1], needs("Question needs your answer"));
  assert.deepEqual(badges(ticket(1, { status: "awaiting_input", agent_state: { agent_id: "x", state: "running", pending_permissions: ["write"], since: at, observed_at: at } }))[1], needs("Agent needs permission"));
});

test("failed, lead, external, backlog and done", () => {
  assert.deepEqual(badges(ticket(1, { status: "failed", handoff: { id: "h", from_agent: "a", to_agent: "b", stage: "design", status: "failed", attempts: 1 } }))[1], { label: "failed", tone: "danger", icon: "TriangleAlert", accessibilityLabel: "Handoff failed" });
  assert.deepEqual(badges(ticket(1, { status: "awaiting_lead" }))[1], { label: "asked lead", tone: "muted", icon: "MessageCircleQuestion", accessibilityLabel: "Waiting for the project lead" });
  const pr = (pending: number) => ({ number: 49, status: "watching", checks: { total: 7, passed: 5, failed: 0, pending } }) as NonNullable<Ticket["pull_request"]>;
  assert.deepEqual(badges(ticket(1, { status: "awaiting_external", pull_request: pr(2) }))[1], { label: "CI 5/7", tone: "muted", icon: "GitPullRequest", accessibilityLabel: "PR #49: waiting for CI" });
  assert.deepEqual(badges(ticket(1, { status: "awaiting_external", pull_request: pr(0) }))[1], { label: "watching PR", tone: "muted", icon: "GitPullRequest", accessibilityLabel: "PR #49: waiting for reviewers" });
  assert.deepEqual(badges(ticket(1, { status: "backlog" }))[1], { label: "backlog", tone: "muted", icon: "Inbox", accessibilityLabel: "Backlog" });
  assert.deepEqual(badges(ticket(1, { status: "done" }))[1], { label: "done", tone: "success", icon: "CircleCheck", accessibilityLabel: "Done" });
});

test("labels stay short", () => {
  for (const status of ["backlog", "working", "awaiting_lead", "awaiting_gate", "awaiting_input", "awaiting_external", "failed", "done"] as const)
    assert.ok(ticketBadges(ticket(1, { status }))[1]!.label.length <= 15, status);
});
