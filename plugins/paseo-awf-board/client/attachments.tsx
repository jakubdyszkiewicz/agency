type PreviewKeyEvent = { key: string; preventDefault(): void; stopPropagation(): void };
declare const document: {
  createElement(tag: string): { href: string; download: string; click(): void };
  addEventListener(type: "keydown", listener: (event: PreviewKeyEvent) => void, capture: boolean): void;
  removeEventListener(type: "keydown", listener: (event: PreviewKeyEvent) => void, capture: boolean): void;
};
import type { PluginSurfaceProps } from "@getpaseo/plugin/client";
import { useRpc } from "@getpaseo/plugin/client";
import { Icon, Markdown, ScrollView } from "@getpaseo/plugin/client/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { ActivityIndicator, Image, Modal, Platform, Pressable, StyleSheet, Text, View, useWindowDimensions } from "react-native";
import { listAttachments, uploadAttachment, readAttachment, deleteAttachment } from "../shared/board";

type Theme = PluginSurfaceProps["theme"];
export type Attachment = { id: number; filename: string; mime: string; size: number; stage?: string; commit?: string };
const rasterImage = /^image\/(png|jpeg|gif|webp)$/;

function fileSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function message(error: unknown) {
  if (error && typeof error === "object" && "userMessage" in error && typeof error.userMessage === "string") return error.userMessage;
  return error instanceof Error ? error.message : "Could not load the attachment. Please try again.";
}

function canPreview(attachment: Attachment) {
  return rasterImage.test(attachment.mime) || /^text\/(markdown|plain)$/.test(attachment.mime) || /\.md$/i.test(attachment.filename);
}

function Action({ label, icon, onPress, theme, disabled = false }: {
  label: string; icon: string; onPress(): void; theme: Theme; disabled?: boolean;
}) {
  return <Pressable accessibilityRole="button" accessibilityLabel={label} disabled={disabled} accessibilityState={{ disabled }}
    onPress={onPress} style={({ pressed }) => [styles.iconButton, { backgroundColor: pressed ? theme.colors.surface2 : "transparent", opacity: disabled ? 0.4 : 1 }]}>
    <Icon name={icon} size={16} color={theme.colors.foregroundMuted} />
  </Pressable>;
}

function Thumbnail({ attachment, serverUrl, ticketId, theme, onPress }: {
  attachment: Attachment; serverUrl: string; ticketId: number; theme: Theme; onPress(): void;
}) {
  const read = useRpc(readAttachment), colors = theme.colors;
  const preview = useQuery({ queryKey: ["awf-attachment", serverUrl, ticketId, attachment.id],
    queryFn: () => read({ serverUrl, ticketId, attachmentId: attachment.id }), staleTime: Infinity, retry: false });
  return <Pressable accessibilityRole="button" accessibilityLabel={`Preview ${attachment.filename}`} onPress={onPress}
    style={({ pressed }) => [styles.thumbnail, { backgroundColor: colors.surface0, opacity: pressed ? 0.75 : 1 }]}>
    {preview.isPending ? <ActivityIndicator color={colors.foregroundMuted} /> : preview.data ?
      <Image accessibilityLabel={`Thumbnail of ${attachment.filename}`} source={{ uri: `data:${attachment.mime};base64,${preview.data.data}` }} style={styles.thumbnailImage} resizeMode="contain" /> :
      <View style={styles.fallback}><Icon name="ImageOff" size={24} color={colors.foregroundMuted} /><Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>Open to retry preview</Text></View>}
    <View style={[styles.expandBadge, { backgroundColor: colors.surface1, borderColor: colors.border }]}><Icon name="Expand" size={14} color={colors.foreground} /></View>
  </Pressable>;
}

