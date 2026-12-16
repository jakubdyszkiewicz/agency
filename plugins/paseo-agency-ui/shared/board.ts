import { defineRpc, defineSettings } from "@getpaseo/plugin";
import { z } from "zod";
import { traceOutputSchema } from "./trace.ts";

export const humanGateSchema = z.object({
  id: z.string().min(1), ticket_id: z.number().int().positive(), stage: z.string(), to: z.string(),
  name: z.string(), attempt_id: z.string(), status: z.enum(["pending", "accepted"]),
  created_at: z.string(), accepted_at: z.string().optional(),
  wakeup: z.object({ status: z.string(), attempts: z.number().int(), error: z.string().optional() }).optional(),
});

export const agentSessionSchema = z.object({
 name:z.string().optional(), runtime:z.literal("paseo"), host_id:z.string().min(1),
 workspace_id:z.string().optional(), agent_id:z.string().min(1), claimed_at:z.string(),
});
export const handoffSchema = z.object({
 id:z.string(),from_agent:z.string(),to_agent:z.string(),stage:z.string(),
 status:z.string(),attempts:z.number().int(),error:z.string().optional(),agent_id:z.string().optional(),
 purpose:z.string().optional(), review_id:z.string().optional(), label:z.string().optional(), behavior:z.enum(["steer", "queue"]).optional(),
});
export const reviewStatusSchema = z.enum(["reviewing", "changes_requested", "approved", "escalated", "canceled"]);
export const reviewTurnSchema = z.enum(["reviewer", "stage_agent", "admin"]);
/** The review of a ticket's stage, as carried by the ticket and by transition attempts. */
export const reviewSummarySchema = z.object({
  id: z.string(), ticket_id: z.number().int().positive(), stage: z.string(), status: reviewStatusSchema,
  round: z.number().int(), max_rounds: z.number().int(), turn: reviewTurnSchema.optional(),
  stage_agent: z.string(), reviewer: z.string(), reviewer_agent: z.string(),
  open_blocking_findings: z.number().int(),
  undecided_suggestions: z.number().int().default(0), applied_suggestions: z.number().int().default(0), declined_suggestions: z.number().int().default(0),
  base_commit: z.string(), head_commit: z.string(),
  approved_commit: z.string().optional(), diff_range: z.string().optional(),
  created_at: z.string(), finished_at: z.string().optional(),
});
export const findingStatusSchema = z.enum(["pending", "open", "fixed", "disputed", "applied", "declined", "resolved", "reopened", "escalated", "upheld", "dismissed"]);
export const findingCommentSchema = z.object({
  id: z.number().int(), round: z.number().int(), actor: z.string(), role: z.enum(["stage_agent", "reviewer", "admin"]),
  action: z.enum(["open", "fixed", "disputed", "applied", "declined", "resolved", "reopened", "upheld", "dismissed", "comment"]),
  commit: z.string().optional(), message: z.string().optional(), created_at: z.string(),
});
export const findingSchema = z.object({
  number: z.number().int().positive(), reviewer: z.string(), round_opened: z.number().int(),
  severity: z.enum(["blocking", "suggestion"]), status: findingStatusSchema,
  file: z.string().optional(), line: z.number().int().optional(), title: z.string(), body: z.string(),
  reopen_count: z.number().int(), comments: z.array(findingCommentSchema),
});
export const reviewRoundSchema = z.object({
  number: z.number().int(), scope: z.enum(["full", "incremental"]), prev_commit: z.string(), head_commit: z.string(),
  diff_range: z.string().optional(), changed_files: z.array(z.string()), granted_by: z.string().optional(), submitted_at: z.string(),
  verdicts: z.array(z.object({ reviewer: z.string(), agent: z.string(), verdict: z.string().optional(), summary: z.string().optional(), submitted_at: z.string().optional() })),
});
export const reviewSchema = reviewSummarySchema.extend({ rounds: z.array(reviewRoundSchema), findings: z.array(findingSchema) });
export const checkResultSchema = z.object({
  name: z.string(), kind: z.string(), command: z.string(), status: z.string(), duration_ms: z.number(),
  exit_code: z.number().int().optional(), error: z.string().optional(), working_directory: z.string().optional(),
  stdout: z.string(), stdout_truncated: z.boolean().optional(), stderr: z.string(), stderr_truncated: z.boolean().optional(),
});
// The latest transition attempt: command check results and the gates it opened.
export const verificationSchema = z.object({
  id: z.string(), from: z.string(), to: z.string(), status: z.string(),
  checks: z.array(checkResultSchema).nullable().optional(), error: z.string().optional(),
  started_at: z.string(), finished_at: z.string().optional(), commit: z.string().optional(),
  gates: z.array(humanGateSchema).optional(), review: reviewSummarySchema.optional(),
});
export const ticketStatusSchema = z.enum(["backlog", "working", "awaiting_lead", "awaiting_gate", "awaiting_input", "awaiting_external", "failed", "done", "archived"]);
export const pullRequestItemSchema = z.object({
  label: z.string(), kind: z.enum(["thread", "comment", "check"]), url: z.string(), author: z.string().optional(),
  path: z.string().optional(), line: z.number().int().optional(), excerpt: z.string().optional(),
  status: z.enum(["open", "answered", "rerun", "resolved"]),
});
export const pullRequestConditionSchema = z.enum(["conflict", "behind", "head_moved"]);
/** The active or latest pull request watch of a ticket, as carried by the ticket. */
export const pullRequestSummarySchema = z.object({
  id: z.string(), ticket_id: z.number().int().positive(), stage: z.string(), repository: z.string(),
  number: z.number().int(), url: z.string(),
  status: z.enum(["watching", "escalated", "closed", "merged", "abandoned", "failed"]),
  agent_login: z.string(), head_branch: z.string(), base_branch: z.string(), draft: z.boolean().optional(),
  round: z.number().int(), max_rounds: z.number().int(), round_open: z.boolean(), ready: z.boolean(),
  checks: z.object({ total: z.number().int(), passed: z.number().int(), failed: z.number().int(), pending: z.number().int() }),
  conditions: z.array(pullRequestConditionSchema).nullish(), items: z.array(pullRequestItemSchema).nullish(),
  open_items: z.number().int().optional(), review_decision: z.string().optional(),
  escalation: z.string().optional(), poll_error: z.string().optional(), merge_commit: z.string().optional(),
  merged_by: z.string().optional(), warning: z.string().optional(),
});
export const pullRequestSchema = z.object({
  summary: pullRequestSummarySchema,
  check_runs: z.array(z.object({ name: z.string(), status: z.string(), conclusion: z.string().optional(), url: z.string().optional() })).nullish(),
  rounds: z.array(z.object({
    number: z.number().int(), conditions: z.array(pullRequestConditionSchema).nullish(), items: z.array(z.string()).nullish(),
    granted_by: z.string().optional(), message: z.string().optional(), opened_at: z.string(), submitted_at: z.string().optional(),
  })).nullish(),
  items: z.array(pullRequestItemSchema).nullish(),
});
// The server's latest background observation of the ticket's current agent.
export const agentStateSchema = z.object({
  agent_id: z.string(), state: z.enum(["initializing", "running", "idle", "error", "closed", "missing", "unknown"]),
  pending_permissions: z.array(z.string()).optional(), detail: z.string().optional(), since: z.string(), observed_at: z.string(),
});
/** A worker's request for a decision; it blocks the worker until it has an answer. */
export const questionSchema = z.object({
  ticket_id: z.number().int().positive(), project: z.string().optional(), ticket_title: z.string().optional(),
  number: z.number().int(), label: z.string(), stage: z.string(), agent_name: z.string(), body: z.string(),
  status: z.enum(["open", "escalated", "answered", "canceled"]),
  escalation: z.string().optional(), escalated_by: z.string().optional(), answer: z.string().optional(), answered_by: z.string().optional(),
  cancel_reason: z.string().optional(), needs_admin: z.boolean().optional(), delivery_error: z.string().optional(),
  created_at: z.string(), finished_at: z.string().optional(),
});
/** A note between the lead (or an admin) and a ticket's worker. */
export const messageSchema = z.object({
  ticket_id: z.number().int().positive(), number: z.number().int(), label: z.string(), stage: z.string(), sender: z.string(),
  direction: z.enum(["to_worker", "to_lead"]), agent_name: z.string().optional(), body: z.string(), interrupt: z.boolean(),
  status: z.enum(["pending", "delivered", "canceled", "unrouted"]), cancel_reason: z.string().optional(),
  created_at: z.string(), delivered_at: z.string().optional(),
});
/** A free-text retrospective an agent or admin recorded on a ticket. */
export const retroSchema = z.object({
  ticket_id: z.number().int().positive(), number: z.number().int(), label: z.string(), stage: z.string(), author: z.string(),
  agent_name: z.string().optional(), agent_id: z.string().optional(), body: z.string(), created_at: z.string(),
});
export type Retro = z.infer<typeof retroSchema>;
/** A retro with the ticket it was recorded on, as listed for a whole project. */
export const projectRetroSchema = retroSchema.extend({ ticket_title: z.string(), ticket_workflow: z.string(), ticket_archived: z.boolean() });
export type ProjectRetro = z.infer<typeof projectRetroSchema>;
/** Agency's request to one stage agent session for a retro when the ticket reached done. */
export const retroRequestSchema = z.object({
  id: z.string(), agent_name: z.string(), agent_id: z.string(), status: z.enum(["pending", "delivering", "sent", "failed", "canceled"]),
  attempts: z.number().int(), error: z.string().optional(), retros: z.array(z.string()), created_at: z.string(),
});
export type RetroRequest = z.infer<typeof retroRequestSchema>;
export const leadSessionSchema = z.object({
  id: z.string(), project: z.string(), agent_name: z.string(), status: z.enum(["preparing", "launching", "active", "failed", "ended"]),
  host_id: z.string(), workspace_id: z.string(), agent_id: z.string(), error: z.string().optional(), started_by: z.string(),
  created_at: z.string(), ended_at: z.string().optional(), ended_by: z.string().optional(),
});
/** The lead of a project: its current session and latest observation. */
export const leadStateSchema = z.object({
  project: z.string(), configured: z.boolean(), session: leadSessionSchema.optional(), agent_state: agentStateSchema.optional(),
  recent: z.array(leadSessionSchema).optional(),
});
export const ticketSchema = z.object({
  id: z.number().int().positive(), title: z.string(), description: z.string(),
  project: z.string().optional(), workflow: z.string().optional(), stage: z.string().optional(),
  created_at: z.string(), updated_at: z.string(), prompt: z.string().optional(),
  archived_at: z.string().optional(),
  terminal: z.boolean().optional(), next_stages: z.array(z.string()).optional(),
  human_gates: z.array(humanGateSchema).optional(),
  agent:agentSessionSchema.optional(),
  agents:z.array(agentSessionSchema).optional(), handoff:handoffSchema.optional(), next_action:z.literal("yield").optional(),
  verification: verificationSchema.optional(), review: reviewSummarySchema.optional(), pull_request: pullRequestSummarySchema.optional(),
  status: ticketStatusSchema.optional(), status_reason: z.string().optional(), agent_state: agentStateSchema.optional(),
  created_by: z.string().optional(), question: questionSchema.optional(),
  retro_requests: z.array(retroRequestSchema).optional(),
  retro_pending: z.number().int().positive().optional(),
});
const providerSettingsSchema = z.object({
  model: z.string().optional(), thinking: z.string().optional(), mode: z.string().optional(),
});
export const agentDefinitionSchema = z.object({
  name: z.string(), prompt: z.string().optional(),
  provider: z.discriminatedUnion("kind", [
    z.object({kind:z.literal("codex"), codex:providerSettingsSchema}),
    z.object({kind:z.literal("claude"), claude:providerSettingsSchema}),
    z.object({kind:z.literal("mock"), mock:providerSettingsSchema}),
    z.object({kind:z.literal("opencode"), opencode:providerSettingsSchema}),
  ]),
});
export const workflowSchema = z.object({
  stages: z.array(z.object({
    name:z.string(), agent:z.string().optional(), prompt: z.string().optional(),
    pullRequest: z.object({ maxRounds: z.number().int().optional() }).optional(),
    verification: z.object({ review: z.object({ maxRounds: z.number().int().optional(), reviewers: z.array(z.object({ name: z.string(), agent: z.string(), prompt: z.string().optional() })) }).optional() }).optional(),
  })),
});
export const snapshotSchema = z.object({
  projects: z.array(z.object({
    apiVersion: z.literal("agency/v1"), kind: z.literal("Project"),
    metadata: z.object({ project: z.string() }), spec: z.object({
      repository: z.string(),
      agentRuntime: z.object({ type: z.string(), paseo: z.object({ projectKey: z.string() }).optional() }).optional(),
      agents: z.array(agentDefinitionSchema).optional(),
      lead: z.object({ agent: z.string(), prompt: z.string().optional() }).optional(),
      workflows: z.record(z.string(), workflowSchema),
    }),
  })),
  tickets: z.array(ticketSchema),
  leads: z.array(leadStateSchema).nullish(),
});
export const getBoard = defineRpc({
  name: "board.read", input: z.object({ serverUrl: z.string().min(1).max(2048), includeArchived: z.boolean().optional() }),
  output: snapshotSchema.extend({ serverUrl: z.string() }),
});
/** Every review of a ticket, oldest first, with rounds, findings and threads. */
export const listReviews = defineRpc({
  name: "ticket.reviews", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.array(reviewSchema),
});
/** An admin decision on one escalated finding. */
export const decideFinding = defineRpc({
  name: "ticket.review.decide", input: z.object({
    serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(), reviewId: z.string().min(1),
    finding: z.number().int().positive(), decision: z.enum(["dismiss", "uphold"]), message: z.string().max(20000).optional(),
  }),
  output: reviewSchema,
});
/** One pull request watch with its check runs, rounds and items. */
export const getPullRequestDetail = defineRpc({
  name: "ticket.pullrequest", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(), watchId: z.string().min(1) }),
  output: pullRequestSchema,
});
/** An admin continues an escalated watch, or ends a closed one so the agent opens a new PR. */
export const resumePullRequest = defineRpc({
  name: "ticket.pullrequest.resume", input: z.object({
    serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(), watchId: z.string().min(1),
    rounds: z.number().int().positive().max(1000).optional(), message: z.string().max(20000).optional(),
  }),
  output: pullRequestSummarySchema,
});
/** An admin moves a ticket past a pull request stage without a merge. */
export const moveOnTicket = defineRpc({
  name: "ticket.moveon", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: ticketSchema,
});
/** Every transition attempt for a ticket, oldest first, with its check results. */
export const listVerifications = defineRpc({
  name: "ticket.verifications", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.array(verificationSchema),
});
/** One page of a ticket's trace, oldest first. `disabled` is true when Agency answered 503. */
export const getTicketTrace = defineRpc({
  name: "ticket.trace", input: z.object({
    serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(),
    since: z.string().datetime({ offset: true }).optional(), traceId: z.string().regex(/^[0-9a-f]{32}$/).optional(),
    pageToken: z.string().min(1).max(4096).optional(),
  }),
  output: traceOutputSchema,
});
export const createTicket = defineRpc({
  name: "ticket.create", input: z.object({
    serverUrl: z.string().min(1).max(2048), project: z.string().min(1), workflow: z.string().min(1),
    title: z.string().trim().min(1, "Enter a ticket title."), description: z.string(),
  }),
  output: ticketSchema,
});
export const dispatchReceiptSchema = z.object({
  ticket_id: z.number().int().positive(), dispatch_id: z.string().min(1),
  agent_runtime: z.literal("paseo"), status: z.literal("launched"), agent_id: z.string().min(1),
  workspace: z.object({ workspace_id: z.string().min(1), directory: z.string(), branch: z.string(), host_id: z.string().min(1) }),
});
export const dispatchTicket = defineRpc({
  name: "ticket.dispatch", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: dispatchReceiptSchema,
});
export const acceptStage = defineRpc({
  name: "ticket.accept", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(), approvalId: z.string().min(1) }),
  output: z.object({ approval: humanGateSchema, changed: z.boolean() }),
});
export const archiveTicket = defineRpc({
  name: "ticket.archive", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(), force: z.boolean().optional() }),
  output: z.object({ ticket: ticketSchema, changed: z.boolean(), workspace_archive: z.object({ status: z.string(), error: z.string().optional(), directory_left_behind: z.string().optional(), directory_left_behind_reason: z.string().optional() }) }),
});
/** Permanently deletes an archived ticket and its history. */
export const deleteTicket = defineRpc({
  name: "ticket.delete", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.object({ deleted: z.literal(true) }),
});
/** The questions and messages of a ticket, for its conversation section. */
export const getConversation = defineRpc({
  name: "ticket.conversation", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.object({ questions: z.array(questionSchema), messages: z.array(messageSchema) }),
});
/** The retros of a ticket, oldest first. */
export const getRetros = defineRpc({
  name: "ticket.retros", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.array(retroSchema),
});
/** The retros of every ticket of a project, archived ones included, oldest first. */
export const getProjectRetros = defineRpc({
  name: "project.retros", input: z.object({ serverUrl: z.string().min(1).max(2048), project: z.string().min(1).max(256) }),
  output: z.array(projectRetroSchema),
});
/** The retro requests Agency sent for a done ticket. */
export const getRetroRequests = defineRpc({
  name: "ticket.retro.requests", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.array(retroRequestSchema),
});
/** An admin asks the ticket's stage agents again: failed requests are retried, missing ones created. */
export const requestRetros = defineRpc({
  name: "ticket.retro.ask", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.array(retroRequestSchema),
});
/** An admin answers a question, overriding the lead when it is still open. */
export const answerTicketQuestion = defineRpc({
  name: "ticket.question.answer", input: z.object({
    serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(), number: z.number().int().positive(), body: z.string().trim().min(1, "Enter an answer.").max(8192),
  }),
  output: questionSchema,
});
/** An admin writes to the ticket's current worker. */
export const sendTicketMessage = defineRpc({
  name: "ticket.message.send", input: z.object({
    serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive(), body: z.string().trim().min(1, "Enter a message.").max(8192), interrupt: z.boolean().optional(),
  }),
  output: messageSchema,
});
export const leadReceiptSchema = z.object({
  project: z.string(), session_id: z.string(), agent_runtime: z.literal("paseo"), status: z.string(), agent_id: z.string().min(1),
  workspace: z.object({ workspace_id: z.string(), directory: z.string(), host_id: z.string() }),
});
/** Starts the project's lead in its main directory, or replaces the running one. */
export const startLead = defineRpc({
  name: "lead.start", input: z.object({ serverUrl: z.string().min(1).max(2048), project: z.string().min(1), replace: z.boolean().optional() }),
  output: leadReceiptSchema,
});
export const stopLead = defineRpc({
  name: "lead.stop", input: z.object({ serverUrl: z.string().min(1).max(2048), project: z.string().min(1) }),
  output: leadSessionSchema,
});
export const preferences = defineSettings({
  id: "connection", scope: "host", version: 1,
  schema: z.object({
    serverUrl: z.string().min(1).max(2048).default("http://127.0.0.1:8080"),
    base: z.string().trim().min(1).default("main"),
    token: z.string().trim().max(16384).default(""),
  }),
});
export type Ticket = z.infer<typeof ticketSchema>;
export type Verification = z.infer<typeof verificationSchema>;
export type ReviewSummary = z.infer<typeof reviewSummarySchema>;
export type Review = z.infer<typeof reviewSchema>;
export type Finding = z.infer<typeof findingSchema>;
export type PullRequestSummary = z.infer<typeof pullRequestSummarySchema>;
export type PullRequestItem = z.infer<typeof pullRequestItemSchema>;
export type PullRequest = z.infer<typeof pullRequestSchema>;
export type Workflow = z.infer<typeof workflowSchema>;
export type Question = z.infer<typeof questionSchema>;
export type Message = z.infer<typeof messageSchema>;
export type LeadState = z.infer<typeof leadStateSchema>;
export type Snapshot = z.infer<typeof snapshotSchema>;

