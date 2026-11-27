import type { RpcInput, RpcOutput } from "@getpaseo/plugin";
import { useRpc } from "@getpaseo/plugin/client";
import { Icon } from "@getpaseo/plugin/client/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Linking, Pressable, StyleSheet, Text, View, useWindowDimensions } from "react-native";
import { Chip, type Colors } from "./ui";
import { reviewsQuery, verificationsQuery } from "./queries";
import { getTicketTrace, listReviews, listVerifications, type Ticket } from "../shared/board";
import {
  ancestorKeys, attrText, attrValue, autoExpanded, barGeometry, buildTree, checkTarget, countSpans, endMicros, formatDuration, isExpanded, isRunning, keepErrors, keyDetail,
  loadCap, mergeSpans, missingParentTraces, parseMicros, pollStep, pullRequestTarget, pullRequestUrl, refreshSince, reviewTarget, spanKey, spanMicros, startMicros, visibleRows,
  type TraceRow, type TraceSpan,
} from "../shared/trace";

type Agent = NonNullable<Ticket["agent"]>;

/** A place in the stage panel a trace link opens; `seq` repeats the scroll when the same target is pressed again. */
export type FocusTarget =
  | { kind: "check"; attemptId: string; index: number }
  | { kind: "review"; reviewId: string }
  | { kind: "pull_request" };
export type Focus = FocusTarget & { seq: number };

export type TraceActions = {
  openAgent: { canOpen(agent: Agent): boolean; label(agent: Agent): string; openingId: string | null; run(agent: Agent): void };
  /** Shows a stage and focuses a check, review or pull request in it. */
  show(stage: string, focus: FocusTarget): void;
};

// --- Loading -----------------------------------------------------------------

type TraceState = {
  disabled: boolean;
  /** Merged and deduplicated, in start order. */
  spans: TraceSpan[];
  /** Set while the forward load stopped at the cap. */
  nextPageToken?: string;
  /** Trace IDs loaded whole by trace_id. */
  fetchedTraces: string[];
};
type Window = { key: string; since?: string };
const windows: { key: string; label: string; ms?: number }[] = [{ key: "all", label: "All" }, { key: "24h", label: "24 h", ms: 24 * 3600_000 }, { key: "1h", label: "1 h", ms: 3600_000 }];

type Rpc = (input: RpcInput<typeof getTicketTrace>) => Promise<RpcOutput<typeof getTicketTrace>>;

async function fetchPages(rpc: Rpc, base: { serverUrl: string; ticketId: number }, params: { since?: string; traceId?: string; pageToken?: string }, cap: number) {
  let spans: TraceSpan[] = [], token = params.pageToken;
  for (;;) {
    const page = await rpc({ ...base, since: params.since, traceId: params.traceId, pageToken: token });
    if (page.disabled) return { disabled: true, spans, next: undefined };
    spans = spans.concat(page.spans);
    token = page.next_page_token;
    if (!token || spans.length >= cap) return { disabled: false, spans, next: token };
  }
}

