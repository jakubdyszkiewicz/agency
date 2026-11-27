import assert from "node:assert/strict";
import { test } from "node:test";
import { answerableQuestion, collectingRetrosLabel, canMessageWorker, conversationOf, createdByLabel, leadStatus, senderLabel, retroAuthor, retroRequestSchema, retroRequestState, retroSchema, canMoveOn, canResumePullRequest, checksBadge, openItemsLabel, pullRequestCard, statusLabels, agentLinkState, agentStateLabel, attentionReason, boardGroups, canDispatch, escalatedFindings, findingStatusLabel, findingStatusLabels, suggestionDecision, inProgress, projectRetroSchema, projectRetroView, projectSummaries, relativeTime, reviewBadge, reviewSchema, reviewTurnLabel, snapshotSchema, stageOrder, stageReviews, ticketPhase, ticketStages, ticketStatus, ticketSchema, type Snapshot, type Ticket } from "./board.ts";

test("groups independent workflows and unassigned tickets without mixing same-named stages", () => {
  const workflow = { stages: [{ name:"design" }, {name:"implement"}] };
  assert.deepEqual(stageOrder(workflow), ["backlog", "design", "implement", "done"]);
  const ticket = (id: number, project?: string, name?: string): Ticket => ({ id, project, workflow: name, stage: project ? "done" : undefined, title: `Ticket ${id}`, description: "Searchable description", created_at: "2026-10-31T09:00:00Z", updated_at: "2026-10-31T09:00:00Z" });
  const snapshot: Snapshot = {
    projects: [{ apiVersion: "agency/v1", kind: "Project", metadata: { project: "a" }, spec: { repository: "github.com/acme/a", workflows: { feature: workflow, bugfix: workflow } } }, { apiVersion: "agency/v1", kind: "Project", metadata: { project: "b" }, spec: { repository: "github.com/acme/a", workflows: { feature: workflow } } }],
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
  const snapshot = snapshotSchema.parse({ projects: [{ apiVersion: "agency/v1", kind: "Project", metadata: { project: "a" }, spec: { repository: "github.com/acme/a", agentRuntime: { type: "paseo", paseo: { projectKey: "project-a" } }, agents:[{name:"developer", provider:{kind:"codex",codex:{}}}], workflows: {feature:{stages:[{name:"design",agent:"developer"}]}} } }], tickets: [] });
  const ticket: Ticket = { id: 1, title: "Backlog", description: "", project: "a", workflow: "feature", stage: "backlog", created_at: "now", updated_at: "now" };
  assert.equal(canDispatch(ticket, snapshot.projects), true);
  assert.equal(canDispatch({ ...ticket, stage: "design" }, snapshot.projects), false);
  assert.equal(canDispatch({ ...ticket, project: "other-server" }, snapshot.projects), false);
  assert.equal(canDispatch({ ...ticket, agent: { runtime: "paseo", host_id: "host", agent_id: "agent", claimed_at: "now" } }, snapshot.projects), false);
  assert.equal(canDispatch(ticket, [{ ...snapshot.projects[0]!, spec: { repository: "github.com/acme/a", workflows: {} } }]), false);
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
    projects: ["a", "b"].map(project => ({ apiVersion: "agency/v1" as const, kind: "Project" as const, metadata: { project }, spec: { repository: "github.com/acme/a", workflows: { feature: workflow } } })),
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
  const snapshot = snapshotSchema.parse({ projects: [{ apiVersion: "agency/v1", kind: "Project", metadata: { project: "a" }, spec: { repository: "github.com/acme/a", workflows: { feature: { stages: [{ name: "design", agent: "developer", verification: { execution: "worker-workspace", review: { maxRounds: 3, reviewers: [{ name: "design-review", agent: "reviewer" }] } } }] } } } }], tickets: [] });
  assert.equal(snapshot.projects[0]!.spec.workflows.feature!.stages[0]!.verification?.review?.reviewers[0]?.agent, "reviewer");
});

const prBase = { id: "w1", ticket_id: 5, stage: "pr", repository: "github.com/acme/a", number: 12, url: "https://github.com/acme/a/pull/12", status: "watching" as const, agent_login: "bot", head_branch: "f", base_branch: "main", round: 1, max_rounds: 20, round_open: false, ready: false, checks: { total: 7, passed: 5, failed: 0, pending: 2 } };
const prTicket = (pull_request?: Record<string, unknown>, rest: Partial<Ticket> = {}): Ticket => ticketSchema.parse({
  id: 5, title: "PR", description: "", created_at: "2026-11-01T09:00:00Z", updated_at: "2026-11-01T09:00:00Z", project: "a", workflow: "feature", stage: "pr",
  ...(pull_request ? { pull_request: { ...prBase, ...pull_request } } : {}), ...rest,
});
const item = (label: string, kind: "thread" | "comment" | "check", status: "open" | "answered" | "resolved" = "open") => ({ label, kind, url: "https://github.com/x", status });

test("pull request cards show the PR, CI progress, open items and readiness", () => {
  assert.deepEqual(checksBadge(prTicket({}).pull_request!), { label: "CI 5/7", tone: "muted" });
  const ticket = prTicket({ checks: { total: 7, passed: 5, failed: 1, pending: 1 }, items: [item("T1", "thread"), item("T2", "thread"), item("K1", "check"), item("C1", "comment", "answered")] });
  assert.deepEqual(pullRequestCard(ticket), { number: 12, url: prBase.url, status: "watching", checks: { label: "CI 5/7", tone: "danger" }, items: "2 threads, 1 failed check", ready: false });
  assert.equal(pullRequestCard(prTicket({ checks: { total: 3, passed: 3, failed: 0, pending: 0 }, ready: true }))?.ready, true);
  assert.equal(pullRequestCard(prTicket({ checks: { total: 0, passed: 0, failed: 0, pending: 0 } }))?.checks, null);
  assert.equal(pullRequestCard(prTicket({ status: "merged" })), null);
  assert.equal(pullRequestCard(prTicket()), null);
  assert.equal(openItemsLabel([item("T1", "thread", "resolved")]), null);
  assert.equal(openItemsLabel([item("C1", "comment")]), "1 comment");
});

test("awaiting_external needs no attention and is listed apart", () => {
  const waiting = prTicket({}, { status: "awaiting_external", status_reason: "PR #12: waiting for CI" });
  assert.equal(ticketStatus(waiting), "awaiting_external");
  assert.equal(ticketPhase(waiting), "active");
  assert.equal(attentionReason(waiting), null);
  assert.equal(statusLabels.awaiting_external, "Waiting for CI or reviewers");
  const snapshot: Snapshot = { projects: [], tickets: [waiting] };
  const view = inProgress(snapshot, "");
  assert.deepEqual([view.attention.length, view.working.length, view.waiting.map(t => t.id)], [0, 0, [5]]);
  assert.equal(attentionReason(prTicket({ status: "escalated" }, { status: "awaiting_gate" })), "Pull request needs your decision");
  assert.equal(attentionReason(prTicket({ status: "closed" }, { status: "awaiting_input" })), "Pull request closed");
});

test("admins can resume escalated or closed watches and move on from closed or missing pull requests", () => {
  const workflow = { stages: [{ name: "pr", agent: "developer", pullRequest: { maxRounds: 5 } }] };
  assert.equal(canResumePullRequest(prTicket({ status: "escalated" })), true);
  assert.equal(canResumePullRequest(prTicket({ status: "closed" })), true);
  assert.equal(canResumePullRequest(prTicket({ status: "watching" })), false);
  assert.equal(canMoveOn(prTicket({ status: "closed" }), workflow), true);
  assert.equal(canMoveOn(prTicket({ status: "watching" }), workflow), false);
  assert.equal(canMoveOn(prTicket({ status: "escalated" }), workflow), false);
  assert.equal(canMoveOn(prTicket(undefined, { status: "failed" }), workflow), true);
  assert.equal(canMoveOn(prTicket(undefined, { status: "working" }), workflow), false);
  assert.equal(canMoveOn(prTicket(undefined, { status: "failed" }), { stages: [{ name: "pr" }] }), false);
});

const question = (over: Partial<NonNullable<Ticket["question"]>> = {}) => ({
  ticket_id: 7, number: 1, label: "Q1", stage: "design", agent_name: "developer", body: "Which wins?", status: "open" as const, needs_admin: false, created_at: "2026-11-01T10:00:00Z", ...over,
});
const workerTicket = (over: Partial<Ticket> = {}): Ticket => ({ id: 7, title: "Export", description: "", project: "p", workflow: "feature", stage: "design", created_at: "2026-11-01T09:00:00Z", updated_at: "2026-11-01T10:00:00Z",
  agent: { runtime: "paseo", host_id: "host", agent_id: "agent", claimed_at: "2026-11-01T09:00:00Z", name: "developer" }, ...over });

test("awaiting_lead is calm and listed apart; questions for the admin need attention", () => {
  const waiting = workerTicket({ status: "awaiting_lead", question: question(), status_reason: "Q1: the developer agent asks the lead: Which wins?" });
  assert.equal(ticketStatus(waiting), "awaiting_lead");
  assert.equal(attentionReason(waiting), null);
  assert.equal(statusLabels.awaiting_lead, "Waiting for the project lead");
  const asked = workerTicket({ status: "awaiting_input", question: question({ status: "escalated", needs_admin: true }) });
  assert.equal(attentionReason(asked), "Question needs your answer");
  assert.equal(attentionReason(workerTicket({ status: "failed", question: question({ delivery_error: "agent not found" }) })), "Cannot reach the project lead");
  assert.equal(attentionReason(workerTicket({ status: "failed", status_reason: "Could not deliver message M1 from the lead to the developer agent" })), "Delivery failing");
  const view = inProgress({ projects: [], tickets: [waiting, asked] }, "");
  assert.deepEqual([view.attention.map(t => t.id), view.lead.map(t => t.id), view.working.length], [[7], [7], 0]);
});

test("the conversation of a stage merges questions and messages and labels senders from Agency's records", () => {
  const messages = [
    { ticket_id: 7, number: 1, label: "M1", stage: "design", sender: "project/p/lead/lead", direction: "to_worker" as const, agent_name: "developer", body: "Also handle empty input.", interrupt: false, status: "delivered" as const, created_at: "2026-11-01T10:05:00Z" },
    { ticket_id: 7, number: 2, label: "M2", stage: "design", sender: "project/p/ticket/7/agent/developer", direction: "to_lead" as const, agent_name: "developer", body: "Needs a migration.", interrupt: false, status: "unrouted" as const, created_at: "2026-11-01T10:10:00Z" },
    { ticket_id: 7, number: 3, label: "M3", stage: "implement", sender: "admin/alice", direction: "to_worker" as const, body: "Other stage.", interrupt: true, status: "pending" as const, created_at: "2026-11-01T11:00:00Z" },
  ];
  const timeline = conversationOf("design", [question()], messages);
  assert.deepEqual(timeline.map(e => e.kind === "question" ? e.question.label : e.message.label), ["Q1", "M1", "M2"]);
  assert.equal(senderLabel(messages[0]!), "the project lead");
  assert.equal(senderLabel(messages[1]!), "the developer agent");
  assert.equal(senderLabel(messages[2]!), "admin alice");
  assert.equal(createdByLabel(workerTicket({ created_by: "project/p/lead/lead" })), "the project lead");
  assert.equal(createdByLabel(workerTicket({ created_by: "admin/alice" })), "admin/alice");
  assert.equal(createdByLabel(workerTicket()), null);
});

test("admins answer open or escalated questions and message live workers", () => {
  assert.equal(answerableQuestion(workerTicket({ question: question() }))?.label, "Q1");
  assert.equal(answerableQuestion(workerTicket({ question: question({ status: "escalated" }) }))?.label, "Q1");
  assert.equal(answerableQuestion(workerTicket({ question: question({ status: "answered" }) })), undefined);
  assert.equal(answerableQuestion(workerTicket({ question: question(), archived_at: "2026-11-02T00:00:00Z" })), undefined);
  assert.equal(canMessageWorker(workerTicket()), true);
  assert.equal(canMessageWorker(workerTicket({ agent: undefined })), false);
  assert.equal(canMessageWorker(workerTicket({ stage: "backlog" })), false);
  assert.equal(canMessageWorker(workerTicket({ archived_at: "2026-11-02T00:00:00Z" })), false);
});

test("lead status follows the latest observation", () => {
  const now = Date.parse("2026-11-01T12:00:00Z");
  const session = { id: "s", project: "p", agent_name: "lead", status: "active" as const, host_id: "h", workspace_id: "w", agent_id: "a", started_by: "admin/alice", created_at: "2026-11-01T09:00:00Z" };
  const observed = (state: "running" | "idle" | "closed" | "error" | "missing", pending?: string[]) => ({ project: "p", configured: true, session, agent_state: { agent_id: "a", state, pending_permissions: pending, since: "2026-11-01T11:56:00Z", observed_at: "2026-11-01T12:00:00Z" } });
  assert.equal(leadStatus(undefined).label, "No lead running");
  assert.equal(leadStatus({ project: "p", configured: true, session: { ...session, status: "launching" } }).label, "Lead starting");
  assert.equal(leadStatus({ project: "p", configured: true, session }).label, "Lead active");
  assert.equal(leadStatus(observed("running"), now).label, "Lead working");
  assert.equal(leadStatus(observed("idle"), now).label, "Lead idle 4m");
  assert.equal(leadStatus(observed("closed"), now).label, "Lead idle");
  assert.equal(leadStatus(observed("running", ["Bash"]), now).label, "Lead waiting for permission to use Bash");
  assert.deepEqual([leadStatus(observed("error"), now).label, leadStatus(observed("missing"), now).tone, leadStatus(observed("missing"), now).canOpen], ["Lead stopped", "danger", false]);
});

test("a board snapshot carries spec.lead and the lead summaries", () => {
  const parsed = snapshotSchema.parse({ projects: [{ apiVersion: "agency/v1", kind: "Project", metadata: { project: "p" }, spec: { repository: "github.com/a/b", lead: { agent: "lead", prompt: "x" }, workflows: {} } }], tickets: [], leads: [{ project: "p", configured: true }] });
  assert.equal(parsed.projects[0]!.spec.lead?.agent, "lead");
  assert.equal(parsed.leads?.[0]?.configured, true);
  assert.equal(snapshotSchema.parse({ projects: [], tickets: [], leads: null }).leads, null);
});

test("retros parse as Agency records and name their author from the recorded subject", () => {
  const base = { ticket_id: 7, number: 1, label: "R1", stage: "design", body: "The prompt hid where docs live.", created_at: "2026-11-12T18:40:00Z" };
  const worker = retroSchema.parse({ ...base, author: "project/p/ticket/7/agent/developer", agent_name: "developer", agent_id: "agent-1" });
  const admin = retroSchema.parse({ ...base, number: 2, label: "R2", author: "admin/alice" });
  assert.equal(retroAuthor(worker), "the developer agent");
  assert.equal(retroAuthor(admin), "admin alice");
  assert.equal(retroAuthor({ ...admin, author: "admin/" }), "an admin");
  assert.equal(retroSchema.safeParse({ ...base }).success, false);
});

test("describes the retro requests Agency sent and parses them on a ticket", () => {
  const base = { id: "A", agent_name: "developer", agent_id: "s1", attempts: 1, retros: [] as string[], created_at: "2026-11-12T18:40:00Z" };
  const request = (status: string, retros: string[] = []) => retroRequestSchema.parse({ ...base, status, retros });
  assert.deepEqual(retroRequestState(request("sent", ["R1", "R2"])), { label: "answered R1, R2", tone: "success" });
  assert.deepEqual(retroRequestState(request("sent")), { label: "asked", tone: "accent" });
  assert.deepEqual(retroRequestState(request("pending")), { label: "asking", tone: "warning" });
  assert.deepEqual(retroRequestState(request("delivering")), { label: "asking", tone: "warning" });
  assert.deepEqual(retroRequestState(request("failed")), { label: "failed", tone: "danger" });
  assert.deepEqual(retroRequestState(request("canceled")), { label: "canceled", tone: "muted" });
  assert.equal(retroRequestSchema.safeParse({ ...base, status: "unknown" }).success, false);
  const ticket = ticketSchema.parse({ id: 1, title: "t", description: "", created_at: "2026-11-12T18:40:00Z", updated_at: "2026-11-12T18:40:00Z", retro_requests: [{ ...base, status: "sent" }] });
  assert.equal(ticket.retro_requests?.length, 1);
});

test("project retros parse with their ticket, sort newest first and narrow by workflow and search", () => {
  const base = { number: 1, label: "R1", stage: "done", created_at: "2026-11-12T18:40:00Z", ticket_archived: false, ticket_workflow: "feature" };
  const retros = [
    projectRetroSchema.parse({ ...base, ticket_id: 42, ticket_title: "Add CSV export", author: "project/p/ticket/42/agent/developer", agent_name: "developer", body: "Docs location unclear." }),
    projectRetroSchema.parse({ ...base, ticket_id: 43, ticket_title: "Fix flaky board test", ticket_workflow: "bug", ticket_archived: true, author: "admin/alice", body: "Retried five times.", created_at: "2026-11-12T19:02:11Z" }),
    projectRetroSchema.parse({ ...base, ticket_id: 42, number: 2, label: "R2", ticket_title: "Add CSV export", author: "admin/bob", body: "Operator view.", created_at: "2026-11-12T18:41:00Z" }),
  ];
  assert.deepEqual(projectRetroView(retros, "", "").map(r => `${r.ticket_id}${r.label}`), ["43R1", "42R2", "42R1"]);
  assert.deepEqual(projectRetroView(retros, "feature", "").map(r => r.ticket_id), [42, 42]);
  assert.deepEqual(projectRetroView(retros, "", "#43").map(r => r.ticket_id), [43]);
  assert.deepEqual(projectRetroView(retros, "", "csv").length, 2);
  assert.deepEqual(projectRetroView(retros, "", "r2").map(r => r.label), ["R2"]);
  assert.deepEqual(projectRetroView(retros, "", "admin alice").map(r => r.ticket_id), [43]);
  assert.deepEqual(projectRetroView(retros, "", "five times").map(r => r.ticket_id), [43]);
  assert.deepEqual(projectRetroView(retros, "bug", "csv"), []);
  assert.equal(projectRetroSchema.safeParse({ ...base, ticket_id: 1, author: "a", body: "b" }).success, false);
});

test("suggestion decisions parse, are labelled and read from the thread", () => {
  const reply = (action: string, round: number, message?: string) => ({ id: round, round, actor: "a", role: "stage_agent", action, message, created_at: "now" });
  const review = reviewSchema.parse({ ...reviewSummary, status: "approved", rounds: [], findings: [
    { ...finding(1, "declined", "suggestion"), comments: [reply("declined", 1, "Out of scope")] },
    { ...finding(2, "applied", "suggestion"), comments: [reply("declined", 1, "No"), reply("applied", 1)] },
    finding(3, "open", "suggestion"), finding(4, "open"),
  ] });
  assert.deepEqual([review.undecided_suggestions, review.applied_suggestions, review.declined_suggestions], [0, 0, 0], "an older server sends no counts");
  assert.deepEqual(suggestionDecision(review.findings[0]), { decision: "declined", round: 1, reason: "Out of scope" });
  assert.deepEqual(suggestionDecision(review.findings[1]), { decision: "applied", round: 1, reason: "" });
  assert.equal(suggestionDecision(review.findings[2]), undefined);
  assert.deepEqual(review.findings.map(findingStatusLabel), ["Declined", "Applied", "Undecided", "Open"]);
  assert.equal(reviewTurnLabel({ ...review, undecided_suggestions: 2 }), "developer decides 2 suggestions and requests the transition");
  assert.equal(findingStatusLabels.declined, "Declined");
});

test("a done ticket with outstanding retro requests shows Collecting retros instead of Archive", () => {
  const base = { id: 1, title: "t", description: "", created_at: "2026-11-12T18:40:00Z", updated_at: "2026-11-12T18:40:00Z", stage: "done" };
  assert.equal(collectingRetrosLabel(ticketSchema.parse({ ...base, retro_pending: 2 })), "Collecting retros (2 pending)");
  assert.equal(collectingRetrosLabel(ticketSchema.parse(base)), null);
  assert.equal(collectingRetrosLabel(ticketSchema.parse({ ...base, retro_pending: 1, archived_at: "2026-11-12T19:00:00Z" })), null);
  assert.equal(ticketSchema.safeParse({ ...base, retro_pending: 0 }).success, false);
});
