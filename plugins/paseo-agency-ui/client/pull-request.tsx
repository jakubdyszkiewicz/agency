import { Icon, TextInput } from "@getpaseo/plugin/client/ui";
import { useRpc } from "@getpaseo/plugin/client";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Linking, Pressable, StyleSheet, Text, View } from "react-native";
import { Chip, type Colors } from "./ui";
import { checksBadge, getPullRequestDetail, openItemsLabel, relativeTime, type PullRequestItem, type PullRequestSummary } from "../shared/board";

export type PullRequestActions = {
  /** Which action is being saved, if any. */
  pending: "resume" | "move_on" | null;
  resume(pr: PullRequestSummary, rounds: number | undefined, message: string): void;
  moveOn(): void;
};

type Tone = "muted" | "accent" | "success" | "warning" | "danger";
const toneColor = (c: Colors, tone: Tone) => ({ muted: c.foregroundMuted, accent: c.accent, success: c.statusSuccess, warning: c.statusWarning, danger: c.statusDanger })[tone];

export const pullRequestStatusLabels: Record<PullRequestSummary["status"], string> = {
  watching: "Watching", escalated: "Escalated", closed: "Closed without merging", merged: "Merged", abandoned: "Moved on", failed: "Cannot reach GitHub",
};
export function pullRequestTone(pr: PullRequestSummary): Tone {
  if (pr.status === "merged") return "success";
  if (pr.status === "escalated" || pr.status === "failed") return "danger";
  if (pr.status === "closed") return "warning";
  if (pr.status === "abandoned") return "muted";
  return pr.ready ? "success" : "accent";
}
const conditionLabels = { conflict: "Merge conflict", behind: "Behind the base branch", head_moved: "Branch moved during the round" } as const;
const open = (url: string) => { if (/^https?:\/\//i.test(url)) void Linking.openURL(url).catch(() => {}); };

export function LinkText({ c, url, children, size = 13 }: { c: Colors; url?: string; children: string; size?: number }) {
  if (!url) return <Text style={{ color: c.foreground, fontSize: size }}>{children}</Text>;
  return <Pressable accessibilityRole="link" accessibilityLabel={children} onPress={event => { event.stopPropagation(); open(url); }}>
    <Text style={{ color: c.accent, fontSize: size, fontWeight: "600", textDecorationLine: "underline" }}>{children}</Text>
  </Pressable>;
}

/** PR number, CI progress, open items and readiness on a card of a ticket in a pull request stage. */
export function PullRequestChips({ c, card }: { c: Colors; card: { number: number; url: string; checks: { label: string; tone: "danger" | "success" | "muted" } | null; items: string | null; ready: boolean } }) {
  return <View style={[s.row, { gap: 6, flexWrap: "wrap", flexShrink: 1, minWidth: 0 }]}>
    <Pressable accessibilityRole="link" accessibilityLabel={`Open pull request ${card.number}`} onPress={event => { event.stopPropagation(); open(card.url); }}>
      <Chip c={c} label={`PR #${card.number}`} tone="accent" icon="GitPullRequest" />
    </Pressable>
    {card.checks && <Chip c={c} label={card.checks.label} tone={card.checks.tone} />}
    {card.items && <Chip c={c} label={card.items} tone="warning" />}
    {card.ready && <Chip c={c} label="Ready to merge" tone="success" icon="CircleCheck" />}
  </View>;
}

function ItemRow({ c, item, first }: { c: Colors; item: PullRequestItem; first: boolean }) {
  const tone: Tone = item.status === "open" ? "warning" : item.status === "resolved" ? "success" : "muted";
  const where = item.path ? `${item.path}${item.line ? `:${item.line}` : ""}` : "";
  return <View style={[s.listRow, { borderTopWidth: first ? 0 : 1, borderTopColor: c.border, gap: 3 }]}>
    <View style={[s.row, { gap: 8 }]}>
      <Text style={{ color: c.foregroundMuted, fontSize: 12, fontWeight: "700" }}>{item.label}</Text>
      <LinkText c={c} url={item.url}>{item.kind === "thread" ? "Review thread" : item.kind === "comment" ? "Comment" : "Failed check"}</LinkText>
      {!!item.author && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{item.author}</Text>}
      <View style={{ flex: 1 }} />
      <Chip c={c} label={item.status} tone={tone} />
    </View>
    {!!where && <Text numberOfLines={1} style={[s.mono, { color: c.foregroundMuted }]}>{where}</Text>}
    {!!item.excerpt && <Text selectable numberOfLines={3} style={{ color: c.foregroundMuted, fontSize: 12, lineHeight: 17 }}>{item.excerpt}</Text>}
  </View>;
}

const checkTone = (status: string, conclusion?: string): { icon: string; tone: Tone } => {
  if (status !== "completed") return { icon: "CircleDashed", tone: "muted" };
  if (conclusion === "success" || conclusion === "neutral" || conclusion === "skipped") return { icon: "CircleCheck", tone: "success" };
  return { icon: "CircleX", tone: "danger" };
};

/** Status, checks, conditions, items and rounds of a stage's pull request, with admin actions. */
export function PullRequestPanel({ c, serverUrl, summary, actions, canResume, canMoveOn }: {
  c: Colors; serverUrl: string; summary: PullRequestSummary; actions: PullRequestActions; canResume: boolean; canMoveOn: boolean;
}) {
  const detail = useRpc(getPullRequestDetail);
  const query = useQuery({
    queryKey: ["agency-pull-request", serverUrl, summary.ticket_id, summary.id, summary.status, summary.round, summary.checks.passed, summary.checks.failed, summary.checks.pending, summary.open_items],
    queryFn: () => detail({ serverUrl, ticketId: summary.ticket_id, watchId: summary.id }),
    refetchInterval: 5000, retry: false, placeholderData: previous => previous,
  });
  const pr = query.data;
  const tone = pullRequestTone(summary), color = toneColor(c, tone);
  const checks = checksBadge(summary);
  const items = summary.items ?? [], conditions = summary.conditions ?? [];
  const checkRuns = pr?.check_runs ?? [], rounds = pr?.rounds ?? [];
  const live = summary.status === "watching" || summary.status === "escalated" || summary.status === "failed";
  return <View accessibilityLabel={`Pull request ${summary.number}`} style={[s.card, { borderColor: c.border, borderLeftColor: color, backgroundColor: c.surface0 }]}>
    <View style={[s.row, { flexWrap: "wrap", gap: 8 }]}>
      <Chip c={c} label={pullRequestStatusLabels[summary.status]} tone={tone} icon="GitPullRequest" />
      <LinkText c={c} url={summary.url}>{`${summary.repository}#${summary.number}`}</LinkText>
      {live && <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>Round {summary.round}/{summary.max_rounds}{summary.round_open ? " · agent working" : ""}</Text>}
      {summary.ready && summary.status === "watching" && <Chip c={c} label="Ready to merge" tone="success" icon="CircleCheck" />}
      {checks && <Chip c={c} label={checks.label} tone={checks.tone} />}
    </View>
    <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{summary.head_branch} → {summary.base_branch}{summary.agent_login ? ` · opened as ${summary.agent_login}` : ""}</Text>
    {!!summary.escalation && <Text selectable style={{ color: c.statusDanger, fontSize: 13 }}>{summary.escalation}</Text>}
    {!!summary.poll_error && <Text selectable style={{ color: c.statusDanger, fontSize: 13 }}>{summary.poll_error}</Text>}
    {!!summary.warning && <Text selectable style={{ color: c.statusWarning, fontSize: 13 }}>{summary.warning}</Text>}
    {summary.status === "merged" && <Text selectable style={{ color: c.statusSuccess, fontSize: 13 }}>Merged{summary.merged_by ? ` by ${summary.merged_by}` : ""}{summary.merge_commit ? ` as ${summary.merge_commit.slice(0, 8)}` : ""}.</Text>}
    {conditions.length > 0 && <View style={[s.row, { gap: 6, flexWrap: "wrap" }]}>{conditions.map(k => <Chip key={k} c={c} label={conditionLabels[k]} tone="warning" icon="TriangleAlert" />)}</View>}
    {query.error && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 12 }}>{query.error instanceof Error ? query.error.message : "Could not load the pull request."}</Text>}
    {(canResume || canMoveOn) && <AdminActions c={c} summary={summary} actions={actions} canResume={canResume} canMoveOn={canMoveOn} />}
    {checkRuns.length > 0 && <View style={{ gap: 6 }}>
      <Text style={[s.heading, { color: c.foregroundMuted }]}>CHECKS</Text>
      <View style={[s.list, { borderColor: c.border }]}>{checkRuns.map((run, i) => {
        const k = checkTone(run.status, run.conclusion);
        return <View key={`${run.name}-${i}`} style={[s.row, s.listRow, { borderTopWidth: i ? 1 : 0, borderTopColor: c.border }]}>
          <Icon name={k.icon} size={15} color={toneColor(c, k.tone)} />
          <View style={{ flex: 1, minWidth: 0 }}><LinkText c={c} url={run.url}>{run.name}</LinkText></View>
          <Text style={{ color: toneColor(c, k.tone), fontSize: 12 }}>{run.status === "completed" ? run.conclusion ?? "completed" : run.status.replaceAll("_", " ")}</Text>
        </View>;
      })}</View>
    </View>}
    <View style={{ gap: 6 }}>
      <Text style={[s.heading, { color: c.foregroundMuted }]}>ITEMS{openItemsLabel(items) ? ` · ${openItemsLabel(items)} open` : ""}</Text>
      {items.length === 0 ? <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Nothing needs the agent right now.</Text>
        : <View style={[s.list, { borderColor: c.border }]}>{items.map((item, i) => <ItemRow key={item.label} c={c} item={item} first={i === 0} />)}</View>}
    </View>
    {rounds.length > 0 && <View style={{ gap: 6 }}>
      <Text style={[s.heading, { color: c.foregroundMuted }]}>ROUNDS</Text>
      {[...rounds].reverse().map(r => <Text key={r.number} selectable style={{ color: c.foregroundMuted, fontSize: 12, lineHeight: 17 }}>
        Round {r.number}: {r.submitted_at ? `submitted ${relativeTime(r.submitted_at)}` : `opened ${relativeTime(r.opened_at)}, in progress`}
        {(r.items ?? []).length ? ` · ${(r.items ?? []).join(", ")}` : ""}{r.granted_by ? ` · extra rounds granted by ${r.granted_by}` : ""}{r.message ? ` · “${r.message}”` : ""}
      </Text>)}
    </View>}
  </View>;
}

