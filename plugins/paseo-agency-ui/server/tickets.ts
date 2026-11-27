import type { RpcInput } from "@getpaseo/plugin";
import { acceptStage, answerTicketQuestion, archiveTicket, createTicket, getConversation, getProjectRetros, getRetroRequests, getRetros, requestRetros, leadReceiptSchema, leadSessionSchema, messageSchema, questionSchema, sendTicketMessage, startLead, stopLead, decideFinding, deleteTicket, dispatchTicket, dispatchReceiptSchema, getPullRequestDetail, getTicketTrace, listReviews, listVerifications, moveOnTicket, pullRequestSchema, pullRequestSummarySchema, resumePullRequest, ticketSchema } from "../shared/board.ts";
import { normalizeServerUrl } from "./board.ts";
import { AgencyHttpError, client } from "./api-client.ts";
import { DecideFinding } from "./generated/api/models/DecideFinding.ts";

export async function archiveBoardTicket({ serverUrl, ticketId, force }: RpcInput<typeof archiveTicket>, token = "") {
  const result = await client(serverUrl, token).archiveTicket({ id: String(ticketId), force });
  const parsed = archiveTicket.output.safeParse(result);
  if (!parsed.success) throw new Error("Agency returned an incompatible archive receipt. Refresh the board to check whether the ticket was archived.");
  return parsed.data;
}

// The board deletes only archived tickets, so a stale view cannot delete active work.
export async function deleteBoardTicket({ serverUrl, ticketId }: RpcInput<typeof deleteTicket>, token = "") {
  const api = client(serverUrl, token);
  const ticket = ticketSchema.safeParse(await api.getTicket({ id: String(ticketId) }));
  if (!ticket.success) throw new Error("Agency returned an incompatible ticket. Refresh the board before deleting.");
  if (!ticket.data.archived_at) throw new Error(`Ticket #${ticketId} is not archived. Archive it before deleting it.`);
  await api.deleteTicket({ id: String(ticketId) });
  return { deleted: true as const };
}

export async function acceptBoardStage({ serverUrl, ticketId, approvalId }: RpcInput<typeof acceptStage>, token = "") {
  const response = await client(serverUrl, token).acceptTicket({ id: String(ticketId), requestBody: { approval_id: approvalId } });
  const parsed = acceptStage.output.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible acceptance receipt. Refresh the board; the decision may already be saved.");
  return parsed.data;
}

export async function listTicketVerifications({ serverUrl, ticketId }: RpcInput<typeof listVerifications>, token = "") {
  const response = await client(serverUrl, token).listVerifications({ id: String(ticketId) });
  const parsed = listVerifications.output.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible verification history. Update the Agency server to one with GET /api/v1/tickets/{id}/verifications.");
  return parsed.data;
}

/** One page of the ticket's trace. Agency answers 503 while tracing is disabled, which is a state, not an error. */
export async function readTicketTrace({ serverUrl, ticketId, since, traceId, pageToken }: RpcInput<typeof getTicketTrace>, token = "") {
  let response: unknown;
  try {
    response = await client(serverUrl, token).getTicketTrace({ id: String(ticketId), since, traceId, pageToken, limit: 1000 });
  } catch (error) {
    if (error instanceof AgencyHttpError && error.status === 503) return { disabled: true, spans: [] };
    if (error instanceof AgencyHttpError && error.status === 404) throw new Error("Agency has no trace for this ticket: it was deleted, or the server predates ticket traces (GET /api/v1/tickets/{id}/trace).");
    throw error;
  }
  const page = response as { spans?: unknown; next_page_token?: unknown } | null;
  const parsed = getTicketTrace.output.safeParse({ disabled: false, spans: page?.spans, next_page_token: page?.next_page_token || undefined });
  if (!parsed.success) throw new Error("Agency returned an incompatible trace. Update the Agency server to one with GET /api/v1/tickets/{id}/trace.");
  return parsed.data;
}