export function canDispatch(ticket: Ticket, projects: Snapshot["projects"]) {
  const project = projects.find(p => p.metadata.project === ticket.project);
  const runtime = project?.spec.agentRuntime;
  const workflow = ticket.workflow ? project?.spec.workflows[ticket.workflow] : undefined;
  const stage = workflow?.stages[0];
  const agent = project?.spec.agents?.find(a => a.name === stage?.agent);
  return !ticket.archived_at && ticket.stage === "backlog" && !ticket.agent &&
    runtime?.type === "paseo" && !!runtime.paseo?.projectKey && !!agent;
}

export function agentLinkState(agent: Ticket["agent"], hosts: readonly { serverId: string; status: string }[], navigationAvailable: boolean) {
  if (!agent) return { canOpen: false, label: "No agent linked" };
  if (!navigationAvailable) return { canOpen: false, label: "Agent navigation unavailable" };
  const host = hosts.find(h => h.serverId === agent.host_id);
  if (!host) return { canOpen: false, label: "Paseo host is not connected" };
  if (host.status !== "online") return { canOpen: false, label: "Paseo host is offline" };
  return { canOpen: true, label: "Open agent thread" };
}

export function stageOrder(workflow: Workflow): string[] {
  return ["backlog", ...workflow.stages.map(stage => stage.name), "done"];
}

