/** The part of an HTMLVideoElement that normalizeDuration uses. */
export interface DurationElement {
  duration: number;
  currentTime: number;
  addEventListener(type: "seeked", listener: () => void, options?: { once?: boolean }): void;
  removeEventListener(type: "seeked", listener: () => void): void;
}

/**
 * Some webm files (for example from MediaRecorder) have no duration in their
 * header, and some browsers report Infinity until playback has been seeked to the
 * end. Seeking far past the end makes the browser work the length out. The
 * element is put back at 0 afterwards. A finite duration is left alone. If the
 * browser never fires `seeked`, this resolves after timeoutMs with whatever the
 * element reports, so the player is shown anyway.
 */
export function normalizeDuration(video: DurationElement, timeoutMs = 5000): Promise<number> {
  if (Number.isFinite(video.duration)) return Promise.resolve(video.duration);
  return new Promise(resolve => {
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      video.removeEventListener("seeked", onSeeked);
      try { video.currentTime = 0; } catch { /* the element may be gone */ }
      resolve(video.duration);
    };
    const onSeeked = () => finish();
    const timer = setTimeout(finish, timeoutMs);
    video.addEventListener("seeked", onSeeked, { once: true });
    video.currentTime = 1e9;
  });
}

/** Whether a stored attachment type is one the viewer plays inline. */
export function isPlayableVideo(mime: string): boolean {
  const type = mime.split(";")[0]?.trim().toLowerCase();
  return type === "video/webm" || type === "video/mp4";
}

/** The Markdown attachment that holds how-to-test steps for a video: same stage and base name. */
export function companionName(videoName: string): string {
  const dot = videoName.lastIndexOf(".");
  return `${dot > 0 ? videoName.slice(0, dot) : videoName}.md`;
}
