import assert from "node:assert/strict";
import { test } from "node:test";
import {
  attemptIdOf, autoExpanded, barGeometry, buildTree, checkTarget, countSpans, formatDuration, isExpanded, keepErrors, keyDetail, mergeSpans, missingParentTraces,
  parseMicros, pollStep, pullRequestTarget, pullRequestUrl, refreshSince, reviewTarget, spanMicros, visibleRows, ancestorKeys, spanKey, type TraceNode, type TraceSpan,
} from "./trace.ts";

const T = "a".repeat(32);
let counter = 0;
function span(over: Partial<TraceSpan> & { start?: number; end?: number | null; attrs?: Record<string, string | number> } = {}): TraceSpan {
  const { start = 0, end = start + 1000, attrs = {}, ...rest } = over;
  const iso = (ms: number) => new Date(Date.UTC(2026, 10, 13, 12, 0, 0) + ms).toISOString();
  const id = (++counter).toString(16).padStart(16, "0");
  return {
    trace_id: T, span_id: id, name: "x", kind: "internal", start_time: iso(start), ...(end === null ? {} : { end_time: iso(end) }), status: "ok",
    attributes: Object.entries(attrs).map(([key, value]) => ({ key, type: typeof value === "number" ? "int" : "string", value })), ...rest,
  };
}
const poll = (start: number, attrs: Record<string, string | number> = {}, over: Partial<TraceSpan> = {}) =>
  span({ name: "pull_request.poll", start, end: start + 10, trace_id: (start + 1).toString(16).padStart(32, "0"), attrs: { "agency.pull_request.repository": "acme/r", "agency.pull_request.number": 7, "agency.pull_request.outcome": "unchanged", ...attrs }, ...over });
const rows = (spans: TraceSpan[], over: Partial<Parameters<typeof visibleRows>[1]> = {}) =>
  visibleRows(buildTree(spans), { isExpanded: () => true, foldShown: new Map(), fold: true, ...over });

test("parses RFC 3339 with nanoseconds, zones and short fractions to epoch microseconds", () => {
  const base = Date.UTC(2026, 10, 13, 21, 6, 56) * 1000;
  assert.equal(parseMicros("2026-11-13T21:06:56.045123456Z"), base + 45123);
  assert.equal(parseMicros("2026-11-13T21:06:56Z"), base);
  assert.equal(parseMicros("2026-11-13T21:06:56.5Z"), base + 500000);
  assert.equal(parseMicros("2026-11-13T22:06:56.000001+01:00"), base + 1);
  assert.equal(parseMicros("2026-11-13T21:06:56.000850Z") - parseMicros("2026-11-13T21:06:56.000000Z"), 850);
  assert.ok(Number.isNaN(parseMicros("nope")));
});

test("merging dedupes by trace and span, keeps ended spans, and sorts by start", () => {
  const a = span({ start: 100, end: null }), b = span({ start: 0 });
  const same = { ...b, trace_id: "b".repeat(32) };
  const ended = { ...a, end_time: new Date(Date.UTC(2026, 10, 13, 12, 0, 1)).toISOString() };
  const merged = mergeSpans([a, b], [b, same]);
  assert.deepEqual(merged.map(spanKey), [spanKey(b), spanKey(same), spanKey(a)].sort((x, y) => merged.findIndex(s => spanKey(s) === x) - merged.findIndex(s => spanKey(s) === y)));
  assert.equal(merged.length, 3);
  assert.equal(mergeSpans([a], [ended])[0].end_time, ended.end_time);
  assert.equal(mergeSpans([ended], [a])[0].end_time, ended.end_time);
  const newer = { ...a, status_message: "newer" };
  assert.equal(mergeSpans([a], [newer])[0].status_message, "newer");
  assert.deepEqual(mergeSpans([a, b], []).map(s => s.start_time), [b.start_time, a.start_time]);
});

