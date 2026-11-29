declare const document: {
  createElement(tag: string): { href: string; download: string; click(): void };
  activeElement: { tagName: string } | null;
};
import { useOverlayKeys } from "./keys";
import { SafeArea } from "./ui";
import type { PluginSurfaceProps } from "@getpaseo/plugin/client";
import { useRpc } from "@getpaseo/plugin/client";
import { Icon, Markdown, ScrollView } from "@getpaseo/plugin/client/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { createElement, useEffect, useRef, useState } from "react";
import { ActivityIndicator, Image, Modal, Platform, Pressable, StyleSheet, Text, View, useWindowDimensions } from "react-native";
import { attachmentChunkSize, listAttachments, readAttachment, readAttachmentRange, deleteAttachment } from "../shared/board";
import { companionName, isPlayableVideo, normalizeDuration, type DurationElement } from "../shared/video";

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

const isVideo = (attachment: Attachment) => isPlayableVideo(attachment.mime);
// Paseo's phone app has no DOM and gives plugins no video module.
const nativeApp = Platform.OS !== "web";
const nativeVideoNotice = "Play this video in the Paseo desktop app or a browser.";

function canPreview(attachment: Attachment) {
  return isVideo(attachment) || rasterImage.test(attachment.mime) || /^text\/(markdown|plain)$/.test(attachment.mime) || /\.md$/i.test(attachment.filename);
}

function Action({ label, icon, onPress, theme, disabled = false }: {
  label: string; icon: string; onPress(): void; theme: Theme; disabled?: boolean;
}) {
  return <Pressable accessibilityRole="button" accessibilityLabel={label} disabled={disabled} accessibilityState={{ disabled }}
    onPress={onPress} style={({ pressed }) => [styles.iconButton, { backgroundColor: pressed ? theme.colors.surface2 : "transparent", opacity: disabled ? 0.4 : 1 }]}>
    <Icon name={icon} size={16} color={theme.colors.foregroundMuted} />
  </Pressable>;
}

type RangeReader = (input: { serverUrl: string; ticketId: number; attachmentId: number; size: number; offset: number; length: number }) => Promise<{ data: string }>;

function decodeBase64(data: string) {
  return Uint8Array.from(atob(data), character => character.charCodeAt(0));
}

/** Reads a whole attachment in 1 MiB ranges into one Blob, never into a single string. */
async function loadVideoBlob(readRange: RangeReader, serverUrl: string, ticketId: number, attachment: Attachment, onProgress: (fraction: number) => void, cancelled: () => boolean) {
  const parts: Uint8Array[] = [];
  for (let offset = 0; offset < attachment.size; offset += attachmentChunkSize) {
    const { data } = await readRange({ serverUrl, ticketId, attachmentId: attachment.id, size: attachment.size, offset, length: Math.min(attachmentChunkSize, attachment.size - offset) });
    if (cancelled()) throw new Error("Cancelled");
    parts.push(decodeBase64(data));
    onProgress(Math.min(1, (offset + attachmentChunkSize) / attachment.size));
  }
  // The DOM Blob accepts typed arrays; the Node typings in this project do not say so.
  return new Blob(parts as unknown as Blob[], { type: attachment.mime.split(";")[0] } as never);
}

function saveBlob(url: string, filename: string) {
  const link = document.createElement("a");
  link.href = url; link.download = filename; link.click();
}

/**
 * Plays a video attachment. The bytes come through the plugin server in 1 MiB
 * ranges (the browser cannot reach Agency with the admin token), are joined into a
 * Blob, and play from a blob: URL in a plain DOM <video>, which React renders
 * through react-native-web's react-dom. The whole file is in memory, so seeking
 * needs nothing from the server. The object URL is revoked on unmount.
 */
