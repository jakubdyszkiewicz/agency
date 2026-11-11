import { list, upload, read, remove } from "./server/attachments";
import { listAttachments, uploadAttachment, readAttachment, deleteAttachment } from "./shared/board";
import type { PluginServerContext } from "@getpaseo/plugin/server";
import { normalizeServerUrl, readBoard } from "./server/board";
import { acceptBoardStage, archiveBoardTicket, createBoardTicket, decideReviewFinding, deleteBoardTicket, dispatchBoardTicket, getTicketPullRequest, listTicketReviews, listTicketVerifications, moveOnBoardTicket, resumeTicketPullRequest } from "./server/tickets";
import { acceptStage, archiveTicket, createTicket, decideFinding, deleteTicket, dispatchTicket, getBoard, getPullRequestDetail, listReviews, listVerifications, moveOnTicket, preferences, resumePullRequest } from "./shared/board";

export default function contribute(server: PluginServerContext) {
  const settings = server.registerSettings(preferences);
  // Never send a stored credential to an RPC-provided URL other than its configured server.
  async function connection(serverUrl: string) {
    const state = await settings.read();
    if (state.status !== "ready") throw new Error("Could not read AWF connection settings.");
    if (normalizeServerUrl(serverUrl) !== normalizeServerUrl(state.values.serverUrl)) throw new Error("AWF server does not match the saved connection.");
    return state.values;
  }
  server.handle(getBoard, async input => readBoard(input, (await connection(input.serverUrl)).token));
  server.handle(listAttachments, async input => list(input, (await connection(input.serverUrl)).token));
  server.handle(uploadAttachment, async input => upload(input, (await connection(input.serverUrl)).token));
  server.handle(readAttachment, async input => read(input, (await connection(input.serverUrl)).token));
  server.handle(deleteAttachment, async input => remove(input, (await connection(input.serverUrl)).token));
  server.handle(listVerifications, async input => listTicketVerifications(input, (await connection(input.serverUrl)).token));
  server.handle(listReviews, async input => listTicketReviews(input, (await connection(input.serverUrl)).token));
  server.handle(decideFinding, async input => decideReviewFinding(input, (await connection(input.serverUrl)).token));
  server.handle(getPullRequestDetail, async input => getTicketPullRequest(input, (await connection(input.serverUrl)).token));
  server.handle(resumePullRequest, async input => resumeTicketPullRequest(input, (await connection(input.serverUrl)).token));
  server.handle(moveOnTicket, async input => moveOnBoardTicket(input, (await connection(input.serverUrl)).token));
  server.handle(createTicket, async input => createBoardTicket(input, (await connection(input.serverUrl)).token));
  server.handle(acceptStage, async input => acceptBoardStage(input, (await connection(input.serverUrl)).token));
  server.handle(archiveTicket, async input => archiveBoardTicket(input, (await connection(input.serverUrl)).token));
  server.handle(deleteTicket, async input => deleteBoardTicket(input, (await connection(input.serverUrl)).token));
  server.handle(dispatchTicket, async input => {
    const values = await connection(input.serverUrl);
    return dispatchBoardTicket(input, values, values.token);
  });
  return () => {};
}