test("the tree nests children, treats other traces as no parent, and roots orphans", () => {
  const root = span({ start: 0, end: 100 });
  const late = span({ start: 20, parent_span_id: root.span_id });
  const early = span({ start: 10, parent_span_id: root.span_id });
  const foreign = span({ start: 30, parent_span_id: root.span_id, trace_id: "b".repeat(32) });
  const orphan = span({ start: 40, parent_span_id: "f".repeat(16) });
  const self = span({ start: 50 }); self.parent_span_id = self.span_id;
  const roots = buildTree([late, root, early, foreign, orphan, self]);
  assert.deepEqual(roots.map(r => r.key), [root, foreign, orphan, self].map(spanKey));
  assert.deepEqual(roots[0].children.map(c => c.key), [early, late].map(spanKey));
  assert.deepEqual(roots.map(r => r.orphan), [false, true, true, false]);
});

test("folds runs of unchanged ok childless root polls and splits them correctly", () => {
  const run = [poll(0), poll(1000), poll(2000)];
  let r = rows(run);
  assert.equal(r.filter(x => x.kind === "span").length, 0);
  const fold = r.find(x => x.kind === "fold");
  assert.ok(fold && fold.kind === "fold");
  assert.equal(fold.count, 3);
  assert.equal(fold.first.key, spanKey(run[0]));
  assert.equal(fold.last.key, spanKey(run[2]));
  // A single poll is not folded.
  assert.equal(rows([poll(0)]).filter(x => x.kind === "fold").length, 0);
  // A different outcome, an error, another PR and a poll with children end the run.
  const parent = poll(3000);
  const child = span({ start: 3001, parent_span_id: parent.span_id, trace_id: parent.trace_id });
  r = rows([poll(0), poll(1000), poll(2000, { "agency.pull_request.outcome": "changed" }), poll(3000, {}, { status: "error" }), poll(4000, { "agency.pull_request.number": 8 }), poll(5000, { "agency.pull_request.number": 8 }), parent, child].map((s, i) => i === 6 ? { ...s, start_time: new Date(Date.UTC(2026, 10, 13, 12, 0, 6)).toISOString() } : s));
  const folds = r.filter(x => x.kind === "fold");
  assert.deepEqual(folds.map(f => f.kind === "fold" && f.count), [2, 2]);
  // A run interrupted by another root splits.
  const other = span({ start: 1500 });
  assert.deepEqual(rows([poll(0), poll(1000), other, poll(2000), poll(3000)]).filter(x => x.kind === "fold").map(f => f.kind === "fold" && f.count), [2, 2]);
  // An orphan poll is never folded.
  assert.equal(rows([poll(0), poll(1000, {}, { parent_span_id: "f".repeat(16) })]).filter(x => x.kind === "fold").length, 0);
  // Folding can be turned off.
  assert.equal(rows(run, { fold: false }).filter(x => x.kind === "span").length, 3);
});

test("an expanded run renders in steps of 100 polls", () => {
  const polls = Array.from({ length: 10_000 }, (_, i) => poll(i * 1000));
  const firstKey = spanKey(polls[0]);
  const count = (r: ReturnType<typeof rows>, kind: string) => r.filter(x => x.kind === kind).length;
  let r = rows(polls, { foldShown: new Map([[firstKey, pollStep]]) });
  assert.equal(count(r, "span"), 100);
  const more = r.find(x => x.kind === "more");
  assert.ok(more && more.kind === "more");
  assert.equal(more.remaining, 9900);
  r = rows(polls, { foldShown: new Map([[firstKey, 2 * pollStep]]) });
  assert.equal(count(r, "span"), 200);
  assert.equal(count(rows(polls, { foldShown: new Map([[firstKey, 20_000]]) }), "more"), 0);
});

