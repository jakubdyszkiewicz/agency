import { useRpc } from "@getpaseo/plugin/client";
import { Icon } from "@getpaseo/plugin/client/ui";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { Chip, type Colors } from "./ui";
import { getRetros, relativeTime, retroAuthor, type Ticket } from "../shared/board";

/** The ticket's retros, oldest first. They describe the whole ticket, so the stage selection does not filter them. */
export function Retros({ c, serverUrl, ticket }: { c: Colors; serverUrl: string; ticket: Ticket }) {
  const read = useRpc(getRetros);
  const [open, setOpen] = useState(true);
  const query = useQuery({
    queryKey: ["awf-retros", serverUrl, ticket.id, ticket.updated_at],
    queryFn: () => read({ serverUrl, ticketId: ticket.id }), refetchInterval: 15000, retry: false, placeholderData: previous => previous,
  });
  const retros = query.data ?? [];
  if (!retros.length && !query.error) return null;
  return <View accessibilityLabel="Retros" style={{ gap: 10 }}>
    <Pressable accessibilityRole="button" accessibilityLabel={open ? "Collapse retros" : "Expand retros"} accessibilityState={{ expanded: open }} onPress={() => setOpen(!open)} style={[s.row, { alignSelf: "flex-start" }]}>
      <Icon name={open ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
      <Text style={{ color: c.foregroundMuted, fontSize: 11, fontWeight: "700", letterSpacing: 0.8 }}>RETROS</Text>
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{retros.length}</Text>
    </Pressable>
    {query.error && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 12 }}>{query.error instanceof Error ? query.error.message : "Could not load the retros."}</Text>}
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