export function boardGroups(snapshot: Snapshot, project: string, workflow: string, search: string) {
  const query = search.trim().toLowerCase();
  const visible = snapshot.tickets.filter(t => (!project || (project === "@unassigned" ? !t.project : t.project === project)) &&
    (!workflow || t.workflow === workflow) && `${t.id} ${t.title} ${t.description} ${t.project ?? ""} ${t.workflow ?? ""}`.toLowerCase().includes(query));
  const groups = snapshot.projects.filter(p => !project || p.metadata.project === project).flatMap(p =>
    Object.entries(p.spec.workflows).filter(([name]) => !workflow || name === workflow).map(([name, definition]) => ({
      key: `${p.metadata.project}/${name}`, project: p.metadata.project, workflow: name,
      stages: stageOrder(definition).map(stage => ({ name: stage, terminal: stage === "done", agent: definition.stages.find(s => s.name === stage)?.agent })),
      tickets: visible.filter(t => t.project === p.metadata.project && t.workflow === name),
    })));
  const unassigned = visible.filter(t => !t.project);
  if (unassigned.length) groups.push({ key: "@unassigned", project: "Unassigned", workflow: "", stages: [{ name: "Unassigned", terminal: false, agent: undefined }], tickets: unassigned });
  return groups;
}

const attachmentSchema = z.object({ id: z.number().int().positive(), ticket_id: z.number().int().positive(), filename: z.string(), mime: z.string(), size: z.number(), created_at: z.string(), stage: z.string().optional(), commit: z.string().optional() });
const attachmentInput = z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() });
export const listAttachments = defineRpc({ name: "attachment.list", input: attachmentInput, output: z.array(attachmentSchema) });
export const uploadAttachment = defineRpc({ name: "attachment.upload", input: attachmentInput.extend({ filename: z.string().min(1).max(255), mime: z.string().min(1).max(255), data: z.string().max(13981016) }), output: attachmentSchema });
export const readAttachment = defineRpc({ name: "attachment.read", input: attachmentInput.extend({ attachmentId: z.number().int().positive() }), output: z.object({ data: z.string().max(13981016) }) });
/** The largest range `attachment.read-range` returns: 1 MiB, 1,398,104 characters of base64. */
export const attachmentChunkSize = 1024 * 1024;
export const readAttachmentRange = defineRpc({ name: "attachment.read-range", input: attachmentInput.extend({ attachmentId: z.number().int().positive(), size: z.number().int().nonnegative().max(10 * 1024 * 1024), offset: z.number().int().nonnegative().max(10 * 1024 * 1024), length: z.number().int().positive().max(attachmentChunkSize) }), output: z.object({ data: z.string().max(1398104) }) });
export const deleteAttachment = defineRpc({ name: "attachment.delete", input: attachmentInput.extend({ attachmentId: z.number().int().positive() }), output: z.object({ deleted: z.boolean() }) });