export async function createBoardTicket({ serverUrl, ...ticket }: RpcInput<typeof createTicket>, token = "") {
  const parsed = ticketSchema.safeParse(await client(serverUrl, token).createTicket({ requestBody: ticket }));
  if (!parsed.success) throw new Error("Agency returned an incompatible ticket response. Refresh the board before creating another ticket.");
  return parsed.data;
}

export async function dispatchBoardTicket(
  { serverUrl, ticketId }: RpcInput<typeof dispatchTicket>, settings: { base: string }, token = "",
) {
  const result = await client(serverUrl, token).launchDispatch({ id: String(ticketId), requestBody: { server_url: normalizeServerUrl(serverUrl), base: settings.base } });
  const parsed = dispatchReceiptSchema.safeParse(result);
  if (!parsed.success || parsed.data.ticket_id !== ticketId) throw new Error("Agency returned an incompatible dispatch receipt. Refresh the board and inspect Paseo before trying again.");
  return parsed.data;
}

export async function listTicketReviews({ serverUrl, ticketId }: RpcInput<typeof listReviews>, token = "") {
  const response = await client(serverUrl, token).listReviews({ id: String(ticketId) });
  const parsed = listReviews.output.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible review history. Update the Agency server to one with GET /api/v1/tickets/{id}/reviews.");
  return parsed.data;
}

/** Records an admin decision with the board's credential, like a gate acceptance. */
export async function decideReviewFinding({ serverUrl, ticketId, reviewId, finding, decision, message }: RpcInput<typeof decideFinding>, token = "") {
  const response = await client(serverUrl, token).decideFinding({ id: String(ticketId), review: reviewId, finding, requestBody: { decision: decision === "dismiss" ? DecideFinding.decision.DISMISS : DecideFinding.decision.UPHOLD, ...(message?.trim() ? { message: message.trim() } : {}) } });
  const parsed = decideFinding.output.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible review receipt. Refresh the board; the decision may already be saved.");
  return parsed.data;
}

export async function getTicketPullRequest({ serverUrl, ticketId, watchId }: RpcInput<typeof getPullRequestDetail>, token = "") {
  const response = await client(serverUrl, token).getPullRequest({ id: String(ticketId), pr: watchId });
  const parsed = pullRequestSchema.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible pull request. Update the Agency server to one with GET /api/v1/tickets/{id}/pull-requests/{pr}.");
  return parsed.data;
}

/** Resumes an escalated watch, or ends a closed one, with the board's admin credential. */
export async function resumeTicketPullRequest({ serverUrl, ticketId, watchId, rounds, message }: RpcInput<typeof resumePullRequest>, token = "") {
  const response = await client(serverUrl, token).resumePullRequest({ id: String(ticketId), pr: watchId, requestBody: { ...(rounds ? { rounds } : {}), ...(message?.trim() ? { message: message.trim() } : {}) } });
  const parsed = pullRequestSummarySchema.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible pull request receipt. Refresh the board; the resume may already be saved.");
  return parsed.data;
}

/** The admin transition that moves a ticket past a pull request stage whose PR is closed. */
export async function moveOnBoardTicket({ serverUrl, ticketId }: RpcInput<typeof moveOnTicket>, token = "") {
  const parsed = ticketSchema.safeParse(await client(serverUrl, token).transitionTicket({ id: String(ticketId), requestBody: {} }));
  if (!parsed.success) throw new Error("Agency returned an incompatible ticket. Refresh the board; the ticket may already have moved on.");
  return parsed.data;
}

/** The ticket's questions and messages with their delivery status. */
export async function readConversation({ serverUrl, ticketId }: RpcInput<typeof getConversation>, token = "") {
  const api = client(serverUrl, token);
  const [questions, messages] = await Promise.all([api.listTicketQuestions({ id: String(ticketId) }), api.listTicketMessages({ id: String(ticketId) })]);
  const parsed = getConversation.output.safeParse({ questions, messages });
  if (!parsed.success) throw new Error("Agency returned an incompatible conversation. Update the Agency server to one with questions and messages.");
  return parsed.data;
}

