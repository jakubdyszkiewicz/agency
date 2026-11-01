import type { RpcInput } from "@getpaseo/plugin";
import { listAttachments, uploadAttachment, readAttachment, deleteAttachment } from "../shared/board.ts";
import { awfRequest, normalizeServerUrl } from "./board.ts";

export async function list(input: RpcInput<typeof listAttachments>) {
 return listAttachments.output.parse(await awfRequest(input.serverUrl, `/api/tickets/${input.ticketId}/attachments`));
}
async function send(serverUrl: string, path: string, init: RequestInit) {
 const response = await fetch(`${normalizeServerUrl(serverUrl)}${path}`, { ...init, redirect: "error" });
 if (!response.ok) { const body = await response.text(); throw new Error(`AWF returned HTTP ${response.status}: ${body.slice(0, 1024)}`); }
 return response;
}
export async function upload(input: RpcInput<typeof uploadAttachment>) {
 const bytes = Buffer.from(input.data, "base64");
 if (bytes.length > 10 * 1024 * 1024 || bytes.toString("base64") !== input.data) throw new Error("Invalid attachment or file exceeds 10 MiB.");
 const q = new URLSearchParams({ filename: input.filename });
 const response = await send(input.serverUrl, `/api/tickets/${input.ticketId}/attachments?${q}`, { method: "POST", headers: { "Content-Type": input.mime }, body: bytes });
 return uploadAttachment.output.parse(await response.json());
}
export async function read(input: RpcInput<typeof readAttachment>) {
 const response = await send(input.serverUrl, `/api/tickets/${input.ticketId}/attachments/${input.attachmentId}`, {});
 const length = Number(response.headers.get("content-length")); if (length > 10 * 1024 * 1024) throw new Error("Attachment exceeds 10 MiB.");
 const bytes = await response.arrayBuffer(); if (bytes.byteLength > 10 * 1024 * 1024) throw new Error("Attachment exceeds 10 MiB.");
 return { data: Buffer.from(bytes).toString("base64") };
}
export async function remove(input: RpcInput<typeof deleteAttachment>) {
 await send(input.serverUrl, `/api/tickets/${input.ticketId}/attachments/${input.attachmentId}`, { method: "DELETE" }); return { deleted: true };
}