export type TicketStatus = z.infer<typeof ticketStatusSchema>;
export type TicketPhase = "backlog" | "active" | "done" | "archived";

/** The server-derived status. Servers without statuses get a coarse fallback. */
export function ticketStatus(ticket: Ticket): TicketStatus {
  if (ticket.status) return ticket.status;
  if (ticket.archived_at) return "archived";
  if (ticket.terminal) return "done";
  if (!ticket.stage || (ticket.stage === "backlog" && !ticket.agent)) return "backlog";
  return "working";
}

export function ticketPhase(ticket: Ticket): TicketPhase {
  const status = ticketStatus(ticket);
  return status === "backlog" || status === "done" || status === "archived" ? status : "active";
}

/** Short label for why a ticket needs a person; the server's status_reason has the details. */
export function attentionReason(ticket: Ticket): string | null {
  switch (ticketStatus(ticket)) {
    case "awaiting_input":
      if (ticket.question?.needs_admin) return "Question needs your answer";
      if (ticket.pull_request?.status === "closed") return "Pull request closed";
      if (!ticket.agent) return "No agent assigned";
      return ticket.agent_state?.pending_permissions?.length ? "Agent needs permission" : "Agent is waiting for input";
    case "awaiting_gate":
      if (ticket.pull_request?.status === "escalated") return "Pull request needs your decision";
      if (ticket.pull_request?.ready) return "Waiting for merge";
      return ticket.review?.status === "escalated" ? "Review needs your decision" : "Waiting for your acceptance";
    case "failed":
      if (ticket.question?.delivery_error) return "Cannot reach the project lead";
      if (ticket.status_reason?.startsWith("Could not deliver")) return "Delivery failing";
      if (ticket.pull_request?.status === "failed") return "Pull request watch failing";
      if (ticket.handoff?.status === "failed" && ticket.handoff.stage === ticket.stage) return "Handoff failed";
      if (ticket.human_gates?.some(g => g.wakeup?.status === "failed")) return "Wake-up failed";
      return "Agent stopped";
    default: return null;
  }
}

