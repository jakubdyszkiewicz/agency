import assert from "node:assert/strict";
import { test } from "node:test";
import { agentLinkState, agentStateLabel, attentionReason, boardGroups, canDispatch, escalatedFindings, findingStatusLabels, inProgress, projectSummaries, relativeTime, reviewBadge, reviewSchema, reviewTurnLabel, snapshotSchema, stageOrder, stageReviews, ticketPhase, ticketStages, ticketStatus, ticketSchema, type Snapshot, type Ticket } from "./board.ts";

test("groups independent workflows and unassigned tickets without mixing same-named stages", () => {
  const workflow = { stages: [{ name:"design" }, {name:"implement"}] };
  assert.deepEqual(stageOrder(workflow), ["backlog", "design", "implement", "done"]);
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
  const snapshot = snapshotSchema.parse({ projects: [{ apiVersion: "awf/v1", kind: "Project", metadata: { project: "a" }, spec: { agentRuntime: { type: "paseo", paseo: { projectKey: "project-a" } }, agents:[{name:"developer", provider:{kind:"codex",codex:{}}}], workflows: {feature:{stages:[{name:"design",agent:"developer"}]}} } }], tickets: [] });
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

test("in-progress view groups tickets by their server status with attention first", () => {
  const workflow = { stages: [{ name: "build" }] };
  const base = { description: "", created_at: "2026-10-31T09:00:00Z" };
  const gate = { id: "g", ticket_id: 3, stage: "build", to: "done", name: "acceptance", attempt_id: "a", status: "pending" as const, created_at: base.created_at };
  const snapshot: Snapshot = {
    projects: ["a", "b"].map(project => ({ apiVersion: "awf/v1" as const, kind: "Project" as const, metadata: { project }, spec: { workflows: { feature: workflow } } })),
    tickets: [
      { ...base, id: 1, title: "Queued", project: "a", workflow: "feature", stage: "backlog", status: "backlog", updated_at: "2026-10-31T10:00:00Z" },
      { ...base, id: 2, title: "Older work", project: "a", workflow: "feature", stage: "build", status: "working", updated_at: "2026-10-31T10:00:00Z" },
      { ...base, id: 3, title: "Gated", project: "b", workflow: "feature", stage: "build", status: "awaiting_gate", status_reason: "Waiting for acceptance of acceptance (build → done)", human_gates: [gate], updated_at: "2026-10-31T09:30:00Z" },
      { ...base, id: 4, title: "Newer work", project: "b", workflow: "feature", stage: "build", status: "working", updated_at: "2026-10-31T11:00:00Z" },
      { ...base, id: 5, title: "Finished", project: "b", workflow: "feature", stage: "done", terminal: true, status: "done", updated_at: "2026-11-31T11:00:00Z" },
      { ...base, id: 6, title: "Asking", project: "a", workflow: "feature", stage: "build", status: "awaiting_input", status_reason: "The developer agent stopped without moving the ticket and is waiting for input", updated_at: "2026-10-31T12:00:00Z" },
      { ...base, id: 7, title: "Crashed", project: "a", workflow: "feature", stage: "build", status: "failed", updated_at: "2026-10-31T08:00:00Z" },
    ],
  };
  const view = inProgress(snapshot, "");
  assert.deepEqual(view.attention.map(t => t.id), [6, 3, 7]);
  assert.deepEqual(view.working.map(t => t.id), [4, 2]);
  assert.deepEqual(inProgress(snapshot, "older").working.map(t => t.id), [2]);
  assert.deepEqual(inProgress(snapshot, "waiting for input").attention.map(t => t.id), [6]);
  assert.deepEqual(projectSummaries(snapshot), [
    { project: "a", backlog: 1, active: 3, done: 0, attention: 2 },
    { project: "b", backlog: 0, active: 2, done: 1, attention: 1 },
  ]);
  assert.deepEqual(ticketStages(snapshot.tickets[1], snapshot.projects), ["build", "done"]);
  assert.equal(attentionReason(snapshot.tickets[2]), "Waiting for your acceptance");
  assert.equal(attentionReason({ ...snapshot.tickets[5], agent: { runtime: "paseo", host_id: "h", agent_id: "a", claimed_at: "now" } }), "Agent is waiting for input");
  assert.equal(attentionReason(snapshot.tickets[5]), "No agent assigned");
  assert.equal(attentionReason(snapshot.tickets[6]), "Agent stopped");
  assert.equal(attentionReason({ ...snapshot.tickets[6], handoff: { id: "h", from_agent: "a", to_agent: "b", stage: "build", status: "failed", attempts: 3 } }), "Handoff failed");
  assert.equal(attentionReason(snapshot.tickets[1]), null);
});

test("tickets from servers without statuses fall back to coarse statuses", () => {
  const base: Ticket = { id: 1, title: "Legacy", description: "", project: "a", workflow: "feature", created_at: "now", updated_at: "now" };
  const agent = { runtime: "paseo" as const, host_id: "host", agent_id: "agent", claimed_at: "now" };
  assert.equal(ticketStatus({ ...base, stage: "backlog" }), "backlog");
  assert.equal(ticketStatus({ ...base, stage: "backlog", agent }), "working");
  assert.equal(ticketStatus({ ...base, stage: "build" }), "working");
  assert.equal(ticketStatus({ ...base, stage: "done", terminal: true }), "done");
  assert.equal(ticketPhase({ ...base, stage: "done", terminal: true, archived_at: "2026-11-01T00:00:00Z" }), "archived");
  assert.equal(ticketPhase({ ...base, stage: "build", status: "awaiting_input" }), "active");
});

test("agent state labels describe the current agent", () => {
  const now = Date.parse("2026-11-08T12:00:00Z");
  const agent = { runtime: "paseo" as const, host_id: "host", agent_id: "agent", claimed_at: "now" };
  const state = (value: object) => ticketSchema.parse({ id: 1, title: "T", description: "", created_at: "now", updated_at: "now", agent,
    agent_state: { agent_id: "agent", state: "idle", since: "2026-11-08T11:56:00Z", observed_at: "2026-11-08T12:00:00Z", ...value } });
  assert.equal(agentStateLabel(state({}), now), "idle 4m");
  assert.equal(agentStateLabel(state({ since: "2026-11-08T11:59:58Z" }), now), "idle");
  assert.equal(agentStateLabel(state({ state: "running", pending_permissions: ["Bash"] }), now), "waiting for permission");
  assert.equal(agentStateLabel(state({ state: "closed" }), now), "inactive");
  assert.equal(agentStateLabel(state({ agent_id: "previous" }), now), null);
});

test("relative times stay short", () => {
  const now = Date.parse("2026-11-01T12:00:00Z");
  assert.equal(relativeTime("2026-11-01T11:59:50Z", now), "just now");
  assert.equal(relativeTime("2026-11-01T11:55:00Z", now), "5m ago");
  assert.equal(relativeTime("2026-11-01T09:00:00Z", now), "3h ago");
  assert.equal(relativeTime("2026-10-29T12:00:00Z", now), "3d ago");
});

const reviewSummary = { id: "r1", ticket_id: 7, stage: "design", status: "changes_requested" as const, round: 2, max_rounds: 3, turn: "stage_agent" as const, stage_agent: "developer", reviewer: "design-review", reviewer_agent: "reviewer",
  open_blocking_findings: 1, base_commit: "0".repeat(40), head_commit: "a".repeat(40), created_at: "2026-11-09T10:00:00Z" };
const finding = (number: number, status: string, severity = "blocking") => ({ number, reviewer: "design-review", round_opened: 1, severity, status, title: `Finding ${number}`, body: "Body", reopen_count: 0, comments: [] });

test("tickets carry their review and cards show its round", () => {
  const base = { id: 7, title: "Reviewed", description: "", created_at: "now", updated_at: "now", project: "a", workflow: "feature", stage: "design" };
  const ticket = ticketSchema.parse({ ...base, review: reviewSummary, status: "working" });
  assert.equal(reviewBadge(ticket), "Review 2/3");
  assert.equal(reviewTurnLabel(ticket.review!), "developer addresses the findings");
  assert.equal(reviewTurnLabel({ ...ticket.review!, status: "reviewing", turn: "reviewer" }), "reviewer is reviewing");
  assert.equal(reviewBadge({ ...ticket, review: { ...ticket.review!, status: "approved" } }), null, "an approved review is not in progress");
  assert.equal(reviewBadge({ ...ticket, archived_at: "now" }), null);
  assert.equal(reviewBadge(ticketSchema.parse(base)), null);
  const escalated = ticketSchema.parse({ ...base, review: { ...reviewSummary, status: "escalated", turn: "admin" }, status: "awaiting_gate" });
  assert.equal(reviewBadge(escalated), "Review 2/3");
  assert.equal(attentionReason(escalated), "Review needs your decision");
  assert.equal(attentionReason({ ...escalated, review: undefined }), "Waiting for your acceptance");
  assert.equal(ticketSchema.parse({ ...base, handoff: { id: "h", from_agent: "a", to_agent: "b", stage: "design", status: "sent", attempts: 1, purpose: "review_request", review_id: "r1" } }).handoff?.purpose, "review_request");
});

test("escalated findings and stage reviews are selected for the details view", () => {
  const review = reviewSchema.parse({ ...reviewSummary, status: "escalated", turn: "admin", rounds: [], findings: [finding(1, "escalated"), finding(2, "resolved"), finding(3, "escalated"), finding(4, "open", "suggestion")] });
  assert.deepEqual(escalatedFindings(review).map(f => f.number), [1, 3]);
  assert.deepEqual(escalatedFindings({ ...review, status: "approved" }), []);
  assert.equal(findingStatusLabels.escalated, "Needs decision");
  const make = (id: string, stage: string, status: string, created: string) => reviewSchema.parse({ ...reviewSummary, id, stage, status, created_at: created, rounds: [], findings: [] });
  const all = [make("old", "design", "canceled", "2026-11-09T09:00:00Z"), make("new", "design", "reviewing", "2026-11-09T10:00:00Z"), make("other", "implement", "approved", "2026-11-09T11:00:00Z")];
  const { current, earlier } = stageReviews(all, "design");
  assert.equal(current?.id, "new");
  assert.deepEqual(earlier.map(r => r.id), ["old"]);
  assert.equal(stageReviews(all, "implement").current?.id, "other");
  assert.equal(stageReviews(all, "nowhere").current, undefined);
  assert.equal(stageReviews([make("only", "design", "canceled", "2026-11-09T09:00:00Z")], "design").current?.id, "only");
});

test("workflow definitions keep a stage's review configuration", () => {
  const snapshot = snapshotSchema.parse({ projects: [{ apiVersion: "awf/v1", kind: "Project", metadata: { project: "a" }, spec: { workflows: { feature: { stages: [{ name: "design", agent: "developer", verification: { execution: "worker-workspace", review: { maxRounds: 3, reviewers: [{ name: "design-review", agent: "reviewer" }] } } }] } } } }], tickets: [] });
  assert.equal(snapshot.projects[0]!.spec.workflows.feature!.stages[0]!.verification?.review?.reviewers[0]?.agent, "reviewer");
});
