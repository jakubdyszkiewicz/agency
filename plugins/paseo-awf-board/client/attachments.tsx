declare const document: { createElement(tag: string): { href: string; download: string; click(): void } };
import { useState } from "react";
import { Image, Pressable, Text, View } from "react-native";
import { Markdown } from "@getpaseo/plugin/client/ui";
import { useRpc } from "@getpaseo/plugin/client";
import { useQuery } from "@tanstack/react-query";
import { listAttachments, uploadAttachment, readAttachment, deleteAttachment } from "../shared/board";

export function Attachments({ serverUrl, ticketId }: { serverUrl: string; ticketId: number }) {
 const list = useRpc(listAttachments), upload = useRpc(uploadAttachment), read = useRpc(readAttachment), remove = useRpc(deleteAttachment);
 const [error, setError] = useState("");
 const [preview, setPreview] = useState<{ id: number; mime: string; data: string } | null>(null);
 const query = useQuery({ queryKey: ["attachments", serverUrl, ticketId], queryFn: () => list({ serverUrl, ticketId }), retry: false });
 async function uploadFile(file: File) {
  try { setError(""); if (file.size > 10 * 1024 * 1024) throw new Error("File exceeds 10 MiB.");
   const data = await new Promise<string>((resolve, reject) => { const reader = new FileReader(); reader.onerror = () => reject(new Error("Could not read file.")); reader.onload = () => resolve(String(reader.result).split(",", 2)[1]); reader.readAsDataURL(file); });
   await upload({ serverUrl, ticketId, filename: file.name, mime: file.type || "application/octet-stream", data }); await query.refetch();
  } catch (e) { setError(String(e)); }
 }
 async function fetchFile(a: { id: number; mime: string; filename: string }, download: boolean) {
  try { setError(""); const { data } = await read({ serverUrl, ticketId, attachmentId: a.id });
   if (download) { const link = document.createElement("a"); link.href = `data:application/octet-stream;base64,${data}`; link.download = a.filename; link.click(); }
   else setPreview({ id: a.id, mime: a.mime, data });
  } catch (e) { setError(String(e)); }
 }
 return <View style={{ gap: 8 }}><Text accessibilityRole="header">Attachments</Text>
  <input aria-label="Upload attachment" type="file" onChange={e => { const input = e.currentTarget as unknown as { files?: File[]; value: string }; const file = input.files?.[0]; input.value = ""; if (file) void uploadFile(file); }} />
  {(error || query.error) && <Text accessibilityRole="alert">{error || String(query.error)}</Text>}
  {query.data?.map(a => <View key={a.id} style={{ gap: 5 }}>
   <Text>{a.filename} ({a.size} bytes){a.stage ? ` · ${a.stage}` : ""}{a.commit ? ` · ${a.commit}` : ""}</Text>
   <View style={{ flexDirection: "row", gap: 12 }}>
    <Pressable accessibilityRole="button" accessibilityLabel={`Download ${a.filename}`} onPress={() => void fetchFile(a, true)}><Text>Download</Text></Pressable>
    {(/^(image\/(png|jpeg|gif|webp)|text\/markdown|text\/plain)$/.test(a.mime) || /\.md$/i.test(a.filename)) && <Pressable accessibilityRole="button" accessibilityLabel={`Preview ${a.filename}`} onPress={() => void fetchFile(a, false)}><Text>Preview</Text></Pressable>}
    <Pressable accessibilityRole="button" accessibilityLabel={`Delete ${a.filename}`} onPress={() => void remove({ serverUrl, ticketId, attachmentId: a.id }).then(() => { setPreview(null); return query.refetch(); }).catch(e => setError(String(e)))}><Text>Delete</Text></Pressable>
   </View>
   {preview?.id === a.id && (/^image\/(png|jpeg|gif|webp)$/.test(preview.mime) ? <Image accessibilityLabel={`Preview of ${a.filename}`} source={{ uri: `data:${preview.mime};base64,${preview.data}` }} style={{ width: 300, height: 200 }} resizeMode="contain" /> : <Markdown>{new TextDecoder().decode(Uint8Array.from(atob(preview.data), c => c.charCodeAt(0))).replaceAll("<", "&lt;").replaceAll(">", "&gt;")}</Markdown>)}
  </View>)}
 </View>;
}
