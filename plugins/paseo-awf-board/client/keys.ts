import { useEffect, useRef } from "react";
import { Platform } from "react-native";

type KeyEvent = { key: string; altKey: boolean; ctrlKey: boolean; metaKey: boolean; preventDefault(): void; stopImmediatePropagation(): void };
type KeyTarget = {
  addEventListener(type: "keydown" | "keyup", listener: (event: KeyEvent) => void, capture: boolean): void;
  removeEventListener(type: "keydown" | "keyup", listener: (event: KeyEvent) => void, capture: boolean): void;
};
declare const window: KeyTarget | undefined;

/**
 * Handles keys for the topmost board overlay on web. The listener runs in the
 * window capture phase, ahead of Paseo and React Native Web, and a handled key
 * (and its key-up) is not delivered to anything else, so Escape closes only the
 * overlay that handled it. Return true from the handler when the key was used.
 */
export function useOverlayKeys(handler: (key: string) => boolean, enabled = true) {
  const latest = useRef(handler);
  latest.current = handler;
  useEffect(() => {
    if (!enabled || Platform.OS !== "web" || typeof window === "undefined") return;
    const target = window;
    const swallowed = new Set<string>();
    const keyup = (event: KeyEvent) => {
      if (!swallowed.delete(event.key)) return;
      event.preventDefault(); event.stopImmediatePropagation();
    };
    const keydown = (event: KeyEvent) => {
      if (event.altKey || event.ctrlKey || event.metaKey || !latest.current(event.key)) return;
      event.preventDefault(); event.stopImmediatePropagation();
      swallowed.add(event.key);
    };
    target.addEventListener("keydown", keydown, true);
    target.addEventListener("keyup", keyup, true);
    return () => {
      target.removeEventListener("keydown", keydown, true);
      // The overlay may close on key-down; keep swallowing that key's key-up briefly.
      setTimeout(() => target.removeEventListener("keyup", keyup, true), 500);
    };
  }, [enabled]);
}
