import assert from "node:assert/strict";
import { test } from "node:test";
import { agentLinkState, boardGroups, canDispatch, snapshotSchema, stageOrder, ticketSchema, type Snapshot, type Ticket } from "./board.ts";

test("groups independent workflows and unassigned tickets without mixing same-named stages", () => {
  const workflow = { initialStage: "design", stages: [{ name:"done", terminal:true }, {name:"implement"}, {name:"design"}], transitions: [{ from: "design", to: "implement" }, { from: "implement", to: "done" }, { from: "done", to: "design" }] };
  assert.deepEqual(stageOrder(workflow), ["design", "implement", "done"]);
  assert.deepEqual(stageOrder({ ...workflow, initialStage: "backlog", stages: [{name:"backlog"}, ...workflow.stages], transitions: [{from: "backlog", to: "design"}, ...workflow.transitions] }), ["backlog", "design", "implement", "done"]);
  assert.deepEqual(stageOrder({ ...workflow, transitions: [] }), ["design", "implement", "done"]);
  const ticket = (id: number, project?: string, name?: string): Ticket => ({ id, project, workflow: name, stage: project ? "done" : undefined, title: `Ticket ${id}`, description: "Searchable description", created_at: "2026-10-31T09:00:00Z", updated_at: "2026-10-31T09:00:00Z" });
  const snapshot: Snapshot = {
    projects: [{ apiVersion: "awf/v1", kind: "Project", metadata: { project: "a" }, spec: { workflows: { feature: workflow, bugfix: workflow } } }, { apiVersion: "awf/v1", kind: "Project", metadata: { project: "b" }, spec: { workflows: { feature: workflow } } }],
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

test("dispatch is available only for unclaimed backlog tickets with a configured Paseo project", () => {
  const snapshot = snapshotSchema.parse({ projects: [{ apiVersion: "awf/v1", kind: "Project", metadata: { project: "a" }, spec: { agentRuntime: { type: "paseo", paseo: { projectKey: "project-a" } }, agents:[{name:"developer", provider:{kind:"codex",codex:{}}}], workflows: {feature:{initialStage:"backlog",startStage:"design",stages:[{name:"design",agent:"developer"}]}} } }], tickets: [] });
  const ticket: Ticket = { id: 1, title: "Backlog", description: "", project: "a", workflow: "feature", stage: "backlog", created_at: "now", updated_at: "now" };
  assert.equal(canDispatch(ticket, snapshot.projects), true);
  assert.equal(canDispatch({ ...ticket, stage: "design" }, snapshot.projects), false);
  assert.equal(canDispatch({ ...ticket, project: "other-server" }, snapshot.projects), false);
  assert.equal(canDispatch({ ...ticket, agent: { runtime: "paseo", host_id: "host", agent_id: "agent", claimed_at: "now" } }, snapshot.projects), false);
  assert.equal(canDispatch(ticket, [{ ...snapshot.projects[0]!, spec: { workflows: {} } }]), false);
});

test("board snapshots preserve pending human gates and wake-up errors", () => {
  const ticket = ticketSchema.parse({ id: 9, title: "Awaiting acceptance", description: "", stage: "design", created_at: "now", updated_at: "now", human_gates: [
    { id: "gate", ticket_id: 9, stage: "design", to: "implement", name: "human-acceptance", attempt_id: "attempt", status: "pending", created_at: "now" },
    { id: "accepted", ticket_id: 9, stage: "design", to: "implement", name: "other", attempt_id: "attempt", status: "accepted", created_at: "now", accepted_at: "now", wakeup: { status: "failed", attempts: 2, error: "Paseo unavailable" } },
  ] });
  assert.equal(ticket.human_gates?.[0]?.status, "pending");
  assert.equal(ticket.human_gates?.[1]?.wakeup?.error, "Paseo unavailable");
});

test("snapshots preserve named sessions and pending handoff state", () => {
  const agent={name:"developer",runtime:"paseo",host_id:"host",workspace_id:"workspace",agent_id:"dev",claimed_at:"now"};
  const ticket=ticketSchema.parse({
    id:9,title:"Handoff",description:"",created_at:"now",updated_at:"now",
    agent,agents:[agent,{...agent,name:"tester",agent_id:"test"}],
    next_action:"yield",handoff:{id:"handoff",from_agent:"developer",to_agent:"tester",stage:"testing",status:"failed",attempts:3,error:"runtime unavailable"},
  });
  assert.equal(ticket.agents?.length,2);
  assert.equal(ticket.agent?.name,"developer");
  assert.equal(ticket.handoff?.error,"runtime unavailable");
  assert.equal(ticket.next_action,"yield");
});
