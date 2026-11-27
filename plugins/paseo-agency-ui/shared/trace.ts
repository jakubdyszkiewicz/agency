import { z } from "zod";

/**
 * Pure trace logic for the board's Trace section: parsing, merging pages, the
 * tree, folding polls, the errors-only filter, key attributes, durations and
 * bar geometry. The rules follow the CLI renderer (internal/ticketoutput/trace.go).
 */

export const traceAttributeSchema = z.object({ key: z.string(), type: z.string(), value: z.unknown() });
export const traceSpanSchema = z.object({
  trace_id: z.string(), span_id: z.string(), parent_span_id: z.string().optional(), name: z.string(), kind: z.string(),
  start_time: z.string(), end_time: z.string().optional(), status: z.enum(["unset", "ok", "error"]), status_message: z.string().optional(),
  attributes: z.array(traceAttributeSchema),
  events: z.array(z.object({ name: z.string(), time: z.string(), attributes: z.array(traceAttributeSchema).nullish() })).nullish(),
  links: z.array(z.object({ trace_id: z.string(), span_id: z.string(), attributes: z.array(traceAttributeSchema).nullish() })).nullish(),
});
export const traceOutputSchema = z.object({
  disabled: z.boolean(), spans: z.array(traceSpanSchema), next_page_token: z.string().optional(),
});
export type TraceSpan = z.infer<typeof traceSpanSchema>;
export type TraceAttribute = z.infer<typeof traceAttributeSchema>;

/** Spans loaded per step before "Load more". */
export const loadCap = 5000;
export const pageSize = 1000;
/** Margin subtracted from the refresh cursor, in milliseconds. */
export const refreshMarginMs = 60_000;
/** Polls rendered per step in an expanded folded run. */
export const pollStep = 100;

// --- Times -------------------------------------------------------------------

const timePattern = /^(\d{4})-(\d\d)-(\d\d)[Tt](\d\d):(\d\d):(\d\d)(?:\.(\d+))?([Zz]|[+-]\d\d:\d\d)$/;

/** Parses RFC 3339 with up to nanosecond digits to epoch microseconds, or NaN. */
export function parseMicros(time: string): number {
  const m = timePattern.exec(time);
  if (!m) return NaN;
  const [, y, mo, d, h, mi, sec, frac = "", zone] = m;
  let ms = Date.UTC(Number(y), Number(mo) - 1, Number(d), Number(h), Number(mi), Number(sec));
  if (zone !== "Z" && zone !== "z") {
    const sign = zone[0] === "-" ? -1 : 1;
    ms -= sign * (Number(zone.slice(1, 3)) * 60 + Number(zone.slice(4, 6))) * 60_000;
  }
  const micros = Number(frac.padEnd(6, "0").slice(0, 6));
  return ms * 1000 + micros;
}

export const startMicros = (span: TraceSpan) => parseMicros(span.start_time);
export const endMicros = (span: TraceSpan) => span.end_time === undefined ? undefined : parseMicros(span.end_time);

// --- Keys, merging -----------------------------------------------------------

export const spanKey = (span: { trace_id: string; span_id: string }) => `${span.trace_id}/${span.span_id}`;
const parentKey = (span: TraceSpan) => span.parent_span_id ? `${span.trace_id}/${span.parent_span_id}` : undefined;

function compareSpans(a: TraceSpan, b: TraceSpan) {
  const d = startMicros(a) - startMicros(b);
  if (d) return d;
  if (a.trace_id !== b.trace_id) return a.trace_id < b.trace_id ? -1 : 1;
  return a.span_id < b.span_id ? -1 : a.span_id > b.span_id ? 1 : 0;
}

/**
 * Unions two span lists by (trace_id, span_id). An ended span replaces a running
 * one; otherwise the later response wins. The result is in start order.
 */
export function mergeSpans(current: TraceSpan[], incoming: TraceSpan[]): TraceSpan[] {
  const byKey = new Map<string, TraceSpan>();
  for (const span of current) byKey.set(spanKey(span), span);
  for (const span of incoming) {
    const existing = byKey.get(spanKey(span));
    if (existing?.end_time !== undefined && span.end_time === undefined) continue;
    byKey.set(spanKey(span), span);
  }
  return [...byKey.values()].sort(compareSpans);
}

// --- Tree --------------------------------------------------------------------

