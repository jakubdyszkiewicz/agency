import assert from "node:assert/strict";
import { test } from "node:test";
import { agentLinkState, attentionReason, boardGroups, canDispatch, inProgress, projectSummaries, relativeTime, snapshotSchema, stageOrder, ticketPhase, ticketStages, ticketSchema, type Snapshot, type Ticket } from "./board.ts";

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

test("in-progress view lists active tickets across projects with attention first", () => {
  const workflow = { initialStage: "backlog", stages: [{ name: "backlog" }, { name: "build" }, { name: "done", terminal: true }], transitions: [{ from: "backlog", to: "build" }, { from: "build", to: "done" }] };
  const base = { description: "", created_at: "2026-10-31T09:00:00Z" };
  const gate = { id: "g", ticket_id: 3, stage: "build", to: "done", name: "acceptance", attempt_id: "a", status: "pending" as const, created_at: base.created_at };
  const snapshot: Snapshot = {
    projects: ["a", "b"].map(project => ({ apiVersion: "awf/v1" as const, kind: "Project" as const, metadata: { project }, spec: { workflows: { feature: workflow } } })),
    tickets: [
      { ...base, id: 1, title: "Queued", project: "a", workflow: "feature", stage: "backlog", updated_at: "2026-10-31T10:00:00Z" },
      { ...base, id: 2, title: "Older work", project: "a", workflow: "feature", stage: "build", updated_at: "2026-10-31T10:00:00Z" },
      { ...base, id: 3, title: "Gated", project: "b", workflow: "feature", stage: "build", human_gates: [gate], updated_at: "2026-10-31T09:30:00Z" },
      { ...base, id: 4, title: "Newer work", project: "b", workflow: "feature", stage: "build", updated_at: "2026-10-31T11:00:00Z" },
      { ...base, id: 5, title: "Finished", project: "b", workflow: "feature", stage: "done", terminal: true, updated_at: "2026-10-31T11:00:00Z" },
    ],
  };
  const view = inProgress(snapshot, "");
  assert.deepEqual(view.attention.map(t => t.id), [3]);
  assert.deepEqual(view.working.map(t => t.id), [4, 2]);
  assert.deepEqual(inProgress(snapshot, "older").working.map(t => t.id), [2]);
  assert.deepEqual(projectSummaries(snapshot), [
    { project: "a", backlog: 1, active: 1, done: 0, attention: 0 },
    { project: "b", backlog: 0, active: 2, done: 1, attention: 1 },
  ]);
  assert.deepEqual(ticketStages(snapshot.tickets[1], snapshot.projects), ["build", "done"]);
  assert.equal(ticketPhase({ ...snapshot.tickets[4], archived_at: "2026-11-01T00:00:00Z" }), "archived");
  assert.equal(attentionReason({ ...snapshot.tickets[1], handoff: { id: "h", from_agent: "a", to_agent: "b", stage: "build", status: "failed", attempts: 3 } }), "Handoff failed");
});

test("relative times stay short", () => {
  const now = Date.parse("2026-11-01T12:00:00Z");
  assert.equal(relativeTime("2026-11-01T11:59:50Z", now), "just now");
  assert.equal(relativeTime("2026-11-01T11:55:00Z", now), "5m ago");
  assert.equal(relativeTime("2026-11-01T09:00:00Z", now), "3h ago");
  assert.equal(relativeTime("2026-10-29T12:00:00Z", now), "3d ago");
});
