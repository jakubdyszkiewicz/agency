import { Icon, TextInput } from "@getpaseo/plugin/client/ui";
import { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { Chip, type Colors } from "./ui";
import { leadStatus, type LeadState, type Question } from "../shared/board";

export type LeadActions = {
  /** Which action is being saved, if any. */
  pending: "start" | "replace" | "stop" | null;
  start(replace: boolean): void;
  stop(): void;
  openThread(): void;
  /** Whether the lead's Paseo host is connected, and why not. */
  canOpen: boolean;
  openLabel: string;
};

function LeadButton({ c, label, a11y, icon, onPress, disabled, primary }: { c: Colors; label: string; a11y: string; icon: string; onPress(): void; disabled?: boolean; primary?: boolean }) {
  const fg = primary ? c.accentForeground : c.foreground;
  return <Pressable accessibilityRole="button" accessibilityLabel={a11y} accessibilityState={{ disabled: !!disabled }} disabled={disabled} onPress={onPress}
    style={({ pressed }) => [s.button, { backgroundColor: primary ? c.accent : c.surface1, borderColor: primary ? c.accent : c.border, opacity: disabled ? 0.5 : pressed ? 0.75 : 1 }]}>
    <Icon name={icon} size={14} color={fg} />
    <Text style={{ color: fg, fontSize: 13, fontWeight: "600" }}>{label}</Text>
  </Pressable>;
}

/** Lead status and actions in a project's header. Shown only for projects that configure spec.lead. */
export function LeadBar({ c, lead, actions }: { c: Colors; lead: LeadState | undefined; actions: LeadActions }) {
  const status = leadStatus(lead);
  const busy = !!actions.pending;
  const session = lead?.session;
  return <View accessibilityLabel="Project lead" style={[s.bar, { borderColor: c.border, backgroundColor: c.surface1 }]}>
    <View style={[s.row, { flex: 1, minWidth: 180, gap: 8 }]}>
      <Icon name="Compass" size={16} color={c.accent} />
      <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>Project lead</Text>
      <Chip c={c} label={actions.pending === "stop" ? "Stopping…" : actions.pending ? "Starting…" : status.label} tone={status.tone} />
    </View>
    <View style={[s.row, { gap: 8, flexWrap: "wrap" }]}>
      {session && status.running && <LeadButton c={c} label="Open lead thread" a11y="Open lead thread" icon="MessageSquare" disabled={!status.canOpen || !actions.canOpen || busy} onPress={actions.openThread} />}
      {session && status.running && !actions.canOpen && status.canOpen && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{actions.openLabel}</Text>}
      {!session && <LeadButton c={c} label={actions.pending === "start" ? "Starting lead…" : "Start lead"} a11y="Start lead" icon="Play" primary disabled={busy} onPress={() => actions.start(false)} />}
      {session && <LeadButton c={c} label={actions.pending === "replace" ? "Replacing…" : "Replace lead"} a11y="Replace lead" icon="RefreshCw" primary={status.tone === "danger"} disabled={busy} onPress={() => actions.start(true)} />}
      {session && <LeadButton c={c} label={actions.pending === "stop" ? "Stopping…" : "Stop lead"} a11y="Stop lead" icon="Square" disabled={busy} onPress={actions.stop} />}
    </View>
  </View>;
}

/** An admin's answer to a question: escalated, or open while no lead is running. Open questions can be overridden too. */
export function AnswerForm({ c, question, pending, onAnswer }: { c: Colors; question: Question; pending: boolean; onAnswer(body: string): void }) {
  const [body, setBody] = useState("");
  return <View accessibilityLabel={`Answer ${question.label}`} style={[s.form, { borderColor: c.border, backgroundColor: c.surface0 }]}>
    <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{question.label} from the {question.agent_name} agent{question.status === "open" ? " is open with the lead; answering overrides it" : ""}:</Text>
    <Text selectable style={{ color: c.foreground, fontSize: 13, lineHeight: 18 }}>{question.body}</Text>
    {!!question.escalation && <Text selectable style={{ color: c.statusWarning, fontSize: 12 }}>{question.escalated_by ? `Escalated by the lead: ${question.escalation}` : question.escalation}</Text>}
    <TextInput accessibilityLabel={`Answer to ${question.label}`} placeholder="Your answer" placeholderTextColor={c.foregroundMuted} value={body} onChangeText={setBody} editable={!pending}
      multiline maxLength={8000} style={[s.input, { color: c.foreground, backgroundColor: c.surface1, borderColor: c.border }]} />
    <View style={[s.row, { justifyContent: "flex-end" }]}>
      <LeadButton c={c} label={pending ? "Sending…" : "Answer"} a11y={`Send answer to ${question.label}`} icon="Send" primary disabled={pending || !body.trim()} onPress={() => { onAnswer(body.trim()); setBody(""); }} />
    </View>
  </View>;
}

/** An admin's message to the ticket's worker, optionally steering into its running turn. */
export function MessageForm({ c, pending, onSend }: { c: Colors; pending: boolean; onSend(body: string, interrupt: boolean): void }) {
  const [body, setBody] = useState(""), [interrupt, setInterrupt] = useState(false);
  return <View accessibilityLabel="Message the worker" style={[s.form, { borderColor: c.border, backgroundColor: c.surface0 }]}>
    <TextInput accessibilityLabel="Message to the worker" placeholder="Message the worker. Agency records it and delivers it to the current agent." placeholderTextColor={c.foregroundMuted} value={body} onChangeText={setBody} editable={!pending}
      multiline maxLength={8000} style={[s.input, { color: c.foreground, backgroundColor: c.surface1, borderColor: c.border }]} />
    <View style={[s.row, { justifyContent: "space-between", flexWrap: "wrap" }]}>
      <Pressable accessibilityRole="checkbox" accessibilityLabel="Interrupt the worker's running turn" accessibilityState={{ checked: interrupt }} onPress={() => setInterrupt(!interrupt)} style={[s.row, { gap: 6 }]}>
        <Icon name={interrupt ? "SquareCheck" : "Square"} size={15} color={interrupt ? c.accent : c.foregroundMuted} />
        <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Interrupt the running turn</Text>
      </Pressable>
      <LeadButton c={c} label={pending ? "Sending…" : "Send message"} a11y="Send message to the worker" icon="Send" primary disabled={pending || !body.trim()} onPress={() => { onSend(body.trim(), interrupt); setBody(""); setInterrupt(false); }} />
    </View>
  </View>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 10 },
  bar: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", gap: 12, borderWidth: 1, borderRadius: 10, paddingHorizontal: 12, paddingVertical: 8 },
  button: { flexDirection: "row", alignItems: "center", gap: 6, borderWidth: 1, borderRadius: 8, paddingHorizontal: 12, minHeight: 34 },
  form: { borderWidth: 1, borderRadius: 8, padding: 12, gap: 8 },
  input: { minHeight: 40, borderWidth: 1, borderRadius: 8, paddingHorizontal: 10, paddingVertical: 8, fontSize: 13 },
});