export type TraceNode = { span: TraceSpan; key: string; children: TraceNode[]; orphan: boolean };

/** Links spans to parents of the same trace. A span without a loaded parent is a root. */
export function buildTree(spans: TraceSpan[]): TraceNode[] {
  const nodes = new Map<string, TraceNode>();
  for (const span of spans) nodes.set(spanKey(span), { span, key: spanKey(span), children: [], orphan: false });
  const roots: TraceNode[] = [];
  for (const span of spans) {
    const node = nodes.get(spanKey(span))!, pk = parentKey(span), parent = pk ? nodes.get(pk) : undefined;
    if (parent && parent !== node) { parent.children.push(node); continue; }
    node.orphan = !!span.parent_span_id && span.parent_span_id !== span.span_id;
    roots.push(node);
  }
  const order = (a: TraceNode, b: TraceNode) => compareSpans(a.span, b.span);
  for (const node of nodes.values()) node.children.sort(order);
  return roots.sort(order);
}

/** Keeps error spans and their ancestors. */
export function keepErrors(nodes: TraceNode[]): TraceNode[] {
  const out: TraceNode[] = [];
  for (const node of nodes) {
    const children = keepErrors(node.children);
    if (node.span.status === "error" || children.length) out.push({ ...node, children });
  }
  return out;
}

export function countSpans(nodes: TraceNode[]) {
  let spans = 0, errors = 0, running = 0;
  const walk = (list: TraceNode[]) => {
    for (const n of list) {
      spans++;
      if (n.span.end_time === undefined) running++;
      if (n.span.status === "error") errors++;
      walk(n.children);
    }
  };
  walk(nodes);
  return { spans, errors, running };
}

/** Trace IDs of error spans whose parent is not loaded and whose trace was not fetched whole yet. */
export function missingParentTraces(spans: TraceSpan[], fetched: string[]): string[] {
  const keys = new Set(spans.map(spanKey)), skip = new Set(fetched), out: string[] = [];
  for (const span of spans) {
    const pk = parentKey(span);
    if (span.status === "error" && pk && !keys.has(pk) && !skip.has(span.trace_id) && !out.includes(span.trace_id)) out.push(span.trace_id);
  }
  return out;
}

/** The `since` for the next refresh: the latest start or end minus a margin, never before the window. */
export function refreshSince(spans: TraceSpan[], windowSince?: string): string | undefined {
  let latest = NaN;
  for (const span of spans) {
    for (const t of [startMicros(span), endMicros(span)]) if (t !== undefined && !Number.isNaN(t) && !(t <= latest)) latest = t;
  }
  if (Number.isNaN(latest)) return windowSince;
  let ms = Math.floor(latest / 1000) - refreshMarginMs;
  if (windowSince) ms = Math.max(ms, Date.parse(windowSince));
  return new Date(ms).toISOString();
}

// --- Attributes --------------------------------------------------------------

export function attr(span: TraceSpan, key: string): TraceAttribute | undefined {
  return span.attributes.find(a => a.key === key);
}

/** The text of an attribute value; arrays are joined with commas. */
export function attrText(a: TraceAttribute): string {
  if (Array.isArray(a.value)) return a.value.map(v => String(v)).join(",");
  if (typeof a.value === "string") return a.value;
  return a.value === undefined || a.value === null ? "" : JSON.stringify(a.value);
}

export const attrValue = (span: TraceSpan, key: string) => { const a = attr(span, key); return a ? attrText(a) : undefined; };