export const statusLabels: Record<TicketStatus, string> = {
  backlog: "Backlog", working: "Agent working", awaiting_lead: "Waiting for the project lead", awaiting_gate: "Waiting for acceptance", awaiting_input: "Agent waiting for input",
  awaiting_external: "Waiting for CI or reviewers",
  failed: "Failed", done: "Done", archived: "Archived",
};

/** The current agent's runtime state, for example "idle 4m" or "running". */
export function agentStateLabel(ticket: Ticket, now = Date.now()) {
  const state = ticket.agent_state;
  if (!state || state.agent_id !== ticket.agent?.agent_id) return null;
  if (state.pending_permissions?.length) return "waiting for permission";
  const since = relativeTime(state.since, now).replace(/ ago$/, "");
  // Paseo reports unloaded idle sessions as closed; a message resumes them.
  if (state.state === "closed") return "inactive";
  return state.state === "idle" && since !== "just now" ? `idle ${since}` : state.state;
}

/** Review progress for a card, for example "Review 2/3"; null unless the review is in progress. */
export function reviewBadge(ticket: Ticket): string | null {
  const review = ticket.review;
  if (!review || ticket.archived_at || (review.status !== "reviewing" && review.status !== "changes_requested" && review.status !== "escalated")) return null;
  return `Review ${review.round}/${review.max_rounds}`;
}

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