export function Attachments({ serverUrl, ticketId, theme, onPreview }: { serverUrl: string; ticketId: number; theme: Theme; onPreview(attachment: Attachment): void }) {
  const list = useRpc(listAttachments), upload = useRpc(uploadAttachment), read = useRpc(readAttachment), remove = useRpc(deleteAttachment);
  const cache = useQueryClient(), colors = theme.colors;
  const { width } = useWindowDimensions();
  const input = useRef<{ click(): void } | null>(null), uploadGuard = useRef(false);
  const [error, setError] = useState("");
  const [uploading, setUploading] = useState(false);
  const [busyId, setBusyId] = useState<number | null>(null);
  const [deletingId, setDeletingId] = useState<number | null>(null);
  const query = useQuery({ queryKey: ["attachments", serverUrl, ticketId], queryFn: () => list({ serverUrl, ticketId }), retry: false, refetchInterval: 5000 });
  const attachments = query.data ?? [], images = attachments.filter(attachment => rasterImage.test(attachment.mime));
  const files = attachments.filter(attachment => !rasterImage.test(attachment.mime));
  const dataKey = (id: number) => ["awf-attachment", serverUrl, ticketId, id];
  const load = (id: number) => cache.fetchQuery({ queryKey: dataKey(id), queryFn: () => read({ serverUrl, ticketId, attachmentId: id }), staleTime: Infinity });

  async function uploadFiles(selected: File[]) {
    if (uploadGuard.current || !selected.length) return;
    uploadGuard.current = true; setUploading(true); setError("");
    try {
      for (const file of selected) {
        if (file.size > 10 * 1024 * 1024) throw new Error(`${file.name} exceeds the 10 MiB limit.`);
        const data = await new Promise<string>((resolve, reject) => {
          const reader = new FileReader();
          reader.onerror = () => reject(new Error(`Could not read ${file.name}.`));
          reader.onload = () => resolve(String(reader.result).split(",", 2)[1]);
          reader.readAsDataURL(file);
        });
        await upload({ serverUrl, ticketId, filename: file.name, mime: file.type || "application/octet-stream", data });
      }
    } catch (error) { setError(message(error)); }
    finally { await query.refetch(); uploadGuard.current = false; setUploading(false); }
  }

  async function download(attachment: Attachment) {
    setBusyId(attachment.id); setError("");
    try {
      const { data } = await load(attachment.id), link = document.createElement("a");
      link.href = `data:application/octet-stream;base64,${data}`;
      link.download = attachment.filename; link.click();
    } catch (error) { setError(message(error)); }
    finally { setBusyId(null); }
  }

  async function deleteFile(attachment: Attachment) {
    setBusyId(attachment.id); setError("");
    try {
      await remove({ serverUrl, ticketId, attachmentId: attachment.id });
      cache.removeQueries({ queryKey: dataKey(attachment.id) });
      setDeletingId(null); await query.refetch();
    } catch (error) { setError(message(error)); }
    finally { setBusyId(null); }
  }

  function openPreview(attachment: Attachment) {
    onPreview(attachment);
  }

  function fileDetails(attachment: Attachment) {
    return <View style={{ flex: 1, minWidth: 0, gap: 4 }}>
      <Text numberOfLines={1} style={{ color: colors.foreground, fontSize: 13, fontWeight: "600" }}>{attachment.filename}</Text>
      <View style={styles.metadata}>
        <Text style={{ color: colors.foregroundMuted, fontSize: 11 }}>{fileSize(attachment.size)}</Text>
        {!!attachment.stage && <View style={[styles.stage, { backgroundColor: colors.surface2 }]}><Text style={{ color: colors.foregroundMuted, fontSize: 10 }}>{attachment.stage}</Text></View>}
        {!!attachment.commit && <Text numberOfLines={1} style={{ color: colors.foregroundMuted, fontSize: 11 }}>{attachment.commit.slice(0, 8)}</Text>}
      </View>
    </View>;
  }

  function fileActions(attachment: Attachment) {
    if (deletingId === attachment.id) return <View style={[styles.confirmation, { borderColor: colors.border, backgroundColor: colors.surface2 }]}>
      <Text style={{ color: colors.foreground, fontSize: 12 }}>Delete this attachment?</Text>
      <View style={styles.row}>
        <Pressable accessibilityRole="button" accessibilityLabel={`Keep ${attachment.filename}`} disabled={busyId !== null} onPress={() => setDeletingId(null)} style={styles.confirmButton}><Text style={{ color: colors.foreground, fontSize: 12 }}>Keep file</Text></Pressable>
        <Pressable accessibilityRole="button" accessibilityLabel={`Confirm delete ${attachment.filename}`} disabled={busyId !== null} onPress={() => void deleteFile(attachment)} style={styles.confirmButton}><Text style={{ color: colors.statusDanger, fontSize: 12, fontWeight: "600" }}>{busyId === attachment.id ? "Deleting…" : "Delete"}</Text></Pressable>
      </View>
    </View>;
    return <View style={styles.row}>
      {Platform.OS === "web" && <Action label={`Download ${attachment.filename}`} icon="Download" disabled={busyId !== null} onPress={() => void download(attachment)} theme={theme} />}
      <Action label={`Delete ${attachment.filename}`} icon="Trash2" disabled={busyId !== null} onPress={() => setDeletingId(attachment.id)} theme={theme} />
    </View>;
  }

  return <View style={[styles.section, { borderColor: colors.border }]}>
    <View style={[styles.row, { justifyContent: "space-between", gap: 12 }]}>
      <View style={styles.row}>
        <Icon name="Paperclip" size={16} color={colors.foregroundMuted} />
        <Text accessibilityRole="header" style={{ color: colors.foreground, fontSize: 14, fontWeight: "600" }}>Attachments</Text>
        {!!attachments.length && <View style={[styles.count, { backgroundColor: colors.surface2 }]}><Text style={{ color: colors.foregroundMuted, fontSize: 11 }}>{attachments.length}</Text></View>}
      </View>
      {Platform.OS === "web" && <><Pressable accessibilityRole="button" accessibilityLabel="Add attachments" disabled={uploading} accessibilityState={{ disabled: uploading, busy: uploading }}
        onPress={() => input.current?.click()} style={({ pressed }) => [styles.uploadButton, { borderColor: colors.border, backgroundColor: colors.surface2, opacity: pressed || uploading ? 0.65 : 1 }]}>
        {uploading ? <ActivityIndicator size="small" color={colors.accent} /> : <Icon name="Plus" size={14} color={colors.foreground} />}
        <Text style={{ color: colors.foreground, fontSize: 12, fontWeight: "600" }}>{uploading ? "Uploading…" : "Add files"}</Text>
      </Pressable>
      <input ref={element => { input.current = element as unknown as { click(): void } | null; }} aria-label="Upload attachment" type="file" multiple style={{ display: "none" }} onChange={event => {
        const element = event.currentTarget as unknown as { files?: ArrayLike<File>; value: string };
        const selected = Array.from(element.files ?? []); element.value = ""; void uploadFiles(selected);
      }} /></>}
    </View>
    {Platform.OS !== "web" && <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>Open the board in a browser to upload or download files.</Text>}
    {(error || query.error) && <Text accessibilityRole="alert" style={{ color: colors.statusDanger, fontSize: 13 }}>{error || message(query.error)}</Text>}
    {query.isPending ? <ActivityIndicator color={colors.foregroundMuted} /> : !attachments.length && !query.error ?
      <View style={[styles.empty, { borderColor: colors.border, backgroundColor: colors.surface0 }]}>
        <Icon name="Files" size={24} color={colors.foregroundMuted} />
        <Text style={{ color: colors.foreground, fontSize: 13 }}>Screenshots, reports, and supporting files</Text>
        <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>Stored with this ticket, not in your repository. Up to 10 MiB per file.</Text>
      </View> : <>
        {!!images.length && <View style={styles.gallery}>{images.map(attachment => <View key={attachment.id} style={[styles.imageCard, { flexBasis: width >= 800 ? "31%" : "47%", borderColor: colors.border, backgroundColor: colors.surface1 }]}>
          <Thumbnail attachment={attachment} serverUrl={serverUrl} ticketId={ticketId} theme={theme} onPress={() => openPreview(attachment)} />
          <View style={styles.cardDetails}>{fileDetails(attachment)}{fileActions(attachment)}</View>
        </View>)}</View>}
        {!!files.length && <View style={[styles.fileList, { borderColor: colors.border }]}>{files.map((attachment, index) => <View key={attachment.id} style={[styles.fileRow, { backgroundColor: colors.surface1, borderTopColor: colors.border, borderTopWidth: index ? 1 : 0 }]}>
          <Pressable accessibilityRole="button" accessibilityLabel={`${canPreview(attachment) ? "Preview" : "Download file"} ${attachment.filename}`} disabled={!canPreview(attachment) && Platform.OS !== "web"} onPress={() => canPreview(attachment) ? openPreview(attachment) : void download(attachment)} style={styles.fileOpen}>
            <View style={[styles.fileIcon, { backgroundColor: colors.surface2 }]}><Icon name="FileText" size={20} color={colors.foregroundMuted} /></View>
            {fileDetails(attachment)}
          </Pressable>
          {fileActions(attachment)}
        </View>)}</View>}
        <Text style={{ color: colors.foregroundMuted, fontSize: 11 }}>Select a screenshot or report to open the full preview.</Text>
      </>}
  </View>;
}