// Same keys, order and labels as traceKeys in internal/ticketoutput/trace.go.
const keyAttributes: { key: string; label: string }[] = [
  { key: "agency.operation", label: "" }, { key: "agency.actor", label: "" }, { key: "agency.actor.role", label: "()" }, { key: "http.response.status_code", label: "" },
  { key: "agency.project", label: "project" }, { key: "agency.workflow", label: "workflow" }, { key: "agency.stage", label: "stage" },
  { key: "agency.stage.end_reason", label: "end" },
  { key: "agency.transition.from", label: "from" }, { key: "agency.transition.to", label: "to" }, { key: "agency.attempt.status", label: "status" },
  { key: "agency.check.name", label: "check" }, { key: "process.exit.code", label: "exit" }, { key: "agency.check.status", label: "status" },
  { key: "agency.agent.name", label: "agent" }, { key: "agency.paseo.host.id", label: "host" }, { key: "agency.paseo.workspace.id", label: "workspace" }, { key: "agency.paseo.agent.id", label: "paseo_agent" },
  { key: "agency.turn.start_reason", label: "start" }, { key: "agency.turn.wake_reason", label: "reason" }, { key: "agency.turn.end_reason", label: "end" },
  { key: "agency.wait.for", label: "waiting_for" }, { key: "agency.wait.pull_request", label: "pr" }, { key: "agency.wait.gates", label: "gates" }, { key: "agency.wait.review_id", label: "review" }, { key: "agency.wait.end_reason", label: "end" },
  { key: "agency.dispatch.id", label: "dispatch" }, { key: "agency.dispatch.status", label: "status" }, { key: "agency.dispatch.outcome", label: "outcome" },
  { key: "agency.handoff.purpose", label: "purpose" }, { key: "agency.handoff.to", label: "to" }, { key: "agency.delivery.attempt", label: "attempt" }, { key: "agency.delivery.outcome", label: "outcome" }, { key: "agency.delivery.backoff_ms", label: "backoff_ms" },
  { key: "agency.review.round", label: "round" }, { key: "agency.review.verdict", label: "verdict" }, { key: "agency.finding.number", label: "finding" },
  { key: "agency.question.number", label: "question" }, { key: "agency.message.number", label: "message" },
  { key: "agency.pull_request.repository", label: "repo" }, { key: "agency.pull_request.number", label: "pr" }, { key: "agency.pull_request.outcome", label: "outcome" }, { key: "agency.pull_request.poll_failures", label: "failures" },
  { key: "agency.agent.state", label: "state" }, { key: "agency.agent.previous_state", label: "was" },
];
const longIdKeys = new Set(["agency.paseo.host.id", "agency.paseo.workspace.id", "agency.paseo.agent.id", "agency.dispatch.id", "agency.attempt.id", "agency.handoff.id"]);

/** The attributes shown after a span's name: "operation · actor (role) · status" then label=value pairs. */
export function keyDetail(span: TraceSpan): string {
  // The ticket root shows its title; the ticket's ID is the page's.
  if (span.name === "ticket") return attrValue(span, "agency.ticket.title") ?? "";
  const head: string[] = [], pairs: string[] = [];
  for (const { key, label } of keyAttributes) {
    // A turn names its agent and what started and ended it; a wait what it waits for. The stage is their parent.
    if ((span.name === "agent.turn" || span.name === "ticket.wait") && (key === "agency.stage" || key.startsWith("agency.paseo."))) continue;
    const a = attr(span, key);
    if (!a) continue;
    let v = attrText(a);
    if (v === "") continue;
    if (longIdKeys.has(key) && v.length > 12) v = v.slice(0, 12);
    if (label === "") head.push(v);
    else if (label === "()") { if (head.length) head[head.length - 1] += ` (${v})`; }
    else pairs.push(`${label}=${v}`);
  }
  const lead = head.join(" · "), rest = pairs.join(" ");
  return lead && rest ? `${lead} · ${rest}` : lead || rest;
}

// --- Durations and bars ------------------------------------------------------

/** The CLI's duration format: 0s, 850µs, 14ms, 3.4s, then Go's format of the whole seconds (4m2s, 1h0m3s). */
export function formatDuration(micros: number): string {
  const us = Math.max(0, Math.round(micros));
  if (us < 1) return "0s";
  if (us < 1000) return `${us}µs`;
  if (us < 1_000_000) return `${Math.floor(us / 1000)}ms`;
  if (us < 60_000_000) return `${(us / 1_000_000).toFixed(1)}s`;
  const total = Math.round(us / 1_000_000), h = Math.floor(total / 3600), m = Math.floor((total % 3600) / 60), sec = total % 60;
  return h ? `${h}h${m}m${sec}s` : `${m}m${sec}s`;
}

/** The span's length in microseconds; a running span is measured against `nowMs`. */
export function spanMicros(span: TraceSpan, nowMs: number): number {
  const start = startMicros(span), end = endMicros(span);
  return Math.max(0, (end ?? nowMs * 1000) - start);
}

export const isRunning = (span: TraceSpan) => span.end_time === undefined;