function useTicketTrace(serverUrl: string, ticketId: number, window: Window, enabled: boolean) {
  const rpc = useRpc(getTicketTrace), queryClient = useQueryClient();
  const base = { serverUrl, ticketId }, key = ["agency-trace", serverUrl, ticketId, window.key];
  const [busy, setBusy] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const query = useQuery<TraceState>({
    queryKey: key, enabled, retry: false, structuralSharing: false,
    refetchInterval: q => q.state.data?.nextPageToken ? false : 5000,
    queryFn: async () => {
      const current = queryClient.getQueryData<TraceState>(key);
      // A truncated trace does not refresh: new spans would follow a gap of unloaded ones.
      if (current?.nextPageToken) return current;
      const result = await fetchPages(rpc, base, { since: current ? refreshSince(current.spans, window.since) : window.since }, current ? Infinity : loadCap);
      // Merge into what the cache holds now: Load more and Load whole trace may have written meanwhile.
      const latest = queryClient.getQueryData<TraceState>(key) ?? current;
      if (result.disabled) return { fetchedTraces: [], ...latest, disabled: true, spans: latest?.spans ?? [] };
      return { disabled: false, spans: mergeSpans(latest?.spans ?? [], result.spans), nextPageToken: latest ? latest.nextPageToken : result.next, fetchedTraces: latest?.fetchedTraces ?? [] };
    },
  });
  const guard = async (name: string, run: () => Promise<void>) => {
    setBusy(name); setActionError(null);
    try { await run(); } catch (error) { setActionError(error instanceof Error ? error.message : "Could not load the trace."); } finally { setBusy(null); }
  };
  const update = (change: (state: TraceState) => TraceState) => queryClient.setQueryData<TraceState>(key, latest => change(latest ?? { disabled: false, spans: [], fetchedTraces: [] }));
  const loadMore = () => guard("more", async () => {
    const current = queryClient.getQueryData<TraceState>(key);
    if (!current?.nextPageToken) return;
    const result = await fetchPages(rpc, base, { since: window.since, pageToken: current.nextPageToken }, loadCap);
    update(latest => ({ ...latest, spans: mergeSpans(latest.spans, result.spans), nextPageToken: result.next }));
  });
  const loadTrace = (traceId: string, quiet = false) => {
    // Marked before the request so a failure does not repeat it on every render.
    update(latest => ({ ...latest, fetchedTraces: [...latest.fetchedTraces, traceId] }));
    return guard(quiet ? "auto" : `trace:${traceId}`, async () => {
      const result = await fetchPages(rpc, base, { traceId }, Infinity);
      update(latest => ({ ...latest, spans: mergeSpans(latest.spans, result.spans) }));
    });
  };
  return { query, state: query.data, loadMore, loadTrace, busy, actionError };
}

// --- Formatting --------------------------------------------------------------

const two = (n: number) => String(n).padStart(2, "0");
const clock = (micros: number) => { const d = new Date(micros / 1000); return `${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}.${String(d.getMilliseconds()).padStart(3, "0")}`; };
const clockShort = (micros: number) => { const d = new Date(micros / 1000); return `${two(d.getHours())}:${two(d.getMinutes())}`; };
const localTime = (time: string) => { const m = parseMicros(time); return Number.isNaN(m) ? time : clock(m); };
const dayLabel = (day: string) => new Date(`${day}T12:00:00`).toLocaleDateString(undefined, { weekday: "short", day: "numeric", month: "short", year: "numeric" });

function statusWord(span: TraceSpan) { return isRunning(span) ? "running" : span.status; }
function durationText(span: TraceSpan, now: number) {
  const d = formatDuration(spanMicros(span, now));
  return isRunning(span) ? `▶ ${d}` : d;
}
function rowLabel(span: TraceSpan, now: number) {
  const detail = keyDetail(span), head = detail ? `${span.name} · ${detail}` : span.name;
  return isRunning(span) ? `${head}, running for ${formatDuration(spanMicros(span, now))}` : `${head}, ${statusWord(span)}, ${formatDuration(spanMicros(span, now))}`;
}

function useNow(active: boolean) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [active]);
  return now;
}

const tone = (c: Colors, span: TraceSpan) => isRunning(span) ? c.accent : span.status === "error" ? c.statusDanger : span.status === "ok" ? c.statusSuccess : c.foregroundMuted;

// --- Section -----------------------------------------------------------------