/** What a pull request needs from the agent now, for example "2 threads, 1 failed check". */
export function openItemsLabel(items: readonly PullRequestItem[]): string | null {
  const open = items.filter(i => i.status === "open");
  const count = (kind: PullRequestItem["kind"]) => open.filter(i => i.kind === kind).length;
  const parts = [
    count("thread") && plural(count("thread"), "thread"),
    count("comment") && plural(count("comment"), "comment"),
    count("check") && plural(count("check"), "failed check"),
  ].filter(Boolean);
  return parts.length ? parts.join(", ") : null;
}

/** CI progress, for example "CI 5/7"; red when a check failed. Null when the PR has no checks. */
export function checksBadge(pr: PullRequestSummary): { label: string; tone: "danger" | "success" | "muted" } | null {
  const { total, passed, failed } = pr.checks;
  if (!total) return null;
  return { label: `CI ${passed}/${total}`, tone: failed > 0 ? "danger" : passed === total ? "success" : "muted" };
}

/** What a card in a pull request stage shows; null once the watch is no longer live. */
export function pullRequestCard(ticket: Ticket) {
  const pr = ticket.pull_request;
  if (!pr || ticket.archived_at || (pr.status === "merged" || pr.status === "abandoned")) return null;
  return {
    number: pr.number, url: pr.url, status: pr.status,
    checks: checksBadge(pr), items: openItemsLabel(pr.items ?? []),
    ready: pr.ready && pr.status !== "closed",
  };
}

/** Admin can resume an escalated watch, or a closed one to start a new attempt. */
export function canResumePullRequest(ticket: Ticket): boolean {
  const pr = ticket.pull_request;
  return !!pr && !ticket.archived_at && pr.stage === ticket.stage && (pr.status === "escalated" || pr.status === "closed");
}

/** Admin can move on when the stage's PR was closed, or when the agent never opened one. */
export function canMoveOn(ticket: Ticket, workflow: Workflow | undefined): boolean {
  if (ticket.archived_at || ticket.terminal || !ticket.stage) return false;
  const stage = workflow?.stages.find(s => s.name === ticket.stage);
  if (!stage?.pullRequest && !ticket.pull_request) return false;
  const pr = ticket.pull_request?.stage === ticket.stage ? ticket.pull_request : undefined;
  if (pr) return pr.status === "closed";
  return !!stage?.pullRequest && ["failed", "awaiting_input"].includes(ticketStatus(ticket));
}

