import { Icon, Markdown, TextInput } from "@getpaseo/plugin/client/ui";
import { useEffect, useState, type ReactNode } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { Chip, useScrollInto, type Colors } from "./ui";
import { escalatedFindings, findingStatusLabel, relativeTime, reviewTurnLabel, suggestionDecision, type Finding, type Review } from "../shared/board";

export type ReviewActions = {
  /** Key of the decision being saved, if any. */
  pending: string | null;
  decide(review: Review, findings: number[], decision: "dismiss" | "uphold", message: string): void;
};

type Tone = "muted" | "accent" | "success" | "warning" | "danger";

export function reviewTone(status: Review["status"]): Tone {
  return ({ reviewing: "accent", changes_requested: "warning", approved: "success", escalated: "danger", canceled: "muted" } as const)[status];
}

function findingTone(status: Finding["status"]): Tone {
  return ({ pending: "muted", open: "warning", reopened: "warning", fixed: "accent", disputed: "accent", resolved: "success", applied: "success", declined: "warning", dismissed: "success", escalated: "danger", upheld: "danger" } as const)[status];
}

export const reviewStatusLabels: Record<Review["status"], string> = {
  reviewing: "In review", changes_requested: "Changes requested", approved: "Approved", escalated: "Escalated", canceled: "Canceled",
};

const short = (commit: string) => commit.slice(0, 8);
const roleLabels = { stage_agent: "Stage agent", reviewer: "Reviewer", admin: "Admin" } as const;

/** The review of one stage: status, round, whose turn, commits, findings, and admin decisions. */
export function ReviewCard({ c, review, actions, history = false }: { c: Colors; review: Review; actions: ReviewActions; history?: boolean }) {
  const escalated = escalatedFindings(review);
  const tone = reviewTone(review.status);
  const toneColor = { muted: c.foregroundMuted, accent: c.accent, success: c.statusSuccess, warning: c.statusWarning, danger: c.statusDanger }[tone];
  const round = review.rounds.find(r => r.number === review.round);
  return <View accessibilityLabel={`Review ${review.reviewer} of stage ${review.stage}`} style={[s.card, { borderColor: c.border, borderLeftColor: toneColor, backgroundColor: c.surface0 }]}>
    <View style={[s.row, { flexWrap: "wrap", gap: 8 }]}>
      <Chip c={c} label={reviewStatusLabels[review.status]} tone={tone} icon={review.status === "approved" ? "CircleCheck" : review.status === "escalated" ? "Gavel" : "Eye"} />
      <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>Round {review.round}/{review.max_rounds}</Text>
      <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{review.reviewer} · {review.stage_agent} → {review.reviewer_agent}</Text>
      {review.declined_suggestions > 0 && <Chip c={c} label={`${review.declined_suggestions} declined`} tone="warning" />}
      {review.undecided_suggestions > 0 && <Chip c={c} label={`${review.undecided_suggestions} undecided`} tone="muted" />}
      <View style={{ flex: 1 }} />
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{relativeTime(review.finished_at ?? review.created_at)}</Text>
    </View>
    {review.status !== "canceled" && <Text style={{ color: c.foreground, fontSize: 13 }}>{reviewTurnLabel(review)}</Text>}
    <View style={{ gap: 3 }}>
      <Text selectable style={[s.mono, { color: c.foregroundMuted }]}>base {short(review.base_commit)} · head {short(review.head_commit)}{review.approved_commit ? ` · approved ${short(review.approved_commit)}` : ""}</Text>
      {!!review.diff_range && <Text selectable style={[s.mono, { color: c.foregroundMuted }]}>git diff {review.diff_range.split("..").map(short).join("..")}</Text>}
      {round && round.scope === "incremental" && round.changed_files.length > 0 && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Changed this round: {round.changed_files.join(", ")}</Text>}
      {!!round?.granted_by && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Extra round granted by {round.granted_by}</Text>}
    </View>
    {review.rounds.map(r => r.verdicts.filter(v => v.verdict && v.summary).map(v => <Text key={`${r.number}-${v.reviewer}`} selectable style={{ color: c.foregroundMuted, fontSize: 12, lineHeight: 17 }}>
      Round {r.number} verdict ({v.verdict?.replaceAll("_", " ")}): {v.summary}
    </Text>))}
    {escalated.length > 0 && !history && <DecisionPanel c={c} review={review} findings={escalated} actions={actions} />}
    {review.findings.length === 0 ? <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>No findings.</Text> :
      <View style={[s.list, { borderColor: c.border }]}>{review.findings.map((f, i) => <FindingRow key={f.number} c={c} review={review} finding={f} first={i === 0} actions={actions} history={history} />)}</View>}
  </View>;
}