export function Trace({ c, serverUrl, ticket, actions }: { c: Colors; serverUrl: string; ticket: Ticket; actions: TraceActions }) {
  const [open, setOpen] = useState(false);
  const [window, setWindow] = useState<Window>({ key: "all" });
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [selected, setSelected] = useState<string | null>(null);
  const [user, setUser] = useState<Map<string, boolean>>(new Map());
  const [foldShown, setFoldShown] = useState<Map<string, number>>(new Map());
  const auto = useRef(new Set<string>());
  const wide = useWindowDimensions().width >= 600;
  const { query, state, loadMore, loadTrace, busy, actionError } = useTicketTrace(serverUrl, ticket.id, window, open);
  const verificationsRpc = useRpc(listVerifications), reviewsRpc = useRpc(listReviews);
  const verifications = useQuery({ ...verificationsQuery(verificationsRpc, serverUrl, ticket), enabled: open }).data ?? [];
  const spans = useMemo(() => state?.spans ?? [], [state?.spans]);
  const reviews = useQuery({ ...reviewsQuery(reviewsRpc, serverUrl, ticket), enabled: open && spans.some(sp => attrValue(sp, "agency.review.id") !== undefined) }).data ?? [];
  // The tree and rows only change with the spans and the reader's choices; the 1 Hz clock re-renders just the rows.
  const { all, totals, roots, rows } = useMemo(() => {
    const tree = buildTree(spans), kept = errorsOnly ? keepErrors(tree) : tree;
    for (const k of autoExpanded(tree)) auto.current.add(k);
    return {
      all: tree, totals: countSpans(tree), roots: kept,
      rows: visibleRows(kept, { isExpanded: k => errorsOnly || isExpanded(k, auto.current, user), foldShown, fold: !errorsOnly }),
    };
  }, [spans, errorsOnly, user, foldShown]);
  void all;
  const anyRunning = rows.some(r => r.kind === "span" && isRunning(r.node.span));
  const now = useNow(open && anyRunning);

  const errorSpans = spans.filter(s => s.status === "error");
  useEffect(() => {
    if (!errorsOnly || !state) return;
    for (const id of missingParentTraces(state.spans, state.fetchedTraces)) void loadTrace(id, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [errorsOnly, state?.spans, state?.fetchedTraces]);

  const chooseWindow = (w: (typeof windows)[number]) => {
    setWindow(w.ms ? { key: `${w.key}:${Date.now()}`, since: new Date(Date.now() - w.ms).toISOString() } : { key: "all" });
    setSelected(null);
  };
  const toggle = (key: string, expanded: boolean) => setUser(prev => new Map(prev).set(key, !expanded));
  const showSpan = (key: string) => {
    setErrorsOnly(false);
    setUser(prev => { const next = new Map(prev); for (const k of ancestorKeys(spans, key)) next.set(k, true); return next; });
    setSelected(key);
  };

  const selectedSpan = selected ? spans.find(s => spanKey(s) === selected) : undefined;
  const link = (span: TraceSpan) => ({
    check: checkTarget(spans, span, verifications), review: reviewTarget(span, reviews),
    pullRequest: pullRequestTarget(span, ticket.pull_request), url: pullRequestUrl(span, ticket.pull_request),
    agent: (ticket.agents?.length ? ticket.agents : ticket.agent ? [ticket.agent] : []).find(a => a.agent_id === attrValue(span, "agency.paseo.agent.id")),
  });

  const loadingTrace = busy?.startsWith("trace:") ? busy.slice(6) : undefined;
  return <View style={{ gap: 10 }}>
    <View style={[s.row, { flexWrap: "wrap", gap: 8 }]}>
      <Pressable accessibilityRole="button" accessibilityLabel="Trace" accessibilityState={{ expanded: open }} onPress={() => setOpen(!open)} style={[s.row, { gap: 6 }]}>
        <Icon name={open ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
        <Text style={[s.label, { color: c.foregroundMuted }]}>TRACE</Text>
      </Pressable>
      {open && state && !state.disabled && <>
        <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{totals.spans} spans</Text>
        {totals.errors > 0 && <Chip c={c} tone="danger" label={`${totals.errors} error${totals.errors === 1 ? "" : "s"}`} />}
        {totals.running > 0 && <Chip c={c} tone="accent" label={`${totals.running} running`} />}
        <View style={{ flex: 1 }} />
        {windows.map(w => <Pressable key={w.key} accessibilityRole="button" accessibilityLabel={`Trace window ${w.label}`} accessibilityState={{ selected: window.key.split(":")[0] === w.key }} onPress={() => chooseWindow(w)}
          style={[s.chip, { borderColor: window.key.split(":")[0] === w.key ? c.accent : c.border, backgroundColor: window.key.split(":")[0] === w.key ? c.surface2 : "transparent" }]}>
          <Text style={{ color: c.foreground, fontSize: 11, fontWeight: "600" }}>{w.label}</Text>
        </Pressable>)}
        <Pressable accessibilityRole="button" accessibilityLabel="Errors only" accessibilityState={{ selected: errorsOnly, disabled: !errorsOnly && !errorSpans.length }} disabled={!errorsOnly && !errorSpans.length} onPress={() => setErrorsOnly(!errorsOnly)}
          style={[s.chip, { borderColor: errorsOnly ? c.statusDanger : c.border, backgroundColor: errorsOnly ? c.surface2 : "transparent", opacity: !errorsOnly && !errorSpans.length ? 0.45 : 1 }]}>
          <Text style={{ color: c.foreground, fontSize: 11, fontWeight: "600" }}>Errors only{errorSpans.length ? ` (${errorSpans.length})` : ""}</Text>
        </Pressable>
      </>}
    </View>
    {open && <View style={{ gap: 8 }}>
      {query.error && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 13 }}>{query.error instanceof Error ? query.error.message : "Could not load the trace."}</Text>}
      {actionError && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 13 }}>{actionError}</Text>}
      {!state && !query.error && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Loading trace…</Text>}
      {state?.disabled && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Tracing is disabled on the Agency server. Ticket operations are unaffected; the server log says why (ticket trace disabled).</Text>}
      {state && !state.disabled && <>
        {!spans.length && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>No spans recorded. The trace starts with the Agency version that introduced it.</Text>}
        {!!spans.length && errorsOnly && !roots.length && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>No errors in the loaded spans.</Text>}
        {!!rows.length && <View accessibilityLabel="Trace spans" style={[s.list, { borderColor: c.border }]}>
          {rows.map(row => <RowView key={row.key} c={c} row={row} wide={wide} now={now} selected={selected}
            onSelect={k => setSelected(selected === k ? null : k)} onToggle={toggle} onLoadTrace={id => void loadTrace(id)}
            foldShown={foldShown} onFold={(k, shown) => setFoldShown(prev => { const next = new Map(prev); if (shown === undefined) next.delete(k); else next.set(k, shown); return next; })}
            details={selectedSpan && row.kind === "span" && row.key === selected ? <Details c={c} span={selectedSpan} spans={spans} now={now} link={link(selectedSpan)} actions={actions}
              onShowSpan={showSpan} onLoadTrace={id => void loadTrace(id)} loadingTrace={loadingTrace} /> : null} />)}
        </View>}
        {state.nextPageToken && <View style={[s.row, { flexWrap: "wrap", gap: 10 }]}>
          <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Showing the first {spans.length} spans, up to {clock(Math.max(...spans.map(sp => startMicros(sp))))}. Choose a shorter window to narrow it.</Text>
          <Pressable accessibilityRole="button" accessibilityLabel="Load more spans" disabled={busy === "more"} onPress={() => void loadMore()} style={[s.chip, { borderColor: c.border }]}>
            <Text style={{ color: c.foreground, fontSize: 11, fontWeight: "600" }}>{busy === "more" ? "Loading…" : "Load more"}</Text>
          </Pressable>
        </View>}
      </>}
    </View>}
  </View>;
}

