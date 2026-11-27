import { Platform } from "react-native";

type BrowserWindow = {
  location: { href: string };
  history: { state: unknown; replaceState(state: unknown, unused: string, url: string): void };
};
declare const window: BrowserWindow | undefined;

const PREFIX = "param.";

/**
 * Mirrors the board selection into the screen URL (…/surface/board?param.project=<name>),
 * the format Paseo uses for screen params, so links and reloads reopen the same project.
 *
 * Paseo's openScreen pushes a new screen and keeps the previous one mounted, so the
 * board replaces the current history entry instead of navigating.
 */
export function replaceScreenParams(params: Record<string, string>) {
  if (Platform.OS !== "web" || typeof window === "undefined") return;
  const url = new URL(window.location.href);
  if (!url.pathname.endsWith("/plugin/agency-ui/surface/board")) return;
  for (const key of [...url.searchParams.keys()]) if (key.startsWith(PREFIX)) url.searchParams.delete(key);
  for (const [key, value] of Object.entries(params)) url.searchParams.set(PREFIX + key, value);
  if (url.href !== window.location.href) window.history.replaceState(window.history.state, "", url.pathname + url.search + url.hash);
}

/** The current board screen URL, for sharing; null outside the web board screen. */
export function currentScreenLink() {
  if (Platform.OS !== "web" || typeof window === "undefined") return null;
  return new URL(window.location.href).pathname.endsWith("/plugin/agency-ui/surface/board") ? window.location.href : null;
}