/** The ticket's retros, oldest first. */
export async function readRetros({ serverUrl, ticketId }: RpcInput<typeof getRetros>, token = "") {
  const retros = await client(serverUrl, token).listRetros({ id: String(ticketId) });
  const parsed = getRetros.output.safeParse(retros);
  if (!parsed.success) throw new Error("Agency returned incompatible retros. Update the Agency server to one with ticket retros.");
  return parsed.data;
}

/** The retros of every ticket of the project, archived ones included, oldest first. */
export async function readProjectRetros({ serverUrl, project }: RpcInput<typeof getProjectRetros>, token = "") {
  const retros = await client(serverUrl, token).listProjectRetros({ project });
  const parsed = getProjectRetros.output.safeParse(retros);
  if (!parsed.success) throw new Error("Agency returned incompatible project retros. Update the Agency server to one with the project retro list.");
  return parsed.data;
}

/** The retro requests of a ticket, from its full record (snapshots omit them). */
export async function readRetroRequests({ serverUrl, ticketId }: RpcInput<typeof getRetroRequests>, token = "") {
  const ticket = await client(serverUrl, token).getTicket({ id: String(ticketId) });
  const parsed = getRetroRequests.output.safeParse((ticket as { retro_requests?: unknown }).retro_requests ?? []);
  if (!parsed.success) throw new Error("Agency returned incompatible retro requests. Update the Agency server to one with automatic retros.");
  return parsed.data;
}

/** Asks the stage agents of a done ticket for a retro again; Agency never asks one session twice. */
export async function requestBoardRetros({ serverUrl, ticketId }: RpcInput<typeof requestRetros>, token = "") {
  const response = await client(serverUrl, token).requestRetros({ id: String(ticketId) });
  const parsed = requestRetros.output.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned incompatible retro requests. Refresh the ticket to see whether they were sent.");
  return parsed.data;
}

/** Answers a question with the board's admin credential; Agency delivers the answer to the worker. */
export async function answerBoardQuestion({ serverUrl, ticketId, number, body }: RpcInput<typeof answerTicketQuestion>, token = "") {
  const response = await client(serverUrl, token).answerQuestion({ id: String(ticketId), number: `Q${number}`, requestBody: { body } });
  const parsed = questionSchema.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible answer receipt. Refresh the board; the answer may already be saved.");
  return parsed.data;
}

/** Sends a message to the ticket's current worker. Agency decides the recipient. */
export async function sendBoardMessage({ serverUrl, ticketId, body, interrupt }: RpcInput<typeof sendTicketMessage>, token = "") {
  const response = await client(serverUrl, token).sendMessage({ id: String(ticketId), requestBody: { body, ...(interrupt ? { interrupt: true } : {}) } });
  const parsed = messageSchema.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible message receipt. Refresh the board; the message may already be saved.");
  return parsed.data;
}

/** Starts the lead, or replaces it, never retried: Agency reserves one lead session per project. */
export async function startBoardLead({ serverUrl, project, replace }: RpcInput<typeof startLead>, token = "") {
  const response = await client(serverUrl, token).startLead({ project, requestBody: { server_url: normalizeServerUrl(serverUrl), ...(replace ? { replace: true } : {}) } });
  const parsed = leadReceiptSchema.safeParse(response);
  if (!parsed.success) throw new Error("Agency returned an incompatible lead receipt. Refresh the board and inspect Paseo before trying again.");
  return parsed.data;
}

export async function stopBoardLead({ serverUrl, project }: RpcInput<typeof stopLead>, token = "") {
  const parsed = leadSessionSchema.safeParse(await client(serverUrl, token).stopLead({ project }));
  if (!parsed.success) throw new Error("Agency returned an incompatible lead receipt. Refresh the board; the lead may already be stopped.");
  return parsed.data;
}
