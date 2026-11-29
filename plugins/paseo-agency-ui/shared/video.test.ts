import { test } from "node:test";
import assert from "node:assert/strict";
import { companionName, isPlayableVideo, normalizeDuration, type DurationElement } from "./video.ts";

// A fake element whose duration is Infinity until it has been seeked past the end.
function fake(duration: number, fireSeeked = true) {
  const log: number[] = [];
  let seeked: (() => void) | undefined;
  let time = 0, known = Number.isFinite(duration);
  const element: DurationElement = {
    get duration() { return known ? (Number.isFinite(duration) ? duration : 7.5) : Infinity; },
    get currentTime() { return time; },
    set currentTime(value: number) {
      log.push(value); time = value;
      if (value >= 1e9) { known = true; time = element.duration; if (fireSeeked) queueMicrotask(() => seeked?.()); }
    },
    addEventListener(_type, listener) { seeked = listener; },
    removeEventListener() { seeked = undefined; },
  };
  return { element, log };
}

test("a finite duration is left alone", async () => {
  const { element, log } = fake(20.6);
  assert.equal(await normalizeDuration(element), 20.6);
  assert.deepEqual(log, []);
});

test("an unknown duration is found by seeking past the end, then back to 0", async () => {
  const { element, log } = fake(Infinity);
  assert.equal(await normalizeDuration(element), 7.5);
  assert.deepEqual(log, [1e9, 0]);
});

test("without a seeked event it resolves after the timeout", async () => {
  const { element, log } = fake(Infinity, false);
  const started = Date.now();
  const duration = await normalizeDuration(element, 30);
  assert.ok(Date.now() - started >= 25);
  assert.equal(duration, 7.5);
  assert.deepEqual(log, [1e9, 0]);
});

test("playable types and companion names", () => {
  assert.ok(isPlayableVideo("video/webm") && isPlayableVideo("Video/MP4; codecs=avc1"));
  assert.ok(!isPlayableVideo("video/quicktime") && !isPlayableVideo("image/png"));
  assert.equal(companionName("qa-flow.webm"), "qa-flow.md");
  assert.equal(companionName("a.b.mp4"), "a.b.md");
  assert.equal(companionName("noext"), "noext.md");
});
