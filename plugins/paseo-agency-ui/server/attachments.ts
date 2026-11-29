import { Blob as NodeBlob } from "node:buffer";
import type { RpcInput } from "@getpaseo/plugin";
import { listAttachments, uploadAttachment, readAttachment, readAttachmentRange, deleteAttachment } from "../shared/board.ts";
import { client } from "./api-client.ts";

export async function list(input: RpcInput<typeof listAttachments>, token = "") {
 return listAttachments.output.parse(await client(input.serverUrl, token).listAttachments({ id: String(input.ticketId) }));
}
export async function upload(input: RpcInput<typeof uploadAttachment>, token = "") {
 const bytes = Buffer.from(input.data, "base64");
 if (bytes.length > 10 * 1024 * 1024 || bytes.toString("base64") !== input.data) throw new Error("Invalid attachment or file exceeds 10 MiB.");
 const result = await client(input.serverUrl, token).uploadAttachment({ id: String(input.ticketId), filename: input.filename, requestBody: new NodeBlob([bytes], { type: input.mime }) as unknown as Blob });
 return uploadAttachment.output.parse(result);
}
export async function read(input: RpcInput<typeof readAttachment>, token = "") {
 const data = await client(input.serverUrl, token).getAttachment({ id: String(input.ticketId), attachment: String(input.attachmentId) });
 return { data: Buffer.from(data as unknown as ArrayBuffer).toString("base64") };
}
/**
 * Reads length bytes from offset with an HTTP Range request. An Agency server
 * without Range support answers 200 with the whole file; the slice is taken here.
 */
export async function readRange(input: RpcInput<typeof readAttachmentRange>, token = "") {
 const expected = Math.min(input.length, input.size - input.offset);
 if (expected <= 0) throw new Error("The range is outside the attachment.");
 const body = await client(input.serverUrl, token).getAttachment({ id: String(input.ticketId), attachment: String(input.attachmentId), range: `bytes=${input.offset}-${input.offset + input.length - 1}` });
 const bytes = Buffer.from(body as unknown as ArrayBuffer);
 if (bytes.length === expected) return { data: bytes.toString("base64") };
 if (bytes.length === input.size) return { data: bytes.subarray(input.offset, input.offset + expected).toString("base64") };
 throw new Error("Agency returned a different part of the attachment than requested.");
}
export async function remove(input: RpcInput<typeof deleteAttachment>, token = "") {
 await client(input.serverUrl, token).deleteAttachment({ id: String(input.ticketId), attachment: String(input.attachmentId) });
 return { deleted: true };
}