export function AttachmentViewer({ serverUrl, ticketId, theme, attachment, onClose }: {
  serverUrl: string; ticketId: number; theme: Theme; attachment: Attachment; onClose(): void;
}) {
  const read = useRpc(readAttachment), list = useRpc(listAttachments);
  const colors = theme.colors, window = useWindowDimensions();
  const [preview, setPreview] = useState(attachment), [zoomed, setZoomed] = useState(false);
  const [busyId, setBusyId] = useState<number | null>(null), [error, setError] = useState("");
  const query = useQuery({ queryKey: ["attachments", serverUrl, ticketId], queryFn: () => list({ serverUrl, ticketId }), retry: false });
  const previewData = useQuery({ queryKey: ["awf-attachment", serverUrl, ticketId, preview.id], queryFn: () => read({ serverUrl, ticketId, attachmentId: preview.id }), staleTime: Infinity, retry: false });
  const previewable = (query.data ?? [attachment]).filter(canPreview);
  const previewIndex = previewable.findIndex(attachment => attachment.id === preview.id);
  const imageWidth = Math.max(1, window.width - (window.width < 600 ? 24 : 96));
  const imageHeight = Math.max(1, window.height - 180);

  useEffect(() => {
    if (Platform.OS !== "web") return;
    const keydown = (event: PreviewKeyEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault(); event.stopPropagation(); onClose();
    };
    document.addEventListener("keydown", keydown, true);
    return () => document.removeEventListener("keydown", keydown, true);
  }, [onClose]);

  function openPreview(attachment: Attachment) { setZoomed(false); setPreview(attachment); setError(""); }

  async function download(attachment: Attachment) {
    if (!previewData.data) return;
    setBusyId(attachment.id); setError("");
    try {
      const link = document.createElement("a");
      link.href = `data:application/octet-stream;base64,${previewData.data.data}`;
      link.download = attachment.filename; link.click();
    } catch (error) { setError(message(error)); }
    finally { setBusyId(null); }
  }

  return <Modal visible transparent animationType="none" onRequestClose={onClose}>
      <View style={[styles.viewer, { backgroundColor: colors.surface0 }]}>
        <View style={[styles.viewerHeader, { borderColor: colors.border, backgroundColor: colors.surface1 }]}>
          <View style={{ flex: 1, minWidth: 0, gap: 4 }}>
            <Text numberOfLines={1} style={{ color: colors.foreground, fontSize: 15, fontWeight: "600" }}>{preview?.filename}</Text>
            <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>{preview ? `${fileSize(preview.size)}${preview.stage ? ` · ${preview.stage}` : ""} · ${previewIndex + 1} of ${previewable.length}` : ""}</Text>
          </View>
          {preview && Platform.OS === "web" && <Action label={`Download preview ${preview.filename}`} icon="Download" theme={theme} disabled={busyId !== null} onPress={() => void download(preview)} />}
          <Action label="Close attachment preview" icon="X" theme={theme} onPress={onClose} />
        </View>
        {!!error && <Text accessibilityRole="alert" style={{ color: colors.statusDanger, padding: 12 }}>{error}</Text>}
        <View style={styles.viewerBody}>
          {previewData.isPending ? <ActivityIndicator color={colors.accent} /> : previewData.error ? <View style={styles.fallback}><Text accessibilityRole="alert" style={{ color: colors.statusDanger }}>{message(previewData.error)}</Text><Pressable accessibilityRole="button" onPress={() => void previewData.refetch()}><Text style={{ color: colors.accent }}>Retry preview</Text></Pressable></View> : preview && previewData.data && (
            rasterImage.test(preview.mime) ? <ScrollView style={{ flex: 1, width: "100%" }} contentContainerStyle={{ flexGrow: 1, justifyContent: zoomed ? "flex-start" : "center" }}>
              <ScrollView horizontal contentContainerStyle={{ flexGrow: 1, alignItems: zoomed ? "flex-start" : "center", justifyContent: zoomed ? "flex-start" : "center" }}>
                <Image key={preview.id} accessibilityLabel={`Preview of ${preview.filename}`} source={{ uri: `data:${preview.mime};base64,${previewData.data.data}` }}
                  style={{ width: imageWidth * (zoomed ? 2 : 1), height: imageHeight * (zoomed ? 2 : 1) }} resizeMode="contain" />
              </ScrollView>
            </ScrollView> : <ScrollView style={{ flex: 1, width: "100%" }} contentContainerStyle={{ padding: window.width < 600 ? 20 : 48, alignItems: "center" }}>
              <View style={[styles.report, { backgroundColor: colors.surface1, borderColor: colors.border }]}>
                <Markdown>{new TextDecoder().decode(Uint8Array.from(atob(previewData.data.data), character => character.charCodeAt(0))).replaceAll("<", "&lt;").replaceAll(">", "&gt;")}</Markdown>
              </View>
            </ScrollView>
          )}
        </View>
        <View style={[styles.viewerFooter, { borderColor: colors.border, backgroundColor: colors.surface1 }]}>
          <View style={styles.row}>
            <Action label="Previous attachment" icon="ChevronLeft" disabled={previewIndex <= 0} theme={theme} onPress={() => openPreview(previewable[previewIndex - 1])} />
            <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>{previewIndex + 1} / {previewable.length}</Text>
            <Action label="Next attachment" icon="ChevronRight" disabled={previewIndex >= previewable.length - 1} theme={theme} onPress={() => openPreview(previewable[previewIndex + 1])} />
          </View>
          {preview && rasterImage.test(preview.mime) && <Pressable accessibilityRole="button" accessibilityLabel={zoomed ? "Fit image to window" : "Zoom in on image"} onPress={() => setZoomed(!zoomed)} style={[styles.uploadButton, { borderColor: colors.border }]}>
            <Icon name={zoomed ? "Minimize" : "ZoomIn"} size={14} color={colors.foreground} />
            <Text style={{ color: colors.foreground, fontSize: 12 }}>{zoomed ? "Fit to window" : "Zoom in"}</Text>
          </Pressable>}
        </View>
      </View>
    </Modal>;
}