/** Whose turn it is in a review, in words. */
export function reviewTurnLabel(review: ReviewSummary): string {
  switch (review.turn) {
    case "reviewer": return `${review.reviewer_agent} is reviewing`;
    case "stage_agent": return review.status === "approved" ? (review.undecided_suggestions > 0 ? `${review.stage_agent} decides ${review.undecided_suggestions} ${review.undecided_suggestions === 1 ? "suggestion" : "suggestions"} and requests the transition` : `${review.stage_agent} requests the transition`) : `${review.stage_agent} addresses the findings`;
    case "admin": return "Waiting for an admin decision";
    default: return "Canceled";
  }
}

export const findingStatusLabels: Record<z.infer<typeof findingStatusSchema>, string> = {
  pending: "Draft", open: "Open", fixed: "Fixed", disputed: "Disputed", resolved: "Resolved", reopened: "Reopened",
  escalated: "Needs decision", upheld: "Upheld", dismissed: "Dismissed", applied: "Applied", declined: "Declined",
};

/** The label of a finding's status; an open suggestion is waiting for the stage agent's decision. */
export function findingStatusLabel(f: Finding): string {
  return f.severity === "suggestion" && f.status === "open" ? "Undecided" : findingStatusLabels[f.status];
}

/** The stage agent's decision on a suggestion, with the round and reason from its thread. */
export function suggestionDecision(f: Finding): { decision: "applied" | "declined"; round: number; reason: string } | undefined {
  if (f.severity !== "suggestion" || (f.status !== "applied" && f.status !== "declined")) return undefined;
  const reply = [...f.comments].reverse().find(c => c.role === "stage_agent" && c.action === f.status);
  return reply ? { decision: f.status, round: reply.round, reason: reply.message ?? "" } : undefined;
}

/** Findings an admin still has to decide. */
export function escalatedFindings(review: Review): Finding[] {
  return review.status === "escalated" ? review.findings.filter(f => f.status === "escalated") : [];
}

/** Reviews of a stage, newest first. Canceled reviews are history only. */
export function stageReviews(reviews: readonly Review[], stage: string): { current: Review | undefined; earlier: Review[] } {
  const ofStage = reviews.filter(r => r.stage === stage).sort((a, b) => b.created_at.localeCompare(a.created_at));
  const current = ofStage.find(r => r.status !== "canceled") ?? ofStage[0];
  return { current, earlier: ofStage.filter(r => r !== current) };
}

export function matchesSearch(ticket: Ticket, search: string) {
  const query = search.trim().toLowerCase();
  return !query || `${ticket.id} #${ticket.id} ${ticket.title} ${ticket.description} ${ticket.project ?? ""} ${ticket.workflow ?? ""} ${ticket.stage ?? ""} ${ticket.agent?.name ?? ""} ${statusLabels[ticketStatus(ticket)]}`.toLowerCase().includes(query);
}

const newestFirst = (a: Ticket, b: Ticket) => b.updated_at.localeCompare(a.updated_at) || b.id - a.id;

/** Active tickets across all projects, with tickets that need a person listed first. */
export function inProgress(snapshot: Snapshot, search: string) {
  const tickets = snapshot.tickets.filter(t => matchesSearch(t, search)).sort(newestFirst);
  const attention = tickets.filter(t => !!attentionReason(t));
  const working = tickets.filter(t => ticketStatus(t) === "working");
  // Waiting on CI or reviewers needs no person, so it is listed apart from both.
  const waiting = tickets.filter(t => ticketStatus(t) === "awaiting_external");
  // A worker that asked the project lead needs no person either: the lead answers.
  const lead = tickets.filter(t => ticketStatus(t) === "awaiting_lead");
  return { attention, working, waiting, lead };
}

export type ProjectSummary = { project: string; backlog: number; active: number; done: number; attention: number };

export function projectSummaries(snapshot: Snapshot): ProjectSummary[] {
  const names = [...snapshot.projects.map(p => p.metadata.project), ...(snapshot.tickets.some(t => !t.project) ? ["@unassigned"] : [])];
  return names.map(project => {
    const tickets = snapshot.tickets.filter(t => (project === "@unassigned" ? !t.project : t.project === project) && !t.archived_at);
    return {
      project,
      backlog: tickets.filter(t => ticketPhase(t) === "backlog").length,
      active: tickets.filter(t => ticketPhase(t) === "active").length,
      done: tickets.filter(t => ticketPhase(t) === "done").length,
      attention: tickets.filter(t => !!attentionReason(t)).length,
    };
  });
}

/** Ordered stages of the ticket's workflow, used to draw its progress. */
export function ticketStages(ticket: Ticket, projects: Snapshot["projects"]) {
  const workflow = ticket.workflow ? projects.find(p => p.metadata.project === ticket.project)?.spec.workflows[ticket.workflow] : undefined;
  if (!workflow) return [];
  const stages = stageOrder(workflow);
  return stages[0] === "backlog" ? stages.slice(1) : stages;
}