function FindingRow({ c, review, finding, first, actions, history }: { c: Colors; review: Review; finding: Finding; first: boolean; actions: ReviewActions; history: boolean }) {
  const decided = finding.status === "escalated" && !history;
  const [open, setOpen] = useState(decided);
  const tone = findingTone(finding.status);
  const decision = suggestionDecision(finding);
  const location = finding.file ? `${finding.file}${finding.line ? `:${finding.line}` : ""}` : "";
  return <View style={{ borderTopWidth: first ? 0 : 1, borderTopColor: c.border }}>
    <Pressable accessibilityRole="button" accessibilityLabel={`Finding F${finding.number}: ${finding.title} (${findingStatusLabel(finding)})`} accessibilityState={{ expanded: open }} onPress={() => setOpen(!open)}
      style={({ hovered }: { pressed: boolean; hovered?: boolean }) => [s.row, s.findingHead, { backgroundColor: hovered ? c.surface2 : "transparent" }]}>
      <Icon name={open ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
      <Text style={{ color: c.foregroundMuted, fontSize: 12, fontWeight: "700" }}>F{finding.number}</Text>
      <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
        <Text numberOfLines={open ? undefined : 1} style={{ color: c.foreground, fontSize: 13, fontWeight: "600" }}>{finding.title}</Text>
        {!!location && <Text numberOfLines={1} style={[s.mono, { color: c.foregroundMuted }]}>{location}</Text>}
        {!open && !!decision?.reason && <Text numberOfLines={1} style={{ color: c.foregroundMuted, fontSize: 12 }}>{decision.decision === "declined" ? "Declined" : "Applied"}: {decision.reason}</Text>}
      </View>
      <Chip c={c} label={finding.severity} tone={finding.severity === "blocking" ? "danger" : "muted"} />
      <Chip c={c} label={findingStatusLabel(finding)} tone={finding.severity === "suggestion" && finding.status === "open" ? "muted" : tone} />
    </Pressable>
    {open && <View style={s.findingBody}>
      {!!finding.body && <Markdown>{finding.body}</Markdown>}
      {finding.comments.filter(m => !(m.action === "open" && !m.message)).map(m => <View key={m.id} style={[s.comment, { borderLeftColor: c.border }]}>
        <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>
          <Text style={{ fontWeight: "700", color: c.foreground }}>{roleLabels[m.role]}</Text> · {m.action === "comment" ? "commented" : m.action} · round {m.round}{m.commit ? ` · ${short(m.commit)}` : ""} · {relativeTime(m.created_at)}
        </Text>
        {!!m.message && <Text selectable style={{ color: c.foreground, fontSize: 13, lineHeight: 18 }}>{m.message}</Text>}
      </View>)}
      {decided && <DecisionRow c={c} review={review} finding={finding} actions={actions} />}
    </View>}
  </View>;
}

function MessageInput({ c, label, value, onChange }: { c: Colors; label: string; value: string; onChange(value: string): void }) {
  // The server limits messages to 20000 UTF-8 bytes; 6000 UTF-16 units always fit,
  // so "decide all" cannot fail partway through on a long message.
  return <TextInput accessibilityLabel={label} placeholder="Optional message for the agents" placeholderTextColor={c.foregroundMuted} value={value} onChangeText={onChange}
    maxLength={6000} multiline style={[s.input, { color: c.foreground, backgroundColor: c.surface1, borderColor: c.border }]} />;
}

function DecisionButtons({ c, label, pending, disabled, onDecide }: { c: Colors; label: string; pending: boolean; disabled: boolean; onDecide(decision: "dismiss" | "uphold"): void }) {
  return <View style={[s.row, { gap: 8, flexWrap: "wrap" }]}>
    <DecisionButton c={c} label={pending ? "Saving…" : `Dismiss ${label}`} a11y={`Dismiss ${label}`} icon="Check" disabled={disabled} onPress={() => onDecide("dismiss")} />
    <DecisionButton c={c} label={`Uphold ${label}`} a11y={`Uphold ${label}`} icon="Gavel" disabled={disabled} onPress={() => onDecide("uphold")} />
  </View>;
}

function DecisionButton({ c, label, a11y, icon, disabled, onPress }: { c: Colors; label: string; a11y: string; icon: string; disabled: boolean; onPress(): void }) {
  return <Pressable accessibilityRole="button" accessibilityLabel={a11y} accessibilityState={{ disabled }} disabled={disabled} onPress={onPress}
    style={({ pressed }) => [s.decision, { backgroundColor: c.surface1, borderColor: c.border, opacity: disabled ? 0.5 : pressed ? 0.75 : 1 }]}>
    <Icon name={icon} size={14} color={c.foreground} />
    <Text style={{ color: c.foreground, fontSize: 12, fontWeight: "700" }}>{label}</Text>
  </Pressable>;
}

/** Dismiss or uphold one escalated finding. */
function DecisionRow({ c, review, finding, actions }: { c: Colors; review: Review; finding: Finding; actions: ReviewActions }) {
  const [message, setMessage] = useState("");
  const key = `${review.id}:F${finding.number}`;
  return <View style={[s.decisionBox, { borderColor: c.statusDanger }]}>
    <Text style={{ color: c.foreground, fontSize: 12, fontWeight: "700" }}>Your decision on F{finding.number}</Text>
    <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Dismiss closes the finding. Uphold keeps it: the stage agent must fix it in one more round.</Text>
    <MessageInput c={c} label={`Message for F${finding.number}`} value={message} onChange={setMessage} />
    <DecisionButtons c={c} label={`F${finding.number}`} pending={actions.pending === key} disabled={!!actions.pending}
      onDecide={decision => actions.decide(review, [finding.number], decision, message)} />
  </View>;
}

/** The same decision for every escalated finding at once. */
function DecisionPanel({ c, review, findings, actions }: { c: Colors; review: Review; findings: Finding[]; actions: ReviewActions }) {
  const [message, setMessage] = useState("");
  const key = `${review.id}:all`;
  return <View style={[s.decisionBox, { borderColor: c.statusDanger }]}>
    <View style={[s.row, { gap: 8 }]}>
      <Icon name="Gavel" size={16} color={c.statusDanger} />
      <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>{findings.length} escalated {findings.length === 1 ? "finding needs" : "findings need"} your decision</Text>
    </View>
    <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>The agents could not agree within {review.max_rounds} rounds. Decide each finding below, or all at once.</Text>
    <MessageInput c={c} label="Message for all escalated findings" value={message} onChange={setMessage} />
    <DecisionButtons c={c} label="all" pending={actions.pending === key} disabled={!!actions.pending}
      onDecide={decision => actions.decide(review, findings.map(f => f.number), decision, message)} />
  </View>;
}

/** Earlier and canceled reviews of the same stage, collapsed by default. */
export function ReviewHistory({ c, reviews, actions, title, children, focus }: {
  c: Colors; reviews: Review[]; actions: ReviewActions; title: string; children?: ReactNode;
  /** A review to open and scroll to, from a trace link; `seq` repeats the scroll. */
  focus?: { reviewId: string; seq: number };
}) {
  const focused = reviews.some(r => r.id === focus?.reviewId);
  const [open, setOpen] = useState(focused);
  useEffect(() => { if (focused) setOpen(true); }, [focused, focus?.seq]);
  if (!reviews.length) return null;
  return <View style={{ gap: 10 }}>
    <Pressable accessibilityRole="button" accessibilityLabel={title} accessibilityState={{ expanded: open }} onPress={() => setOpen(!open)} style={[s.row, { gap: 6, alignSelf: "flex-start" }]}>
      <Icon name={open ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
      <Text style={[s.heading, { color: c.foregroundMuted }]}>{title.toUpperCase()}</Text>
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{reviews.length}</Text>
    </Pressable>
    {open && <View style={{ gap: 12 }}>{reviews.map(review => <HistoryEntry key={review.id} c={c} review={review} actions={actions} seq={focus?.reviewId === review.id ? focus.seq : undefined} />)}{children}</View>}
  </View>;
}

function HistoryEntry({ c, review, actions, seq }: { c: Colors; review: Review; actions: ReviewActions; seq?: number }) {
  const ref = useScrollInto(seq !== undefined, seq ?? 0);
  return <View ref={ref} style={{ gap: 4 }}>
    <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Stage {review.stage}</Text>
    <ReviewCard c={c} review={review} actions={actions} history />
  </View>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 10 },
  heading: { fontSize: 11, fontWeight: "700", letterSpacing: 0.8 },
  card: { borderWidth: 1, borderLeftWidth: 4, borderRadius: 10, padding: 14, gap: 10 },
  mono: { fontFamily: "monospace", fontSize: 12, lineHeight: 17 },
  list: { borderWidth: 1, borderRadius: 10, overflow: "hidden" },
  findingHead: { paddingHorizontal: 12, paddingVertical: 10 },
  findingBody: { paddingHorizontal: 14, paddingBottom: 12, gap: 10 },
  comment: { borderLeftWidth: 2, paddingLeft: 10, gap: 3 },
  decisionBox: { borderWidth: 1, borderRadius: 8, padding: 12, gap: 8 },
  decision: { flexDirection: "row", alignItems: "center", gap: 6, borderWidth: 1, borderRadius: 8, paddingHorizontal: 12, minHeight: 34 },
  input: { minHeight: 38, borderWidth: 1, borderRadius: 8, paddingHorizontal: 10, paddingVertical: 8, fontSize: 13 },
});
