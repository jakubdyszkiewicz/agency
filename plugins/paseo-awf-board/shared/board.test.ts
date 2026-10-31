import assert from "node:assert/strict";
import { test } from "node:test";
import { boardGroups, stageOrder, type Snapshot, type Ticket } from "./board.ts";

test("groups independent workflows and unassigned tickets without mixing same-named stages", () => {
  const workflow = { initialStage: "design", stages: { done: { terminal: true }, implement: {}, design: {} }, transitions: [{ from: "design", to: "implement" }, { from: "implement", to: "done" }, { from: "done", to: "design" }] };
  assert.deepEqual(stageOrder(workflow), ["design", "implement", "done"]);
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