function VideoPlayer({ attachment, serverUrl, ticketId, theme, onUrl }: {
  attachment: Attachment; serverUrl: string; ticketId: number; theme: Theme; onUrl(url: string | null): void;
}) {
  const readRange = useRpc(readAttachmentRange), colors = theme.colors, window = useWindowDimensions();
  const [url, setUrl] = useState<string | null>(null), [progress, setProgress] = useState(0), [ready, setReady] = useState(false);
  const [failure, setFailure] = useState(""), [unplayable, setUnplayable] = useState(false), [attempt, setAttempt] = useState(0);
  const element = useRef<DurationElement | null>(null);
  const report = useRef(onUrl);
  report.current = onUrl;

  useEffect(() => {
    let stopped = false, objectUrl: string | null = null;
    setUrl(null); setProgress(0); setReady(false); setFailure(""); setUnplayable(false); report.current(null);
    loadVideoBlob(readRange, serverUrl, ticketId, attachment, setProgress, () => stopped).then(blob => {
      if (stopped) return;
      objectUrl = URL.createObjectURL(blob);
      setUrl(objectUrl); report.current(objectUrl);
    }, error => { if (!stopped) setFailure(message(error)); });
    return () => { stopped = true; if (objectUrl) URL.revokeObjectURL(objectUrl); report.current(null); };
    // The range reader is a new function on every render; its identity does not matter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serverUrl, ticketId, attachment.id, attachment.size, attachment.mime, attempt]);

  if (failure) return <View style={styles.fallback}>
    <Text accessibilityRole="alert" style={{ color: colors.statusDanger }}>{failure}</Text>
    <Pressable accessibilityRole="button" onPress={() => setAttempt(attempt + 1)}><Text style={{ color: colors.accent }}>Retry preview</Text></Pressable>
  </View>;
  if (unplayable) return <View style={styles.fallback}>
    <Icon name="Video" size={24} color={colors.foregroundMuted} />
    <Text accessibilityRole="alert" style={{ color: colors.foreground }}>This browser can&apos;t play this video.</Text>
    <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>Use the download action to open it in another player.</Text>
  </View>;
  const maxHeight = Math.max(120, window.height * 0.6);
  return <View style={styles.playerBox}>
    {!ready && <View style={styles.fallback}><ActivityIndicator color={colors.accent} />
      <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>{url ? "Preparing video…" : `Loading video ${Math.round(progress * 100)}%`}</Text></View>}
    {url && createElement("video", {
      ref: (node: DurationElement | null) => { element.current = node; },
      src: url, controls: true, playsInline: true, preload: "metadata", "aria-label": `Video ${attachment.filename}`,
      onLoadedMetadata: () => { if (element.current) void normalizeDuration(element.current).then(() => setReady(true)); },
      onError: () => setUnplayable(true),
      style: { maxWidth: "100%", maxHeight, display: ready ? "block" : "none", backgroundColor: "#000" },
    })}
  </View>;
}

function Thumbnail({ attachment, serverUrl, ticketId, theme, onPress }: {
  attachment: Attachment; serverUrl: string; ticketId: number; theme: Theme; onPress(): void;
}) {
  const read = useRpc(readAttachment), colors = theme.colors;
  const preview = useQuery({ queryKey: ["agency-attachment", serverUrl, ticketId, attachment.id],
    queryFn: () => read({ serverUrl, ticketId, attachmentId: attachment.id }), staleTime: Infinity, retry: false });
  return <Pressable accessibilityRole="button" accessibilityLabel={`Preview ${attachment.filename}`} onPress={onPress}
    style={({ pressed }) => [styles.thumbnail, { backgroundColor: colors.surface0, opacity: pressed ? 0.75 : 1 }]}>
    {preview.isPending ? <ActivityIndicator color={colors.foregroundMuted} /> : preview.data ?
      <Image accessibilityLabel={`Thumbnail of ${attachment.filename}`} source={{ uri: `data:${attachment.mime};base64,${preview.data.data}` }} style={styles.thumbnailImage} resizeMode="contain" /> :
      <View style={styles.fallback}><Icon name="ImageOff" size={24} color={colors.foregroundMuted} /><Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>Open to retry preview</Text></View>}
    <View style={[styles.expandBadge, { backgroundColor: colors.surface1, borderColor: colors.border }]}><Icon name="Expand" size={14} color={colors.foreground} /></View>
  </Pressable>;
}

/**
 * Ticket attachments. Agents add files through the Agency CLI; the board lists,
 * previews, downloads and deletes them. Embedded lists (one per stage in the
 * ticket details) show only the files matching filter, without their own
 * heading or empty state.
 */
export function Attachments({ serverUrl, ticketId, theme, onPreview, filter, embedded = false }: {
  serverUrl: string; ticketId: number; theme: Theme; onPreview(attachment: Attachment): void;
  filter?(attachment: Attachment): boolean; embedded?: boolean;
}) {
  const list = useRpc(listAttachments), read = useRpc(readAttachment), readRange = useRpc(readAttachmentRange), remove = useRpc(deleteAttachment);
  const cache = useQueryClient(), colors = theme.colors;
  const { width } = useWindowDimensions();
  const [error, setError] = useState("");
  const [busyId, setBusyId] = useState<number | null>(null);
  const [deletingId, setDeletingId] = useState<number | null>(null);
  const query = useQuery({ queryKey: ["attachments", serverUrl, ticketId], queryFn: () => list({ serverUrl, ticketId }), retry: false, refetchInterval: 5000 });
  const attachments = (query.data ?? []).filter(attachment => !filter || filter(attachment)), images = attachments.filter(attachment => rasterImage.test(attachment.mime));
  const files = attachments.filter(attachment => !rasterImage.test(attachment.mime));
  const dataKey = (id: number) => ["agency-attachment", serverUrl, ticketId, id];
  const load = (id: number) => cache.fetchQuery({ queryKey: dataKey(id), queryFn: () => read({ serverUrl, ticketId, attachmentId: id }), staleTime: Infinity });

  async function download(attachment: Attachment) {
    setBusyId(attachment.id); setError("");
    try {
      if (isVideo(attachment)) {
        // One message of up to 14 MB is too much; read the ranges into a Blob.
        const url = URL.createObjectURL(await loadVideoBlob(readRange, serverUrl, ticketId, attachment, () => undefined, () => false));
        try { saveBlob(url, attachment.filename); } finally { setTimeout(() => URL.revokeObjectURL(url), 60_000); }
      } else {
        const { data } = await load(attachment.id);
        saveBlob(`data:application/octet-stream;base64,${data}`, attachment.filename);
      }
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
        {nativeApp && isVideo(attachment) && <Text style={{ color: colors.foregroundMuted, fontSize: 11 }}>{nativeVideoNotice}</Text>}
        {!!attachment.stage && !embedded && <View style={[styles.stage, { backgroundColor: colors.surface2 }]}><Text style={{ color: colors.foregroundMuted, fontSize: 10 }}>{attachment.stage}</Text></View>}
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

  if (embedded && !attachments.length && !error && !query.error) return null;
  return <View style={embedded ? styles.embedded : [styles.section, { borderColor: colors.border }]}>
    {embedded ? null : <View style={[styles.row, { justifyContent: "space-between", gap: 12 }]}>
      <View style={styles.row}>
        <Icon name="Paperclip" size={16} color={colors.foregroundMuted} />
        <Text accessibilityRole="header" style={{ color: colors.foreground, fontSize: 14, fontWeight: "600" }}>Attachments</Text>
        {!!attachments.length && <View style={[styles.count, { backgroundColor: colors.surface2 }]}><Text style={{ color: colors.foregroundMuted, fontSize: 11 }}>{attachments.length}</Text></View>}
      </View>
    </View>}
    {Platform.OS !== "web" && !embedded && <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>Open the board in a browser to download files.</Text>}
    {(error || query.error) && <Text accessibilityRole="alert" style={{ color: colors.statusDanger, fontSize: 13 }}>{error || message(query.error)}</Text>}
    {query.isPending ? <ActivityIndicator color={colors.foregroundMuted} /> : !attachments.length && !query.error ? embedded ? null :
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
            <View style={[styles.fileIcon, { backgroundColor: colors.surface2 }]}><Icon name={isVideo(attachment) ? "Video" : "FileText"} size={20} color={colors.foregroundMuted} /></View>
            {fileDetails(attachment)}
          </Pressable>
          {fileActions(attachment)}
        </View>)}</View>}
      </>}
  </View>;
}

export function AttachmentViewer({ serverUrl, ticketId, theme, attachment, onClose }: {
  serverUrl: string; ticketId: number; theme: Theme; attachment: Attachment; onClose(): void;
}) {
  const read = useRpc(readAttachment), list = useRpc(listAttachments);
  const colors = theme.colors, window = useWindowDimensions();
  const [preview, setPreview] = useState(attachment), [zoomed, setZoomed] = useState(false);
  const [videoUrl, setVideoUrl] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<number | null>(null), [error, setError] = useState("");
  const query = useQuery({ queryKey: ["attachments", serverUrl, ticketId], queryFn: () => list({ serverUrl, ticketId }), retry: false });
  // A video is read in ranges by its player, not here.
  const previewData = useQuery({ queryKey: ["agency-attachment", serverUrl, ticketId, preview.id], queryFn: () => read({ serverUrl, ticketId, attachmentId: preview.id }), staleTime: Infinity, retry: false, enabled: !isVideo(preview) });
  const previewable = (query.data ?? [attachment]).filter(canPreview);
  // How-to-test steps: the Markdown file of the same stage with the video's base name.
  const steps = isVideo(preview) ? (query.data ?? []).find(a => a.id !== preview.id && a.filename === companionName(preview.filename) && (a.stage ?? "") === (preview.stage ?? "") && /^text\/(markdown|plain)$|\.md$/i.test(a.mime + a.filename)) : undefined;
  const stepsData = useQuery({ queryKey: ["agency-attachment", serverUrl, ticketId, steps?.id], queryFn: () => read({ serverUrl, ticketId, attachmentId: steps!.id }), staleTime: Infinity, retry: false, enabled: !!steps });
  const previewIndex = previewable.findIndex(attachment => attachment.id === preview.id);
  const imageWidth = Math.max(1, window.width - (window.width < 600 ? 24 : 96));
  const imageHeight = Math.max(1, window.height - 180);

  // Escape closes only the preview; the arrow keys move between attachments.
  useOverlayKeys(key => {
    // The focused player uses the arrow keys to seek.
    if ((key === "ArrowLeft" || key === "ArrowRight") && document.activeElement?.tagName === "VIDEO") return false;
    if (key === "Escape") { onClose(); return true; }
    if (key === "ArrowLeft" && previewIndex > 0) { openPreview(previewable[previewIndex - 1]); return true; }
    if (key === "ArrowRight" && previewIndex >= 0 && previewIndex < previewable.length - 1) { openPreview(previewable[previewIndex + 1]); return true; }
    return key === "ArrowLeft" || key === "ArrowRight";
  });

  function openPreview(attachment: Attachment) { setZoomed(false); setPreview(attachment); setError(""); }

  async function download(attachment: Attachment) {
    if (isVideo(attachment) ? !videoUrl : !previewData.data) return;
    setBusyId(attachment.id); setError("");
    try {
      saveBlob(isVideo(attachment) ? videoUrl! : `data:application/octet-stream;base64,${previewData.data!.data}`, attachment.filename);
    } catch (error) { setError(message(error)); }
    finally { setBusyId(null); }
  }

  return <Modal visible transparent animationType="none" onRequestClose={onClose}>
      <SafeArea style={[styles.viewer, { backgroundColor: colors.surface0 }]}>
        <View style={[styles.viewerHeader, { borderColor: colors.border, backgroundColor: colors.surface1 }]}>
          <View style={{ flex: 1, minWidth: 0, gap: 4 }}>
            <Text numberOfLines={1} style={{ color: colors.foreground, fontSize: 15, fontWeight: "600" }}>{preview?.filename}</Text>
            <Text style={{ color: colors.foregroundMuted, fontSize: 12 }}>{preview ? `${fileSize(preview.size)}${preview.stage ? ` · ${preview.stage}` : ""} · ${previewIndex + 1} of ${previewable.length}` : ""}</Text>
          </View>
          {preview && Platform.OS === "web" && (!isVideo(preview) || videoUrl) && <Action label={`Download preview ${preview.filename}`} icon="Download" theme={theme} disabled={busyId !== null} onPress={() => void download(preview)} />}
          <Action label="Close attachment preview" icon="X" theme={theme} onPress={onClose} />
        </View>
        {!!error && <Text accessibilityRole="alert" style={{ color: colors.statusDanger, padding: 12 }}>{error}</Text>}
        <View style={styles.viewerBody}>
          {isVideo(preview) ? nativeApp ? <View style={styles.fallback}><Icon name="Video" size={24} color={colors.foregroundMuted} /><Text style={{ color: colors.foreground }}>{nativeVideoNotice}</Text></View> :
            <ScrollView style={{ flex: 1, width: "100%" }} contentContainerStyle={{ padding: window.width < 600 ? 12 : 24, alignItems: "center", gap: 16 }}>
              <VideoPlayer key={preview.id} attachment={preview} serverUrl={serverUrl} ticketId={ticketId} theme={theme} onUrl={setVideoUrl} />
              {!!steps && <View style={[styles.report, { backgroundColor: colors.surface1, borderColor: colors.border }]}>
                <Text accessibilityRole="header" style={{ color: colors.foreground, fontSize: 14, fontWeight: "600", marginBottom: 8 }}>How to test</Text>
                {stepsData.data ? <Markdown>{new TextDecoder().decode(decodeBase64(stepsData.data.data)).replaceAll("<", "&lt;").replaceAll(">", "&gt;")}</Markdown> : <ActivityIndicator color={colors.foregroundMuted} />}
              </View>}
            </ScrollView> : previewData.isPending ? <ActivityIndicator color={colors.accent} /> : previewData.error ? <View style={styles.fallback}><Text accessibilityRole="alert" style={{ color: colors.statusDanger }}>{message(previewData.error)}</Text><Pressable accessibilityRole="button" onPress={() => void previewData.refetch()}><Text style={{ color: colors.accent }}>Retry preview</Text></Pressable></View> : preview && previewData.data && (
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
          {preview && rasterImage.test(preview.mime) && <Pressable accessibilityRole="button" accessibilityLabel={zoomed ? "Fit image to window" : "Zoom in on image"} onPress={() => setZoomed(!zoomed)} style={[styles.toolButton, { borderColor: colors.border }]}>
            <Icon name={zoomed ? "Minimize" : "ZoomIn"} size={14} color={colors.foreground} />
            <Text style={{ color: colors.foreground, fontSize: 12 }}>{zoomed ? "Fit to window" : "Zoom in"}</Text>
          </Pressable>}
        </View>
      </SafeArea>
    </Modal>;
}

const styles = StyleSheet.create({
  section: { gap: 14, borderTopWidth: 1, paddingTop: 20 },
  embedded: { gap: 12 },
  row: { flexDirection: "row", alignItems: "center", gap: 6 },
  count: { minWidth: 22, height: 22, borderRadius: 6, alignItems: "center", justifyContent: "center" },
  toolButton: { flexDirection: "row", alignItems: "center", justifyContent: "center", gap: 6, minHeight: 34, paddingHorizontal: 10, borderWidth: 1, borderRadius: 7 },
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
  playerBox: { width: "100%", alignItems: "center", justifyContent: "center", minHeight: 120 },
  viewerHeader: { flexDirection: "row", alignItems: "center", gap: 8, paddingHorizontal: 20, paddingVertical: 16, borderBottomWidth: 1 },
  viewerBody: { flex: 1, minHeight: 0, alignItems: "center", justifyContent: "center" },
  viewerFooter: { flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 12, paddingHorizontal: 20, paddingVertical: 12, borderTopWidth: 1 },
  report: { width: "100%", maxWidth: 840, padding: 24, borderWidth: 1, borderRadius: 10 },
});