// --- Rows --------------------------------------------------------------------

const indentWidth = 16;

function RowView({ c, row, wide, now, selected, onSelect, onToggle, onLoadTrace, foldShown, onFold, details }: {
  c: Colors; row: TraceRow; wide: boolean; now: number; selected: string | null; onSelect(key: string): void; onToggle(key: string, expanded: boolean): void; onLoadTrace(traceId: string): void;
  foldShown: Map<string, number>; onFold(key: string, shown: number | undefined): void; details: ReactNode;
}) {
  if (row.kind === "day") return <View style={[s.dayRow, { borderTopColor: c.border, backgroundColor: c.surface1 }]}>
    <Text style={{ color: c.foregroundMuted, fontSize: 11, fontWeight: "600" }}>{dayLabel(row.day)}</Text>
  </View>;
  if (row.kind === "more") return <View style={[s.row, s.line, { borderTopColor: c.border }]}>
    <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{row.remaining} more polls</Text>
    <Pressable accessibilityRole="button" accessibilityLabel={`Show ${Math.min(pollStep, row.remaining)} more polls`} onPress={() => onFold(row.foldKey, (foldShown.get(row.foldKey) ?? 0) + pollStep)} style={[s.chip, { borderColor: c.border }]}>
      <Text style={{ color: c.foreground, fontSize: 11, fontWeight: "600" }}>Show {Math.min(pollStep, row.remaining)} more</Text>
    </Pressable>
  </View>;
  if (row.kind === "fold") {
    const first = row.first.span, repo = attrValue(first, "agency.pull_request.repository") ?? "", number = attrValue(first, "agency.pull_request.number") ?? "";
    const label = `${row.expanded ? "Collapse" : "Expand"} ${row.count} polls of ${repo}#${number}`;
    const start = startMicros(first), end = startMicros(row.last.span);
    return <View style={[s.row, s.line, { borderTopColor: c.border }]}>
      <Text style={[s.time, { color: c.foregroundMuted }]}>{clock(start)}</Text>
      <Pressable accessibilityRole="button" accessibilityLabel={label} onPress={() => onFold(row.first.key, row.expanded ? undefined : pollStep)} style={s.chevron}>
        <Icon name={row.expanded ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
      </Pressable>
      <Icon name="CircleCheck" size={14} color={c.statusSuccess} />
      <View style={{ flex: 1, minWidth: 0 }}>
        <Text numberOfLines={1} style={{ color: c.foreground, fontSize: 12 }}>pull_request.poll ×{row.count}<Text style={{ color: c.foregroundMuted }}> · {keyDetail(first)}</Text></Text>
      </View>
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{clockShort(start)}–{clockShort(end)}</Text>
    </View>;
  }
  const { node, root, depth } = row, span = node.span, color = tone(c, span);
  const geometry = barGeometry(root, span, now, 0);
  const label = rowLabel(span, now);
  const running = isRunning(span), isSelected = selected === row.key;
  return <View style={{ borderTopWidth: 1, borderTopColor: c.border }}>
    <View style={[s.row, s.lineInner, { backgroundColor: isSelected ? c.surface2 : "transparent", flexWrap: wide ? "nowrap" : "wrap" }]}>
      <Text accessibilityHint={span.start_time} style={[s.time, { color: c.foregroundMuted }]}>{clock(startMicros(span))}</Text>
      <View style={{ width: depth * indentWidth }} />
      {row.expandable ? <Pressable accessibilityRole="button" accessibilityLabel={`${row.expanded ? "Collapse" : "Expand"} ${span.name}`} onPress={() => onToggle(row.key, row.expanded)} style={s.chevron}>
        <Icon name={row.expanded ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
      </Pressable> : <View style={s.chevron} />}
      <Icon name={running ? "CircleDashed" : span.status === "error" ? "CircleX" : span.status === "ok" ? "CircleCheck" : "Circle"} size={14} color={color} />
      <Pressable accessibilityRole="button" accessibilityLabel={label} accessibilityState={{ selected: isSelected }} onPress={() => onSelect(row.key)} style={[s.row, { flex: 1, minWidth: 0, gap: 8 }]}>
        <Text numberOfLines={1} style={{ flex: 1, minWidth: 0, color: c.foreground, fontSize: 12 }}>
          {span.name}<Text style={{ color: c.foregroundMuted }}>{keyDetail(span) ? ` · ${keyDetail(span)}` : ""}{node.orphan ? " · parent not loaded" : ""}</Text>
        </Text>
        <Text style={{ color: running ? c.accent : c.foregroundMuted, fontSize: 11, minWidth: 54, textAlign: "right" }}>{durationText(span, now)}</Text>
        {wide && <View style={[s.bar, { backgroundColor: c.surface2 }]}>
          <View style={{ position: "absolute", top: 0, bottom: 0, left: `${geometry.offset * 100}%`, width: `${Math.max(geometry.width * 100, 2)}%`, minWidth: 2, backgroundColor: color, borderRadius: 2, opacity: running ? 0.7 : 1 }} />
        </View>}
      </Pressable>
    </View>
    {node.orphan && <View style={{ paddingLeft: 12 + 88 + depth * indentWidth, paddingBottom: 6, alignItems: "flex-start" }}>
      <Pressable accessibilityRole="button" accessibilityLabel={`Load whole trace of ${span.name}`} onPress={() => onLoadTrace(span.trace_id)} style={[s.chip, { borderColor: c.border }]}>
        <Text style={{ color: c.foreground, fontSize: 11, fontWeight: "600" }}>Load whole trace</Text>
      </Pressable>
    </View>}
    {span.status === "error" && !!span.status_message && <Text selectable style={{ color: c.statusDanger, fontSize: 12, paddingLeft: 12 + 88 + depth * indentWidth, paddingBottom: 6, paddingRight: 12 }}>{span.status_message}</Text>}
    {details}
  </View>;
}

// --- Details -----------------------------------------------------------------

type Link = {
  check: ReturnType<typeof checkTarget>; review: ReturnType<typeof reviewTarget>; pullRequest: ReturnType<typeof pullRequestTarget>; url?: string; agent?: Agent;
};

function Details({ c, span, spans, now, link, actions, onShowSpan, onLoadTrace, loadingTrace }: {
  c: Colors; span: TraceSpan; spans: TraceSpan[]; now: number; link: Link; actions: TraceActions; onShowSpan(key: string): void; onLoadTrace(traceId: string): void; loadingTrace?: string;
}) {
  const start = startMicros(span), end = endMicros(span);
  const loaded = new Set(spans.map(spanKey));
  const action = (label: string, onPress: () => void, disabled = false) => <Pressable key={label} accessibilityRole="button" accessibilityLabel={label} disabled={disabled} onPress={onPress}
    style={[s.chip, { borderColor: c.border, opacity: disabled ? 0.5 : 1 }]}><Text style={{ color: c.foreground, fontSize: 11, fontWeight: "600" }}>{label}</Text></Pressable>;
  const open = (url: string) => { if (/^https?:\/\//i.test(url)) void Linking.openURL(url).catch(() => {}); };
  const mono = [s.mono, { color: c.foreground }];
  return <View accessibilityLabel="Span details" style={[s.details, { borderColor: c.border, backgroundColor: c.surface0 }]}>
    <Text selectable style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>{span.name} <Text style={{ color: c.foregroundMuted, fontWeight: "400" }}>· {span.kind} · {statusWord(span)}</Text></Text>
    {!!span.status_message && <Text selectable style={{ color: span.status === "error" ? c.statusDanger : c.foreground, fontSize: 12 }}>{span.status_message}</Text>}
    <Text selectable style={[s.mono, { color: c.foregroundMuted }]}>
      start {clock(start)} · {span.start_time}{"\n"}
      {end === undefined ? `running for ${formatDuration(spanMicros(span, now))}` : `end   ${clock(end)} · ${span.end_time}`}
    </Text>
    <Text selectable style={[s.mono, { color: c.foregroundMuted }]}>trace {span.trace_id}{"\n"}span  {span.span_id}{span.parent_span_id ? `\nparent ${span.parent_span_id}` : ""}</Text>
    <View style={{ gap: 2 }}>
      {span.attributes.map(a => <View key={a.key} style={[s.row, { alignItems: "flex-start", gap: 12 }]}>
        <Text selectable style={[s.mono, { width: 200, color: c.foregroundMuted }]}>{a.key}</Text>
        <Text selectable style={[...mono, { flex: 1, minWidth: 0 }]}>{attrText(a)}</Text>
      </View>)}
    </View>
    {!!span.events?.length && <View style={{ gap: 4 }}>
      <Text style={[s.label, { color: c.foregroundMuted }]}>EVENTS</Text>
      {span.events.map((e, i) => <Text key={i} selectable style={mono}>{localTime(e.time)} {e.name}{e.attributes?.length ? ` · ${e.attributes.map(a => `${a.key}=${attrText(a)}`).join(" ")}` : ""}</Text>)}
    </View>}
    {!!span.links?.length && <View style={{ gap: 6 }}>
      <Text style={[s.label, { color: c.foregroundMuted }]}>LINKS</Text>
      {span.links.map((l, i) => {
        const reason = l.attributes?.find(a => a.key === "agency.link.reason");
        const key = `${l.trace_id}/${l.span_id}`;
        return <View key={i} style={[s.row, { flexWrap: "wrap", gap: 8 }]}>
          <Text selectable style={mono}>{l.trace_id}/{l.span_id}{reason ? ` (${attrText(reason)})` : ""}</Text>
          {loaded.has(key) ? action("Show linked span", () => onShowSpan(key)) : action(loadingTrace === l.trace_id ? "Loading…" : "Load linked trace", () => onLoadTrace(l.trace_id), loadingTrace === l.trace_id)}
        </View>;
      })}
    </View>}
    <View style={[s.row, { flexWrap: "wrap", gap: 8 }]}>
      {link.check?.kind === "check" && (t => action("Show output", () => actions.show(t.stage, { kind: "check", attemptId: t.attemptId, index: t.index })))(link.check)}
      {link.check?.kind === "pending" && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Output appears in Checks when the attempt finishes</Text>}
      {link.review && (t => action("Show review", () => actions.show(t.stage, { kind: "review", reviewId: t.reviewId })))(link.review)}
      {link.pullRequest && (t => action("Show pull request", () => actions.show(t.stage, { kind: "pull_request" })))(link.pullRequest)}
      {link.url && (url => action("Open on GitHub", () => open(url)))(link.url)}
      {link.agent && (agent => action(actions.openAgent.canOpen(agent) ? "Open agent thread" : actions.openAgent.label(agent), () => actions.openAgent.run(agent), !actions.openAgent.canOpen(agent) || !!actions.openAgent.openingId))(link.agent)}
    </View>
  </View>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 8 },
  label: { fontSize: 11, fontWeight: "700", letterSpacing: 0.8 },
  chip: { borderWidth: 1, borderRadius: 999, paddingHorizontal: 10, paddingVertical: 3 },
  list: { borderWidth: 1, borderRadius: 10, overflow: "hidden" },
  dayRow: { paddingHorizontal: 12, paddingVertical: 4, borderTopWidth: 1 },
  line: { paddingHorizontal: 12, paddingVertical: 7, borderTopWidth: 1 },
  lineInner: { paddingHorizontal: 12, paddingVertical: 7 },
  time: { width: 82, fontFamily: "monospace", fontSize: 11 },
  chevron: { width: 18, alignItems: "center", justifyContent: "center" },
  bar: { width: 120, height: 8, borderRadius: 2, overflow: "hidden" },
  details: { margin: 10, borderWidth: 1, borderRadius: 8, padding: 12, gap: 10 },
  mono: { fontFamily: "monospace", fontSize: 11, lineHeight: 16 },
});