export function relativeTime(iso: string, now = Date.now()) {
  const seconds = Math.max(0, Math.round((now - Date.parse(iso)) / 1000));
  if (Number.isNaN(seconds)) return "";
  if (seconds < 45) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  return days < 30 ? `${days}d ago` : new Date(iso).toLocaleDateString();
}

/** The question an admin can answer now: escalated, or open while no lead is running. */
export function answerableQuestion(ticket: Ticket): Question | undefined {
  const q = ticket.question;
  return q && !ticket.archived_at && (q.status === "open" || q.status === "escalated") ? q : undefined;
}

/** An admin can write to the worker of a ticket that has a current agent. */
export function canMessageWorker(ticket: Ticket): boolean {
  return !!ticket.agent && !ticket.archived_at && !ticket.terminal && !!ticket.project && ticket.stage !== "backlog";
}

export function createdByLabel(ticket: Ticket): string | null {
  if (!ticket.created_by) return null;
  return /^project\/[^/]+\/lead\//.test(ticket.created_by) ? "the project lead" : ticket.created_by;
}

export type ConversationEntry = { kind: "question"; at: string; question: Question } | { kind: "message"; at: string; message: Message };

/** Questions and messages of one stage in one timeline, oldest first. */
export function conversationOf(stage: string, questions: readonly Question[], messages: readonly Message[]): ConversationEntry[] {
  return [
    ...questions.filter(q => q.stage === stage).map((question): ConversationEntry => ({ kind: "question", at: question.created_at, question })),
    ...messages.filter(m => m.stage === stage).map((message): ConversationEntry => ({ kind: "message", at: message.created_at, message })),
  ].sort((a, b) => a.at.localeCompare(b.at));
}

/** Who sent a message, from the authenticated subject Agency recorded. */
export function senderLabel(message: Message): string {
  if (/^project\/[^/]+\/lead\//.test(message.sender)) return "the project lead";
  if (message.direction === "to_lead") return `the ${message.agent_name ?? "worker"} agent`;
  return message.sender.replace(/^admin\//, "") ? `admin ${message.sender.replace(/^admin\//, "")}` : "an admin";
}

/** The label that replaces Archive while a done ticket's retros are still being collected, or null when archiving is open. */
export function collectingRetrosLabel(ticket: Ticket): string | null {
  return !ticket.archived_at && ticket.retro_pending ? `Collecting retros (${ticket.retro_pending} pending)` : null;
}

/** How Agency shows the state of one retro request. */
export function retroRequestState(request: RetroRequest): { label: string; tone: "muted" | "accent" | "success" | "warning" | "danger" } {
  if (request.retros.length) return { label: `answered ${request.retros.join(", ")}`, tone: "success" };
  if (request.status === "failed") return { label: "failed", tone: "danger" };
  if (request.status === "sent") return { label: "asked", tone: "accent" };
  if (request.status === "canceled") return { label: "canceled", tone: "muted" };
  return { label: "asking", tone: "warning" };
}

/** Who wrote a retro, from the authenticated subject Agency recorded. */
export function retroAuthor(retro: Retro): string {
  if (retro.agent_name) return `the ${retro.agent_name} agent`;
  const name = retro.author.replace(/^admin\//, "");
  return name ? `admin ${name}` : "an admin";
}

/** The project's retros for the board, newest first, narrowed by the project view's workflow filter and search. */
export function projectRetroView(retros: ProjectRetro[], workflow: string, search: string): ProjectRetro[] {
  const query = search.trim().toLowerCase();
  return retros.filter(r => (!workflow || r.ticket_workflow === workflow)
    && (!query || `${r.ticket_id} #${r.ticket_id} ${r.ticket_title} ${r.label} ${retroAuthor(r)} ${r.author} ${r.body}`.toLowerCase().includes(query)))
    .sort((a, b) => b.created_at.localeCompare(a.created_at) || b.ticket_id - a.ticket_id || b.number - a.number);
}

/** The lead's state for a project header. */
export function leadStatus(lead: LeadState | undefined, now = Date.now()) {
  const session = lead?.session;
  if (!session) return { label: "No lead running", tone: "muted" as const, running: false, canOpen: false };
  if (session.status === "preparing" || session.status === "launching") return { label: "Lead starting", tone: "accent" as const, running: true, canOpen: false };
  const observed = lead?.agent_state;
  if (!observed) return { label: "Lead active", tone: "accent" as const, running: true, canOpen: true };
  if (observed.pending_permissions?.length) return { label: `Lead waiting for permission to use ${observed.pending_permissions.join(", ")}`, tone: "warning" as const, running: true, canOpen: true };
  switch (observed.state) {
    case "running": case "initializing": return { label: "Lead working", tone: "accent" as const, running: true, canOpen: true };
    case "idle": case "closed": return { label: `Lead idle${observed.state === "idle" ? ` ${relativeTime(observed.since, now).replace(/ ago$/, "")}`.replace(/ just now$/, "") : ""}`, tone: "muted" as const, running: true, canOpen: true };
    case "error": case "missing": return { label: "Lead stopped", tone: "danger" as const, running: true, canOpen: observed.state === "error" };
    default: return { label: "Lead state unknown", tone: "muted" as const, running: true, canOpen: true };
  }
}