test("errors only keeps error spans and their ancestors", () => {
  const root = span({ start: 0, end: 100, status: "error" });
  const okChild = span({ start: 1, parent_span_id: root.span_id });
  const mid = span({ start: 2, parent_span_id: root.span_id });
  const bad = span({ start: 3, parent_span_id: mid.span_id, status: "error", status_message: "boom" });
  const okRoot = span({ start: 200 });
  const errRoot = span({ start: 300, status: "error" });
  const kept = keepErrors(buildTree([root, okChild, mid, bad, okRoot, errRoot]));
  assert.deepEqual(kept.map(n => n.key), [root, errRoot].map(spanKey));
  assert.deepEqual(kept[0].children.map(n => n.key), [mid].map(spanKey));
  assert.deepEqual(kept[0].children[0].children.map(n => n.key), [spanKey(bad)]);
  assert.deepEqual(countSpans(kept), { spans: 4, errors: 3, running: 0 });
});

test("key attributes follow the CLI", () => {
  assert.equal(keyDetail(span({ attrs: { "agency.operation": "createTicket", "agency.actor": "admin board", "agency.actor.role": "admin", "http.response.status_code": 201 } })), "createTicket · admin board (admin) · 201");
  assert.equal(keyDetail(span({ attrs: { "agency.check.name": "tests", "process.exit.code": 1, "agency.check.status": "failed" } })), "check=tests exit=1 status=failed");
  assert.equal(keyDetail(span({ attrs: { "agency.paseo.agent.id": "619ca22d-1111-2222-3333-444444444444", "agency.stage": "" } })), "paseo_agent=619ca22d-111");
  assert.equal(keyDetail(span({ attrs: { "agency.operation": "x", "agency.agent.name": "developer" } })), "x · agent=developer");
  assert.equal(keyDetail(span()), "");
});

test("durations use the CLI format and running spans are measured against now", () => {
  assert.deepEqual([0, 850, 14_000, 3_400_000, 242_000_000, 3_603_000_000, 59_999_000].map(formatDuration), ["0s", "850µs", "14ms", "3.4s", "4m2s", "1h0m3s", "60.0s"]);
  assert.equal(formatDuration(-5), "0s");
  const running = span({ start: 0, end: null });
  const now = Date.UTC(2026, 10, 13, 12, 0, 3);
  assert.equal(spanMicros(running, now), 3_000_000);
  assert.equal(spanMicros(running, now - 10_000), 0);
});

test("bars are scaled to the root's extent and the minimum width applies", () => {
  const root = span({ start: 0, end: 1000 });
  const child = span({ start: 500, end: 750, parent_span_id: root.span_id });
  const [tree] = buildTree([root, child]);
  assert.deepEqual(barGeometry(tree, root, 0), { offset: 0, width: 1 });
  assert.deepEqual(barGeometry(tree, child, 0), { offset: 0.5, width: 0.25 });
  const tiny = span({ start: 0, end: 1, parent_span_id: root.span_id });
  assert.equal(barGeometry(buildTree([root, tiny])[0], tiny, 0, 0.05).width, 0.05);
  const point = span({ start: 0, end: 0 });
  assert.deepEqual(barGeometry(buildTree([point])[0], point, 0), { offset: 0, width: 1 });
  const live = span({ start: 0, end: null }), liveChild = span({ start: 0, end: 500, parent_span_id: live.span_id });
  const nowMs = Date.UTC(2026, 10, 13, 12, 0, 1);
  assert.equal(barGeometry(buildTree([live, liveChild])[0], liveChild, nowMs).width, 0.5);
});

test("the ancestors of error and running spans expand by default and the reader's choice wins", () => {
  const root = span({ start: 0, end: 100 });
  const mid = span({ start: 1, parent_span_id: root.span_id });
  const bad = span({ start: 2, parent_span_id: mid.span_id, status: "error" });
  const other = span({ start: 200 }), otherChild = span({ start: 201, parent_span_id: other.span_id });
  const run = span({ start: 300, end: null }), runChild = span({ start: 301, end: null, parent_span_id: run.span_id });
  const roots = buildTree([root, mid, bad, other, otherChild, run, runChild]);
  const auto = new Set(autoExpanded(roots));
  assert.deepEqual([...auto].sort(), [root, mid, run].map(spanKey).sort());
  assert.equal(isExpanded(spanKey(other), auto, new Map()), false);
  assert.equal(isExpanded(spanKey(root), auto, new Map([[spanKey(root), false]])), false);
  assert.equal(isExpanded(spanKey(other), auto, new Map([[spanKey(other), true]])), true);
  // Sticky: the set the board keeps stays expanded after the running span ended.
  assert.equal(isExpanded(spanKey(run), auto, new Map()), true);
  assert.deepEqual(ancestorKeys([root, mid, bad], spanKey(bad)), [mid, root].map(spanKey));
});

