import type { RpcInput } from "@getpaseo/plugin";
import { acceptStage, archiveTicket, createTicket, decideFinding, deleteTicket, dispatchTicket, dispatchReceiptSchema, getPullRequestDetail, listReviews, listVerifications, moveOnTicket, pullRequestSchema, pullRequestSummarySchema, resumePullRequest, ticketSchema } from "../shared/board.ts";
import { normalizeServerUrl } from "./board.ts";
import { client } from "./api-client.ts";
import { DecideFinding } from "./generated/api/models/DecideFinding.ts";

export async function archiveBoardTicket({ serverUrl, ticketId }: RpcInput<typeof archiveTicket>, token = "") {
  const result = await client(serverUrl, token).archiveTicket({ id: String(ticketId) });
  const parsed = archiveTicket.output.safeParse(result);
  if (!parsed.success) throw new Error("AWF returned an incompatible archive receipt. Refresh the board to check whether the ticket was archived.");
  return parsed.data;
}

// The board deletes only archived tickets, so a stale view cannot delete active work.
export async function deleteBoardTicket({ serverUrl, ticketId }: RpcInput<typeof deleteTicket>, token = "") {
  const api = client(serverUrl, token);
  const ticket = ticketSchema.safeParse(await api.getTicket({ id: String(ticketId) }));
  if (!ticket.success) throw new Error("AWF returned an incompatible ticket. Refresh the board before deleting.");
  if (!ticket.data.archived_at) throw new Error(`Ticket #${ticketId} is not archived. Archive it before deleting it.`);
  await api.deleteTicket({ id: String(ticketId) });
  return { deleted: true as const };
}

export async function acceptBoardStage({ serverUrl, ticketId, approvalId }: RpcInput<typeof acceptStage>, token = "") {
  const response = await client(serverUrl, token).acceptTicket({ id: String(ticketId), requestBody: { approval_id: approvalId } });
  const parsed = acceptStage.output.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible acceptance receipt. Refresh the board; the decision may already be saved.");
  return parsed.data;
}

export async function listTicketVerifications({ serverUrl, ticketId }: RpcInput<typeof listVerifications>, token = "") {
  const response = await client(serverUrl, token).listVerifications({ id: String(ticketId) });
  const parsed = listVerifications.output.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible verification history. Update the AWF server to one with GET /api/v1/tickets/{id}/verifications.");
  return parsed.data;
}

export async function createBoardTicket({ serverUrl, ...ticket }: RpcInput<typeof createTicket>, token = "") {
  const parsed = ticketSchema.safeParse(await client(serverUrl, token).createTicket({ requestBody: ticket }));
  if (!parsed.success) throw new Error("AWF returned an incompatible ticket response. Refresh the board before creating another ticket.");
  return parsed.data;
}

export async function dispatchBoardTicket(
  { serverUrl, ticketId }: RpcInput<typeof dispatchTicket>, settings: { base: string }, token = "",
) {
  const result = await client(serverUrl, token).launchDispatch({ id: String(ticketId), requestBody: { server_url: normalizeServerUrl(serverUrl), base: settings.base } });
  const parsed = dispatchReceiptSchema.safeParse(result);
  if (!parsed.success || parsed.data.ticket_id !== ticketId) throw new Error("AWF returned an incompatible dispatch receipt. Refresh the board and inspect Paseo before trying again.");
  return parsed.data;
}

export async function listTicketReviews({ serverUrl, ticketId }: RpcInput<typeof listReviews>, token = "") {
  const response = await client(serverUrl, token).listReviews({ id: String(ticketId) });
  const parsed = listReviews.output.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible review history. Update the AWF server to one with GET /api/v1/tickets/{id}/reviews.");
  return parsed.data;
}

/** Records an admin decision with the board's credential, like a gate acceptance. */
export async function decideReviewFinding({ serverUrl, ticketId, reviewId, finding, decision, message }: RpcInput<typeof decideFinding>, token = "") {
  const response = await client(serverUrl, token).decideFinding({ id: String(ticketId), review: reviewId, finding, requestBody: { decision: decision === "dismiss" ? DecideFinding.decision.DISMISS : DecideFinding.decision.UPHOLD, ...(message?.trim() ? { message: message.trim() } : {}) } });
  const parsed = decideFinding.output.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible review receipt. Refresh the board; the decision may already be saved.");
  return parsed.data;
}

export async function getTicketPullRequest({ serverUrl, ticketId, watchId }: RpcInput<typeof getPullRequestDetail>, token = "") {
  const response = await client(serverUrl, token).getPullRequest({ id: String(ticketId), pr: watchId });
  const parsed = pullRequestSchema.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible pull request. Update the AWF server to one with GET /api/v1/tickets/{id}/pull-requests/{pr}.");
  return parsed.data;
}

/** Resumes an escalated watch, or ends a closed one, with the board's admin credential. */
export async function resumeTicketPullRequest({ serverUrl, ticketId, watchId, rounds, message }: RpcInput<typeof resumePullRequest>, token = "") {
  const response = await client(serverUrl, token).resumePullRequest({ id: String(ticketId), pr: watchId, requestBody: { ...(rounds ? { rounds } : {}), ...(message?.trim() ? { message: message.trim() } : {}) } });
  const parsed = pullRequestSummarySchema.safeParse(response);
  if (!parsed.success) throw new Error("AWF returned an incompatible pull request receipt. Refresh the board; the resume may already be saved.");
  return parsed.data;
}

/** The admin transition that moves a ticket past a pull request stage whose PR is closed. */
export async function moveOnBoardTicket({ serverUrl, ticketId }: RpcInput<typeof moveOnTicket>, token = "") {
  const parsed = ticketSchema.safeParse(await client(serverUrl, token).transitionTicket({ id: String(ticketId), requestBody: {} }));
  if (!parsed.success) throw new Error("AWF returned an incompatible ticket. Refresh the board; the ticket may already have moved on.");
  return parsed.data;
}