/** Resume (with optional rounds and message) and Move on. */
function AdminActions({ c, summary, actions, canResume, canMoveOn }: { c: Colors; summary: PullRequestSummary; actions: PullRequestActions; canResume: boolean; canMoveOn: boolean }) {
  const [rounds, setRounds] = useState(""), [message, setMessage] = useState("");
  const closed = summary.status === "closed";
  const count = rounds.trim() === "" ? undefined : Number(rounds);
  const invalid = count !== undefined && (!Number.isInteger(count) || count < 1 || count > 1000);
  const busy = !!actions.pending;
  return <View style={[s.admin, { borderColor: c.border }]}>
    <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>{closed ? "The pull request was closed without merging" : "The pull request needs your decision"}</Text>
    <Text style={{ color: c.foregroundMuted, fontSize: 12, lineHeight: 17 }}>{closed
      ? "Reopen it on GitHub to continue the watch, resume to have the agent open a new pull request, or move the ticket on if the change landed another way."
      : "Fix the cause (or answer the reviewer on GitHub), then resume to let the agent continue."}</Text>
    {canResume && <>
      {!closed && <TextInput accessibilityLabel="Extra rounds" placeholder="Extra rounds (optional)" placeholderTextColor={c.foregroundMuted} value={rounds} onChangeText={setRounds}
        keyboardType="number-pad" style={[s.input, { color: c.foreground, backgroundColor: c.surface1, borderColor: invalid ? c.statusDanger : c.border }]} />}
      <TextInput accessibilityLabel="Resume message" placeholder={closed ? "What should the agent do in the new pull request?" : "Optional message for the agent"} placeholderTextColor={c.foregroundMuted}
        value={message} onChangeText={setMessage} maxLength={6000} multiline style={[s.input, { color: c.foreground, backgroundColor: c.surface1, borderColor: c.border }]} />
    </>}
    <View style={[s.row, { gap: 8, flexWrap: "wrap" }]}>
      {canResume && <ActionButton c={c} label={actions.pending === "resume" ? "Saving…" : closed ? "Resume with a new PR" : "Resume"} a11y="Resume pull request" icon="Play" primary
        disabled={busy || (!closed && invalid)} onPress={() => actions.resume(summary, closed ? undefined : count, message)} />}
      {canMoveOn && <ActionButton c={c} label={actions.pending === "move_on" ? "Moving on…" : "Move on"} a11y="Move ticket on without merging" icon="SkipForward" disabled={busy} onPress={actions.moveOn} />}
    </View>
  </View>;
}