function subtreeEnd(node: TraceNode, nowMs: number): number {
  let end = endMicros(node.span) ?? nowMs * 1000;
  for (const child of node.children) end = Math.max(end, subtreeEnd(child, nowMs));
  return end;
}

/** Offset and width as fractions of the root's extent; a bar is at least `minFraction` wide. */
export function barGeometry(root: TraceNode, span: TraceSpan, nowMs: number, minFraction = 0): { offset: number; width: number } {
  const rootStart = startMicros(root.span), extent = subtreeEnd(root, nowMs) - rootStart;
  if (extent <= 0) return { offset: 0, width: 1 };
  const offset = Math.min(1, Math.max(0, (startMicros(span) - rootStart) / extent));
  const width = Math.max(minFraction, Math.min(1 - offset, spanMicros(span, nowMs) / extent));
  return { offset: Math.min(offset, 1 - Math.min(width, 1)), width };
}

// --- Expansion ---------------------------------------------------------------

/**
 * Keys of the ancestors of every error and running span, and of every ticket
 * root and stage span, so that a ticket's trace opens as its stages and turns.
 */
export function autoExpanded(roots: TraceNode[]): string[] {
  const out: string[] = [];
  const walk = (node: TraceNode): boolean => {
    let hot = node.span.status === "error" || isRunning(node.span);
    let below = false;
    for (const child of node.children) if (walk(child)) below = true;
    if (below || ((node.span.name === "ticket" || node.span.name === "ticket.stage") && node.children.length)) out.push(node.key);
    return hot || below;
  };
  roots.forEach(walk);
  return out;
}

/** The reader's choice wins; otherwise the span is expanded once it was expanded automatically. */
export function isExpanded(key: string, auto: ReadonlySet<string>, user: ReadonlyMap<string, boolean>): boolean {
  return user.get(key) ?? auto.has(key);
}

/** The keys of the spans on the path from a root to the span, excluding the span itself. */
export function ancestorKeys(spans: TraceSpan[], key: string): string[] {
  const byKey = new Map(spans.map(s => [spanKey(s), s]));
  const out: string[] = [];
  let span = byKey.get(key);
  while (span) {
    const pk = parentKey(span);
    if (!pk || out.includes(pk)) break;
    out.push(pk);
    span = byKey.get(pk);
  }
  return out;
}

// --- Rows --------------------------------------------------------------------

export type TraceRow =
  | { kind: "day"; key: string; day: string }
  | { kind: "span"; key: string; node: TraceNode; root: TraceNode; depth: number; expandable: boolean; expanded: boolean }
  | { kind: "fold"; key: string; count: number; first: TraceNode; last: TraceNode; expanded: boolean }
  | { kind: "more"; key: string; foldKey: string; remaining: number };

export type RowOptions = {
  isExpanded(key: string): boolean;
  /** Folded runs the reader expanded, with the number of polls shown. */
  foldShown: ReadonlyMap<string, number>;
  fold: boolean;
};

/** The end (exclusive) of the foldable run of root polls starting at `i`, or `i` when none. */
export function foldableEnd(roots: TraceNode[], i: number): number {
  const same = (a: TraceNode, b: TraceNode) => b.span.name === "pull_request.poll" && b.span.status === "ok" && b.span.end_time !== undefined &&
    b.children.length === 0 && !b.orphan && keyDetail(a.span) === keyDetail(b.span);
  if (!same(roots[i], roots[i])) return i;
  let j = i + 1;
  while (j < roots.length && same(roots[i], roots[j])) j++;
  return j;
}

const localDay = (micros: number) => {
  const d = new Date(micros / 1000);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
};

