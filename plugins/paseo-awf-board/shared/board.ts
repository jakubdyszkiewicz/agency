import { defineRpc, defineSettings } from "@getpaseo/plugin";
import { z } from "zod";

export const humanGateSchema = z.object({
  id: z.string().min(1), ticket_id: z.number().int().positive(), stage: z.string(), to: z.string(),
  check_name: z.string(), attempt_id: z.string(), status: z.enum(["pending", "accepted"]),
  created_at: z.string(), accepted_at: z.string().optional(),
  wakeup: z.object({ status: z.string(), attempts: z.number().int(), error: z.string().optional() }).optional(),
});

export const ticketSchema = z.object({
  id: z.number().int().positive(), title: z.string(), description: z.string(),
  project: z.string().optional(), workflow: z.string().optional(), stage: z.string().optional(),
  created_at: z.string(), updated_at: z.string(), prompt: z.string().optional(),
  archived_at: z.string().optional(),
  terminal: z.boolean().optional(), next_stages: z.array(z.string()).optional(),
  human_gates: z.array(humanGateSchema).optional(),
  agent: z.object({ runtime: z.literal("paseo"), host_id: z.string().min(1), workspace_id: z.string().optional(), agent_id: z.string().min(1), claimed_at: z.string() }).optional(),
});
export const workflowSchema = z.object({
  initialStage: z.string(),
  startStage: z.string().optional(),
  stages: z.record(z.string(), z.object({ prompt: z.string().optional(), terminal: z.boolean().optional() })),
  transitions: z.array(z.object({ from: z.string(), to: z.string() })).optional(),
});
export const snapshotSchema = z.object({
  projects: z.array(z.object({
    apiVersion: z.literal("awf/v1alpha1"), kind: z.literal("ProjectWorkflows"),
    metadata: z.object({ project: z.string() }), spec: z.object({
      agentRuntime: z.object({ type: z.string(), paseo: z.object({ projectId: z.string() }).optional() }).optional(),
      workflows: z.record(z.string(), workflowSchema),
    }),
  })),
  tickets: z.array(ticketSchema),
});
export const getBoard = defineRpc({
  name: "board.read", input: z.object({ serverUrl: z.string().min(1).max(2048), includeArchived: z.boolean().optional() }),
  output: snapshotSchema.extend({ serverUrl: z.string() }),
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
export const preferences = defineSettings({
  id: "connection", scope: "host", version: 1,
  schema: z.object({
    serverUrl: z.string().min(1).max(2048).default("http://127.0.0.1:8080"),
    awfExecutable: z.string().trim().min(1).default("awf"),
    base: z.string().trim().min(1).default("main"),
  }),
});
export type Ticket = z.infer<typeof ticketSchema>;
export type Workflow = z.infer<typeof workflowSchema>;
export type Snapshot = z.infer<typeof snapshotSchema>;

export function canDispatch(ticket: Ticket, projects: Snapshot["projects"]) {
  const runtime = projects.find(p => p.metadata.project === ticket.project)?.spec.agentRuntime;
  return !ticket.archived_at && ticket.stage === "backlog" && !ticket.agent && runtime?.type === "paseo" && !!runtime.paseo?.projectId;
}

export function agentLinkState(agent: Ticket["agent"], hosts: readonly { serverId: string; status: string }[], navigationAvailable: boolean) {
  if (!agent) return { canOpen: false, label: "No agent linked" };
  if (!navigationAvailable) return { canOpen: false, label: "Agent navigation unavailable" };
  const host = hosts.find(h => h.serverId === agent.host_id);
  if (!host) return { canOpen: false, label: "Paseo host is not connected" };
  if (host.status !== "online") return { canOpen: false, label: "Paseo host is offline" };
  return { canOpen: true, label: "Open agent thread" };
}

// Layout order is guidance only; it does not grant permission to transition.
export function stageOrder(workflow: Workflow): string[] {
  const result: string[] = [], seen = new Set<string>(), queue = [workflow.initialStage];
  while (queue.length) {
    const stage = queue.shift()!;
    if (seen.has(stage) || !workflow.stages[stage]) continue;
    seen.add(stage); result.push(stage);
    for (const edge of workflow.transitions ?? []) if (edge.from === stage) queue.push(edge.to);
  }
  return [...result, ...Object.keys(workflow.stages).filter(stage => !seen.has(stage)).sort((a, b) =>
    Number(!!workflow.stages[a]?.terminal) - Number(!!workflow.stages[b]?.terminal) || a.localeCompare(b))];
}

export function boardGroups(snapshot: Snapshot, project: string, workflow: string, search: string) {
  const query = search.trim().toLowerCase();
  const visible = snapshot.tickets.filter(t => (!project || (project === "@unassigned" ? !t.project : t.project === project)) &&
    (!workflow || t.workflow === workflow) && `${t.id} ${t.title} ${t.description} ${t.project ?? ""} ${t.workflow ?? ""}`.toLowerCase().includes(query));
  const groups = snapshot.projects.filter(p => !project || p.metadata.project === project).flatMap(p =>
    Object.entries(p.spec.workflows).filter(([name]) => !workflow || name === workflow).map(([name, definition]) => ({
      key: `${p.metadata.project}/${name}`, project: p.metadata.project, workflow: name,
      stages: stageOrder(definition).map(stage => ({ name: stage, terminal: !!definition.stages[stage]?.terminal })),
      tickets: visible.filter(t => t.project === p.metadata.project && t.workflow === name),
    })));
  const unassigned = visible.filter(t => !t.project);
  if (unassigned.length) groups.push({ key: "@unassigned", project: "Unassigned", workflow: "", stages: [{ name: "Unassigned", terminal: false }], tickets: unassigned });
  return groups;
}

const attachmentSchema = z.object({ id: z.number().int().positive(), ticket_id: z.number().int().positive(), filename: z.string(), mime: z.string(), size: z.number(), created_at: z.string(), stage: z.string().optional(), commit: z.string().optional() });
const attachmentInput = z.object({ serverUrl: z.string().min(1).max(2048), ticketId: z.number().int().positive() });
export const listAttachments = defineRpc({ name: "attachment.list", input: attachmentInput, output: z.array(attachmentSchema) });
export const uploadAttachment = defineRpc({ name: "attachment.upload", input: attachmentInput.extend({ filename: z.string().min(1).max(255), mime: z.string().min(1).max(255), data: z.string().max(13981016) }), output: attachmentSchema });
export const readAttachment = defineRpc({ name: "attachment.read", input: attachmentInput.extend({ attachmentId: z.number().int().positive() }), output: z.object({ data: z.string().max(13981016) }) });
export const deleteAttachment = defineRpc({ name: "attachment.delete", input: attachmentInput.extend({ attachmentId: z.number().int().positive() }), output: z.object({ deleted: z.boolean() }) });