/** Move on for a PR stage in which the agent never opened a pull request. */
export function MoveOnPanel({ c, actions }: { c: Colors; actions: PullRequestActions }) {
  return <View style={[s.admin, { borderColor: c.border }]}>
    <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>No pull request is being watched</Text>
    <Text style={{ color: c.foregroundMuted, fontSize: 12, lineHeight: 17 }}>The agent has not opened a pull request. If the change landed another way, move the ticket on to the next stage.</Text>
    <ActionButton c={c} label={actions.pending === "move_on" ? "Moving on…" : "Move on"} a11y="Move ticket on without merging" icon="SkipForward" disabled={!!actions.pending} onPress={actions.moveOn} />
  </View>;
}

function ActionButton({ c, label, a11y, icon, onPress, disabled, primary }: { c: Colors; label: string; a11y: string; icon: string; onPress(): void; disabled?: boolean; primary?: boolean }) {
  const fg = primary ? c.accentForeground : c.foreground;
  return <Pressable accessibilityRole="button" accessibilityLabel={a11y} accessibilityState={{ disabled: !!disabled }} disabled={disabled} onPress={onPress}
    style={({ pressed }) => [s.button, { backgroundColor: primary ? c.accent : c.surface1, borderColor: primary ? c.accent : c.border, opacity: disabled ? 0.5 : pressed ? 0.75 : 1 }]}>
    <Icon name={icon} size={14} color={fg} />
    <Text style={{ color: fg, fontSize: 13, fontWeight: "700" }}>{label}</Text>
  </Pressable>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 10 },
  card: { borderWidth: 1, borderLeftWidth: 4, borderRadius: 10, padding: 14, gap: 10 },
  heading: { fontSize: 11, fontWeight: "700", letterSpacing: 0.8 },
  list: { borderWidth: 1, borderRadius: 10, overflow: "hidden" },
  listRow: { paddingHorizontal: 12, paddingVertical: 9 },
  mono: { fontFamily: "monospace", fontSize: 12, lineHeight: 17 },
  admin: { borderWidth: 1, borderRadius: 8, padding: 12, gap: 8 },
  input: { minHeight: 36, borderWidth: 1, borderRadius: 8, paddingHorizontal: 10, paddingVertical: 8, fontSize: 13 },
  button: { flexDirection: "row", alignItems: "center", gap: 6, borderWidth: 1, borderRadius: 8, paddingHorizontal: 12, minHeight: 36 },
});
