import { defineRpc, defineSettings } from "@getpaseo/plugin";
import { z } from "zod";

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
});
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
  gates: z.array(humanGateSchema).optional(),
});
export const ticketStatusSchema = z.enum(["backlog", "working", "awaiting_gate", "awaiting_input", "failed", "done", "archived"]);
// The server's latest background observation of the ticket's current agent.
export const agentStateSchema = z.object({
  agent_id: z.string(), state: z.enum(["initializing", "running", "idle", "error", "closed", "missing", "unknown"]),
  pending_permissions: z.array(z.string()).optional(), detail: z.string().optional(), since: z.string(), observed_at: z.string(),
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
  verification: verificationSchema.optional(),
  status: ticketStatusSchema.optional(), status_reason: z.string().optional(), agent_state: agentStateSchema.optional(),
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
  stages: z.array(z.object({ name:z.string(), agent:z.string().optional(), prompt: z.string().optional() })),
});
export const snapshotSchema = z.object({
  projects: z.array(z.object({
    apiVersion: z.literal("awf/v1"), kind: z.literal("Project"),
    metadata: z.object({ project: z.string() }), spec: z.object({
      agentRuntime: z.object({ type: z.string(), paseo: z.object({ projectKey: z.string() }).optional() }).optional(),
      agents: z.array(agentDefinitionSchema).optional(),
      workflows: z.record(z.string(), workflowSchema),
    }),
  })),
  tickets: z.array(ticketSchema),
});
export const getBoard = defineRpc({
  name: "board.read", input: z.object({ serverUrl: z.string().min(1).max(2048), includeArchived: z.boolean().optional() }),
  output: snapshotSchema.extend({ serverUrl: z.string() }),
});
/** Every transition attempt for a ticket, oldest first, with its check results. */
export const listVerifications = defineRpc({
  name: "ticket.verifications", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.array(verificationSchema),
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
  name: "ticket.archive", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.object({ ticket: ticketSchema, changed: z.boolean(), workspace_archive: z.object({ status: z.string(), error: z.string().optional() }) }),
});
/** Permanently deletes an archived ticket and its history. */
export const deleteTicket = defineRpc({
  name: "ticket.delete", input: z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() }),
  output: z.object({ deleted: z.literal(true) }),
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
export type Workflow = z.infer<typeof workflowSchema>;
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
    case "awaiting_gate": return "Waiting for your acceptance";
    case "awaiting_input":
      if (!ticket.agent) return "No agent assigned";
      return ticket.agent_state?.pending_permissions?.length ? "Agent needs permission" : "Agent is waiting for input";
    case "failed":
      if (ticket.handoff?.status === "failed" && ticket.handoff.stage === ticket.stage) return "Handoff failed";
      if (ticket.human_gates?.some(g => g.wakeup?.status === "failed")) return "Wake-up failed";
      return "Agent stopped";
    default: return null;
  }
}

export const statusLabels: Record<TicketStatus, string> = {
  backlog: "Backlog", working: "Agent working", awaiting_gate: "Waiting for acceptance", awaiting_input: "Agent waiting for input",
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
  return { attention, working };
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