/** Flattens the visible tree: day separators, folded polls, and expanded subtrees. */
export function visibleRows(roots: TraceNode[], options: RowOptions): TraceRow[] {
  const rows: TraceRow[] = [];
  const add = (node: TraceNode, root: TraceNode, depth: number) => {
    const expandable = node.children.length > 0, expanded = expandable && options.isExpanded(node.key);
    rows.push({ kind: "span", key: node.key, node, root, depth, expandable, expanded });
    if (expanded) for (const child of node.children) add(child, root, depth + 1);
  };
  let day = "";
  for (let i = 0; i < roots.length; i++) {
    const node = roots[i], d = localDay(startMicros(node.span));
    if (d !== day) { day = d; rows.push({ kind: "day", key: `day:${d}:${node.key}`, day: d }); }
    const end = options.fold ? foldableEnd(roots, i) : i;
    if (end > i + 1) {
      const shown = options.foldShown.get(node.key);
      if (shown === undefined) rows.push({ kind: "fold", key: `fold:${node.key}`, count: end - i, first: node, last: roots[end - 1], expanded: false });
      else {
        rows.push({ kind: "fold", key: `fold:${node.key}`, count: end - i, first: node, last: roots[end - 1], expanded: true });
        const limit = Math.min(end - i, shown);
        for (let k = i; k < i + limit; k++) add(roots[k], roots[k], 0);
        if (limit < end - i) rows.push({ kind: "more", key: `more:${node.key}`, foldKey: node.key, remaining: end - i - limit });
      }
      i = end - 1;
      continue;
    }
    add(node, node, 0);
  }
  return rows;
}

// --- Board links -------------------------------------------------------------

type VerificationLike = { id: string; from: string; finished_at?: string; checks?: { name: string }[] | null };

/** The attempt ID of the span or its nearest ancestor that carries one. */
export function attemptIdOf(spans: TraceSpan[], span: TraceSpan): string | undefined {
  const byKey = new Map(spans.map(s => [spanKey(s), s]));
  const seen = new Set<string>();
  for (let s: TraceSpan | undefined = span; s && !seen.has(spanKey(s)); s = byKey.get(parentKey(s) ?? "")) {
    seen.add(spanKey(s));
    const id = attrValue(s, "agency.attempt.id");
    if (id) return id;
  }
  return undefined;
}

export type CheckTarget =
  | { kind: "check"; attemptId: string; index: number; stage: string }
  | { kind: "pending" };

/** Where a check span's output is shown, or undefined when the board has no record of it. */
export function checkTarget(spans: TraceSpan[], span: TraceSpan, verifications: VerificationLike[]): CheckTarget | undefined {
  if (span.name !== "transition.check") return undefined;
  const name = attrValue(span, "agency.check.name");
  if (!name) return undefined;
  const id = attemptIdOf(spans, span);
  const attempt = id ? verifications.find(v => v.id === id) : undefined;
  if (!attempt) return undefined;
  const checks = attempt.checks ?? [];
  if (!checks.length) return attempt.finished_at ? undefined : { kind: "pending" };
  const wanted = Number(attrValue(span, "agency.check.index"));
  const index = Number.isInteger(wanted) && checks[wanted]?.name === name ? wanted : checks.findIndex(c => c.name === name);
  return index < 0 ? undefined : { kind: "check", attemptId: attempt.id, index, stage: attempt.from };
}

export type ReviewTarget = { reviewId: string; stage: string };
export function reviewTarget(span: TraceSpan, reviews: { id: string; stage: string }[]): ReviewTarget | undefined {
  const id = attrValue(span, "agency.review.id");
  const review = id ? reviews.find(r => r.id === id) : undefined;
  return review ? { reviewId: review.id, stage: review.stage } : undefined;
}

type PullRequestLike = { id: string; repository: string; number: number; stage: string; url: string };
export function spanPullRequest(span: TraceSpan): { id?: string; repository?: string; number?: number } {
  const number = Number(attrValue(span, "agency.pull_request.number"));
  return { id: attrValue(span, "agency.pull_request.id"), repository: attrValue(span, "agency.pull_request.repository"), number: Number.isInteger(number) && number > 0 ? number : undefined };
}

/** The ticket's pull request watch when the span concerns it. */
export function pullRequestTarget(span: TraceSpan, watch: PullRequestLike | undefined): { stage: string } | undefined {
  if (!watch) return undefined;
  const pr = spanPullRequest(span);
  if (pr.id ? pr.id === watch.id : pr.repository === watch.repository && pr.number === watch.number) return { stage: watch.stage };
  return undefined;
}

/** The pull request URL on GitHub, from the watch or built from the span's attributes. */
export function pullRequestUrl(span: TraceSpan, watch: PullRequestLike | undefined): string | undefined {
  const pr = spanPullRequest(span);
  if (watch && pullRequestTarget(span, watch)) return watch.url;
  if (pr.repository && pr.number && /^[\w.-]+\/[\w.-]+$/.test(pr.repository)) return `https://github.com/${pr.repository}/pull/${pr.number}`;
  return undefined;
}