test("the refresh cursor is the latest start or end minus a minute, never before the window", () => {
  assert.equal(refreshSince([]), undefined);
  assert.equal(refreshSince([], "2026-11-13T11:00:00Z"), "2026-11-13T11:00:00Z");
  const spans = [span({ start: 0, end: 5000 }), span({ start: 10_000, end: null })];
  assert.equal(refreshSince(spans), "2026-11-13T11:59:10.000Z");
  assert.equal(refreshSince(spans, "2026-11-13T12:00:00Z"), "2026-11-13T12:00:00.000Z");
});

test("errors only fetches the trace of an error span with a missing parent once", () => {
  const orphan = span({ status: "error", parent_span_id: "f".repeat(16), trace_id: "1".repeat(32) });
  const same = span({ status: "error", parent_span_id: "e".repeat(16), trace_id: "1".repeat(32) });
  const done = span({ status: "error", parent_span_id: "f".repeat(16), trace_id: "2".repeat(32) });
  const okOrphan = span({ parent_span_id: "f".repeat(16), trace_id: "3".repeat(32) });
  const loaded = span({ status: "error" });
  assert.deepEqual(missingParentTraces([orphan, same, done, okOrphan, loaded], ["2".repeat(32)]), ["1".repeat(32)]);
});

test("board targets: check output, review and pull request", () => {
  const attempt = span({ name: "transition.attempt", attrs: { "agency.attempt.id": "ATT1" } });
  const check = span({ name: "transition.check", parent_span_id: attempt.span_id, attrs: { "agency.check.name": "tests", "agency.check.index": 1 } });
  const spans = [attempt, check];
  assert.equal(attemptIdOf(spans, check), "ATT1");
  assert.equal(attemptIdOf([check], check), undefined);
  const record = (checks: { name: string }[] | null, finished: string | undefined = "2026-11-13T12:00:00Z") => [{ id: "ATT1", from: "design", ...(finished ? { finished_at: finished } : {}), checks }];
  assert.deepEqual(checkTarget(spans, check, record([{ name: "lint" }, { name: "tests" }])), { kind: "check", attemptId: "ATT1", index: 1, stage: "design" });
  assert.deepEqual(checkTarget(spans, check, record([{ name: "tests" }, { name: "other" }])), { kind: "check", attemptId: "ATT1", index: 0, stage: "design" });
  assert.equal(checkTarget(spans, check, record([{ name: "lint" }])), undefined);
  assert.deepEqual(checkTarget(spans, check, record(null, "")), { kind: "pending" });
  assert.equal(checkTarget(spans, check, record(null)), undefined);
  assert.equal(checkTarget([check], check, record([{ name: "tests" }])), undefined);
  assert.equal(checkTarget(spans, attempt, record([{ name: "tests" }])), undefined);

  const rev = span({ name: "review.submit", attrs: { "agency.review.id": "R1" } });
  assert.deepEqual(reviewTarget(rev, [{ id: "R1", stage: "implement" }]), { reviewId: "R1", stage: "implement" });
  assert.equal(reviewTarget(rev, [{ id: "R2", stage: "implement" }]), undefined);

  const watch = { id: "PR1", repository: "acme/r", number: 7, stage: "pull-request", url: "https://github.com/acme/r/pull/7" };
  const byId = span({ name: "pull_request.resume", attrs: { "agency.pull_request.id": "PR1" } });
  assert.deepEqual(pullRequestTarget(byId, watch), { stage: "pull-request" });
  assert.deepEqual(pullRequestTarget(poll(0), watch), { stage: "pull-request" });
  assert.equal(pullRequestTarget(poll(0, { "agency.pull_request.number": 8 }), watch), undefined);
  assert.equal(pullRequestTarget(poll(0), undefined), undefined);
  assert.equal(pullRequestUrl(poll(0, { "agency.pull_request.number": 8 }), watch), "https://github.com/acme/r/pull/8");
  assert.equal(pullRequestUrl(poll(0), watch), watch.url);
  assert.equal(pullRequestUrl(span(), watch), undefined);
});

