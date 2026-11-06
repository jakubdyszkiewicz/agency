import type { RpcInput } from "@getpaseo/plugin";
import { acceptStage, archiveTicket, createTicket, dispatchTicket, dispatchReceiptSchema, ticketSchema } from "../shared/board.ts";
import { normalizeServerUrl } from "./board.ts";
import { client } from "./api-client.ts";

export async function archiveBoardTicket({ serverUrl, ticketId }: RpcInput<typeof archiveTicket>) {
  const result = await client(serverUrl).archiveTicket({ id: String(ticketId) });
  const parsed = archiveTicket.output.safeParse(result);
  if (!parsed.success) throw new Error("AWF returned an incompatible archive receipt. Refresh the board to check whether the ticket was archived.");
  return parsed.data;
}

export async function acceptBoardStage({ serverUrl, ticketId, approvalId }: RpcInput<typeof acceptStage>) {
  const response = await client(serverUrl).acceptTicket({ id: String(ticketId), requestBody: { approval_id: approvalId } });
  const parsed = acceptStage.output.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible acceptance receipt. Refresh the board; the decision may already be saved.");
  return parsed.data;
}

export async function createBoardTicket({ serverUrl, ...ticket }: RpcInput<typeof createTicket>) {
  const parsed = ticketSchema.safeParse(await client(serverUrl).createTicket({ requestBody: ticket }));
  if (!parsed.success) throw new Error("AWF returned an incompatible ticket response. Refresh the board before creating another ticket.");
  return parsed.data;
}

export async function dispatchBoardTicket(
  { serverUrl, ticketId }: RpcInput<typeof dispatchTicket>, settings: { base: string },
) {
  const result = await client(serverUrl).launchDispatch({ id: String(ticketId), requestBody: { server_url: normalizeServerUrl(serverUrl), base: settings.base } });
  const parsed = dispatchReceiptSchema.safeParse(result);
  if (!parsed.success || parsed.data.ticket_id !== ticketId) throw new Error("AWF returned an incompatible dispatch receipt. Refresh the board and inspect Paseo before trying again.");
  return parsed.data;
}
