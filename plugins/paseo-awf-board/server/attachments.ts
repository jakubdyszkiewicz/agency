import { Blob as NodeBlob } from "node:buffer";
import type { RpcInput } from "@getpaseo/plugin";
import { listAttachments, uploadAttachment, readAttachment, deleteAttachment } from "../shared/board.ts";
import { client } from "./api-client.ts";

export async function list(input: RpcInput<typeof listAttachments>) {
 return listAttachments.output.parse(await client(input.serverUrl).listAttachments({ id: String(input.ticketId) }));
}
export async function upload(input: RpcInput<typeof uploadAttachment>) {
 const bytes = Buffer.from(input.data, "base64");
 if (bytes.length > 10 * 1024 * 1024 || bytes.toString("base64") !== input.data) throw new Error("Invalid attachment or file exceeds 10 MiB.");
 const result = await client(input.serverUrl).uploadAttachment({ id: String(input.ticketId), filename: input.filename, requestBody: new NodeBlob([bytes], { type: input.mime }) as unknown as Blob });
 return uploadAttachment.output.parse(result);
}
export async function read(input: RpcInput<typeof readAttachment>) {
 const data = await client(input.serverUrl).getAttachment({ id: String(input.ticketId), attachment: String(input.attachmentId) });
 return { data: Buffer.from(data as unknown as ArrayBuffer).toString("base64") };
}
export async function remove(input: RpcInput<typeof deleteAttachment>) {
 await client(input.serverUrl).deleteAttachment({ id: String(input.ticketId), attachment: String(input.attachmentId) });
 return { deleted: true };
}