test("day separators start each local day", () => {
  const day = (n: number) => span({ start: n * 86_400_000 });
  const r = rows([day(0), day(0.001), day(3)]);
  assert.equal(r.filter(x => x.kind === "day").length, 2);
  const node = (r.find(x => x.kind === "span") as { node: TraceNode }).node;
  assert.ok(node);
});

test("a ticket's root and stage spans expand by default so stages and turns show at once", () => {
  const root = span({ name: "ticket", start: 0, end: null, attrs: { "agency.ticket.title": "Trace everything" } });
  const stage = span({ name: "ticket.stage", start: 1, end: null, parent_span_id: root.span_id, attrs: { "agency.stage": "implement" } });
  const turn = span({ name: "agent.turn", start: 2, end: null, parent_span_id: stage.span_id, attrs: { "agency.agent.name": "developer", "agency.turn.start_reason": "stage", "agency.stage": "implement", "agency.paseo.agent.id": "619ca22d-1111-2222" } });
  const request = span({ start: 3, parent_span_id: turn.span_id });
  const leaf = span({ name: "ticket.stage", start: 4, end: 5, parent_span_id: root.span_id });
  const roots = buildTree([root, stage, turn, request, leaf]);
  const auto = new Set(autoExpanded(roots));
  // The ticket and its stage with children open; the turn opens only because it is running and has a child.
  assert.ok(auto.has(spanKey(root)) && auto.has(spanKey(stage)));
  assert.ok(!auto.has(spanKey(leaf)));
  assert.equal(keyDetail(root), "Trace everything");
  assert.equal(keyDetail(stage), "stage=implement");
  assert.equal(keyDetail(turn), "agent=developer start=stage");
  const ended = span({ name: "ticket.stage", attrs: { "agency.stage": "backlog", "agency.stage.end_reason": "transition", "agency.transition.to": "implement" } });
  assert.equal(keyDetail(ended), "stage=backlog end=transition to=implement");
});

test("a wait span names what the ticket waits for and a woken turn its reason", () => {
  const wait = span({ name: "ticket.wait", start: 3, end: null, attrs: { "agency.stage": "pull-request", "agency.wait.for": "pull_request", "agency.wait.pull_request": 7 } });
  assert.equal(keyDetail(wait), "waiting_for=pull_request pr=7");
  const ended = span({ name: "ticket.wait", attrs: { "agency.stage": "pull-request", "agency.wait.for": "approval", "agency.wait.end_reason": "approved" } });
  assert.equal(keyDetail(ended), "waiting_for=approval end=approved");
  const woken = span({ name: "agent.turn", attrs: { "agency.agent.name": "developer", "agency.turn.start_reason": "wakeup", "agency.turn.wake_reason": "pull_request_check_failed", "agency.turn.end_reason": "waiting_for_pull_request" } });
  assert.equal(keyDetail(woken), "agent=developer start=wakeup reason=pull_request_check_failed end=waiting_for_pull_request");
});

test("a turn with no running or error span below it stays collapsed", () => {
  const root = span({ name: "ticket", start: 0, end: 100 });
  const stage = span({ name: "ticket.stage", start: 1, end: 90, parent_span_id: root.span_id });
  const turn = span({ name: "agent.turn", start: 2, end: 80, parent_span_id: stage.span_id });
  const request = span({ start: 3, end: 4, parent_span_id: turn.span_id });
  const auto = new Set(autoExpanded(buildTree([root, stage, turn, request])));
  assert.ok(auto.has(spanKey(root)) && auto.has(spanKey(stage)) && !auto.has(spanKey(turn)));
});
