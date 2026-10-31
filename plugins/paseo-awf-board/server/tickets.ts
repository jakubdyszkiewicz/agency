import { execCommand } from "@getpaseo/plugin/server";
import type { RpcInput } from "@getpaseo/plugin";
import { acceptStage, archiveTicket, createTicket, dispatchTicket, dispatchReceiptSchema, ticketSchema } from "../shared/board.ts";
import { awfRequest, normalizeServerUrl } from "./board.ts";

export async function archiveBoardTicket({ serverUrl, ticketId }: RpcInput<typeof archiveTicket>) {
  // Archive is a POST with no request body; awfRequest uses a body to select POST.
  const result = await awfRequest(serverUrl, `/api/tickets/${ticketId}/archive`, {});
  const parsed = archiveTicket.output.safeParse(result);
  if (!parsed.success) throw new Error("AWF returned an incompatible archive receipt. Refresh the board to check whether the ticket was archived.");
  return parsed.data;
}

export async function acceptBoardStage({ serverUrl, ticketId, approvalId }: RpcInput<typeof acceptStage>) {
  const response = await awfRequest(serverUrl, `/api/tickets/${ticketId}/accept`, { approval_id: approvalId });
  const parsed = acceptStage.output.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible acceptance receipt. Refresh the board; the decision may already be saved.");
  return parsed.data;
}

export async function createBoardTicket({ serverUrl, ...ticket }: RpcInput<typeof createTicket>) {
  const parsed = ticketSchema.safeParse(await awfRequest(serverUrl, "/api/tickets", ticket));
  if (!parsed.success) throw new Error("AWF returned an incompatible ticket response. Refresh the board before creating another ticket.");
  return parsed.data;
}

type LaunchSettings = { awfExecutable: string; base: string };
type Execute = typeof execCommand;
const dispatching = new Set<string>();

export async function dispatchBoardTicket(
  { serverUrl, ticketId }: RpcInput<typeof dispatchTicket>, settings: LaunchSettings, execute: Execute = execCommand,
) {
  const base = normalizeServerUrl(serverUrl), key = `${base}/tickets/${ticketId}`;
  if (dispatching.has(key)) throw new Error(`Ticket #${ticketId} is already being dispatched. Follow its progress on the board.`);
  dispatching.add(key);
  try {
    const { stdout } = await execute(settings.awfExecutable, [
      "ticket", "dispatch", String(ticketId), "--server", base, "--agent-runtime=paseo", "--base", settings.base, "-o", "json",
    ], { env: process.env, timeout: 300_000, maxBuffer: 1024 * 1024, shell: false });
    const parsed = dispatchReceiptSchema.safeParse(JSON.parse(stdout));
    if (!parsed.success || parsed.data.ticket_id !== ticketId) throw new Error("AWF returned an incompatible dispatch receipt. Refresh the board and inspect Paseo before trying again.");
    return parsed.data;
  } catch (error) {
    if (error && typeof error === "object" && "code" in error && error.code === "ENOENT") {
      throw new Error("AWF CLI was not found on the Paseo host. Open Dispatch settings and enter the path to your built awf executable.");
    }
    if (error && typeof error === "object" && "stderr" in error && typeof error.stderr === "string" && error.stderr.trim()) {
      throw new Error(error.stderr.trim().replace(/^awf:\s*/, ""));
    }
    if (error instanceof SyntaxError || (error && typeof error === "object" && "killed" in error && error.killed)) {
      throw new Error("The launch outcome could not be confirmed. Refresh the board and inspect Paseo before trying again; an agent may already be starting.");
    }
    throw error;
  } finally { dispatching.delete(key); }
}
