import assert from "node:assert/strict";
import { test } from "node:test";
import { agentLinkState, boardGroups, stageOrder, ticketSchema, type Snapshot, type Ticket } from "./board.ts";

test("groups independent workflows and unassigned tickets without mixing same-named stages", () => {
  const workflow = { initialStage: "design", stages: { done: { terminal: true }, implement: {}, design: {} }, transitions: [{ from: "design", to: "implement" }, { from: "implement", to: "done" }, { from: "done", to: "design" }] };
  assert.deepEqual(stageOrder(workflow), ["design", "implement", "done"]);
  assert.deepEqual(stageOrder({ ...workflow, initialStage: "backlog", stages: { backlog: {}, ...workflow.stages }, transitions: [{from: "backlog", to: "design"}, ...workflow.transitions] }), ["backlog", "design", "implement", "done"]);
  assert.deepEqual(stageOrder({ ...workflow, transitions: [] }), ["design", "implement", "done"]);
  const ticket = (id: number, project?: string, name?: string): Ticket => ({ id, project, workflow: name, stage: project ? "done" : undefined, title: `Ticket ${id}`, description: "Searchable description", created_at: "2026-10-31T09:00:00Z", updated_at: "2026-10-31T09:00:00Z" });
  const snapshot: Snapshot = {
    projects: [{ apiVersion: "awf/v1alpha1", kind: "ProjectWorkflows", metadata: { project: "a" }, spec: { workflows: { feature: workflow, bugfix: workflow } } }, { apiVersion: "awf/v1alpha1", kind: "ProjectWorkflows", metadata: { project: "b" }, spec: { workflows: { feature: workflow } } }],
    tickets: [ticket(1, "a", "feature"), ticket(2, "b", "feature"), ticket(3), ticket(4, "a", "bugfix")],
  };
  assert.deepEqual(boardGroups(snapshot, "", "", "").map(g => g.tickets.map(t => t.id)), [[1], [4], [2], [3]]);
  assert.deepEqual(boardGroups(snapshot, "a", "feature", "description").map(g => g.tickets.map(t => t.id)), [[1]]);
  assert.deepEqual(boardGroups(snapshot, "@unassigned", "", "3").map(g => g.tickets.map(t => t.id)), [[3]]);
  assert.equal(boardGroups(snapshot, "a", "", "no match").flatMap(g => g.tickets).length, 0);
});

test("agent links use the exact Paseo host and survive board validation", () => {
  const agent = { runtime: "paseo" as const, host_id: "host-b", workspace_id: "workspace", agent_id: "agent", claimed_at: "2026-10-31T09:00:00Z" };
  const parsed = ticketSchema.parse({ id: 1, title: "Linked", description: "", created_at: agent.claimed_at, updated_at: agent.claimed_at, agent });
  assert.deepEqual(parsed.agent, agent);
  assert.equal(agentLinkState(agent, [{ serverId: "host-a", status: "online" }], true).canOpen, false);
  assert.equal(agentLinkState(agent, [{ serverId: "host-b", status: "offline" }], true).label, "Paseo host is offline");
  assert.equal(agentLinkState(agent, [{ serverId: "host-b", status: "online" }], true).canOpen, true);
  assert.equal(agentLinkState(agent, [{ serverId: "host-b", status: "online" }], false).canOpen, false);
  assert.equal(agentLinkState(undefined, [], true).label, "No agent linked");
});
