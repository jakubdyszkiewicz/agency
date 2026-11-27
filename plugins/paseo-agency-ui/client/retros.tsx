import { useRpc } from "@getpaseo/plugin/client";
import { Icon } from "@getpaseo/plugin/client/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { Chip, type Colors } from "./ui";
import { getRetroRequests, getRetros, relativeTime, requestRetros, retroAuthor, retroRequestState, type Ticket } from "../shared/board";

/**
 * The ticket's retros, oldest first, and the stage agents Agency asked for one when the ticket
 * was done. They describe the whole ticket, so the stage selection does not filter them.
 */
export function Retros({ c, serverUrl, ticket }: { c: Colors; serverUrl: string; ticket: Ticket }) {
  const read = useRpc(getRetros), readRequests = useRpc(getRetroRequests), ask = useRpc(requestRetros);
  const client = useQueryClient();
  const [open, setOpen] = useState(true);
  const [asking, setAsking] = useState(false);
  const [askError, setAskError] = useState("");
  const query = useQuery({
    queryKey: ["agency-retros", serverUrl, ticket.id, ticket.updated_at],
    queryFn: () => read({ serverUrl, ticketId: ticket.id }), refetchInterval: 15000, retry: false, placeholderData: previous => previous,
  });
  // Requests exist only once the ticket is done; their state changes without touching updated_at.
  const done = ticket.stage === "done" || !!ticket.terminal;
  const requestsQuery = useQuery({
    queryKey: ["agency-retro-requests", serverUrl, ticket.id, ticket.status_reason],
    queryFn: () => readRequests({ serverUrl, ticketId: ticket.id }), enabled: done, refetchInterval: 15000, retry: false, placeholderData: previous => previous,
  });
  const retros = query.data ?? [], requests = requestsQuery.data ?? [];
  const error = query.error ?? requestsQuery.error;
  if (!retros.length && !requests.length && !error) return null;
  const failed = requests.some(r => r.status === "failed");
  const askAgain = async () => {
    setAsking(true); setAskError("");
    try {
      await ask({ serverUrl, ticketId: ticket.id });
      await client.invalidateQueries({ queryKey: ["agency-retro-requests", serverUrl, ticket.id] });
    } catch (e) { setAskError(e instanceof Error ? e.message : "Could not ask for the retros."); }
    setAsking(false);
  };
  return <View accessibilityLabel="Retros" style={{ gap: 10 }}>
    <Pressable accessibilityRole="button" accessibilityLabel={open ? "Collapse retros" : "Expand retros"} accessibilityState={{ expanded: open }} onPress={() => setOpen(!open)} style={[s.row, { alignSelf: "flex-start" }]}>
      <Icon name={open ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
      <Text style={{ color: c.foregroundMuted, fontSize: 11, fontWeight: "700", letterSpacing: 0.8 }}>RETROS</Text>
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{retros.length}</Text>
    </Pressable>
    {error && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 12 }}>{error instanceof Error ? error.message : "Could not load the retros."}</Text>}
    {open && requests.length > 0 && <View accessibilityLabel="Retro requests" style={{ gap: 6 }}>
      <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Agency asked {requests.length} {requests.length === 1 ? "agent" : "agents"} for a retro:</Text>
      {requests.map(r => {
        const state = retroRequestState(r);
        return <View key={r.id} style={[s.row, { flexWrap: "wrap" }]}>
          <Text style={{ color: c.foreground, fontSize: 13 }}>the {r.agent_name} agent</Text>
          <View accessibilityLabel={r.error ? `${state.label}: ${r.error}` : state.label}><Chip c={c} label={state.label} tone={state.tone} /></View>
          {r.error && <Text selectable style={{ color: c.foregroundMuted, fontSize: 11, flexShrink: 1 }}>{r.error}</Text>}
        </View>;
      })}
      {failed && <Pressable accessibilityRole="button" accessibilityLabel={`Ask again for the retros of ticket ${ticket.id}`} disabled={asking} onPress={askAgain}
        style={[s.row, { alignSelf: "flex-start", borderWidth: 1, borderColor: c.border, borderRadius: 6, paddingHorizontal: 10, paddingVertical: 6, opacity: asking ? 0.6 : 1 }]}>
        <Icon name="RotateCw" size={13} color={c.foreground} />
        <Text style={{ color: c.foreground, fontSize: 12, fontWeight: "600" }}>{asking ? "Asking…" : "Ask again"}</Text>
      </Pressable>}
      {askError !== "" && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 12 }}>{askError}</Text>}
    </View>}
    {open && retros.map(r => <View key={r.number} style={[s.entry, { borderColor: c.border, backgroundColor: c.surface0 }]}>
      <View style={[s.row, { flexWrap: "wrap" }]}>
        <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>{r.label}</Text>
        <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{retroAuthor(r)}</Text>
        <Chip c={c} label={`stage ${r.stage}`} tone="muted" />
        <View style={{ flex: 1 }} />
        <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{relativeTime(r.created_at)}</Text>
      </View>
      <Text selectable style={{ color: c.foreground, fontSize: 13, lineHeight: 18 }}>{r.body}</Text>
    </View>)}
  </View>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 8 },
  entry: { borderWidth: 1, borderRadius: 8, padding: 12, gap: 6 },
});