const styles = StyleSheet.create({
  section: { gap: 14, borderTopWidth: 1, paddingTop: 20 },
  row: { flexDirection: "row", alignItems: "center", gap: 6 },
  count: { minWidth: 22, height: 22, borderRadius: 6, alignItems: "center", justifyContent: "center" },
  uploadButton: { flexDirection: "row", alignItems: "center", justifyContent: "center", gap: 6, minHeight: 34, paddingHorizontal: 10, borderWidth: 1, borderRadius: 7 },
  iconButton: { width: 32, height: 34, borderRadius: 6, alignItems: "center", justifyContent: "center" },
  empty: { borderWidth: 1, borderStyle: "dashed", borderRadius: 10, padding: 22, gap: 10, alignItems: "center" },
  gallery: { flexDirection: "row", flexWrap: "wrap", gap: 12 },
  imageCard: { flexBasis: "47%", flexGrow: 0, minWidth: 140, borderWidth: 1, borderRadius: 9, overflow: "hidden" },
  thumbnail: { height: 136, padding: 10, alignItems: "center", justifyContent: "center" },
  thumbnailImage: { width: "100%", height: "100%" },
  fallback: { alignItems: "center", justifyContent: "center", gap: 12, padding: 20 },
  expandBadge: { position: "absolute", right: 8, bottom: 8, borderWidth: 1, borderRadius: 5, padding: 5 },
  cardDetails: { padding: 10, gap: 6 },
  metadata: { flexDirection: "row", flexWrap: "wrap", alignItems: "center", gap: 6 },
  stage: { paddingHorizontal: 5, paddingVertical: 2, borderRadius: 4 },
  fileList: { borderWidth: 1, borderRadius: 9, overflow: "hidden" },
  fileRow: { flexDirection: "row", flexWrap: "wrap", alignItems: "center", padding: 10, gap: 6 },
  fileOpen: { flexDirection: "row", alignItems: "center", gap: 10, flex: 1, minWidth: 140 },
  fileIcon: { width: 36, height: 40, borderRadius: 6, alignItems: "center", justifyContent: "center" },
  confirmation: { width: "100%", borderWidth: 1, borderRadius: 6, padding: 8, gap: 4 },
  confirmButton: { paddingHorizontal: 8, paddingVertical: 7 },
  viewer: { flex: 1 },
  viewerHeader: { flexDirection: "row", alignItems: "center", gap: 8, paddingHorizontal: 20, paddingVertical: 16, borderBottomWidth: 1 },
  viewerBody: { flex: 1, minHeight: 0, alignItems: "center", justifyContent: "center" },
  viewerFooter: { flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 12, paddingHorizontal: 20, paddingVertical: 12, borderTopWidth: 1 },
  report: { width: "100%", maxWidth: 840, padding: 24, borderWidth: 1, borderRadius: 10 },
});
