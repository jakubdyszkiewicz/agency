import { Icon } from "@getpaseo/plugin/client/ui";
import { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { Chip, type Colors } from "./ui";
import { relativeTime, retroAuthor, type ProjectRetro } from "../shared/board";

const PAGE = 20, CLAMP_LINES = 6;

function Entry({ c, retro, onOpen }: { c: Colors; retro: ProjectRetro; onOpen: (ticketId: number) => void }) {
  const [all, setAll] = useState(false);
  const long = retro.body.split("\n").length > CLAMP_LINES || retro.body.length > 400;
  return <View accessibilityLabel={`Retro ${retro.label} of ticket ${retro.ticket_id}`} style={[s.entry, { borderColor: c.border, backgroundColor: c.surface0 }]}>
    <View style={[s.row, { flexWrap: "wrap" }]}>
      <Pressable accessibilityRole="button" accessibilityLabel={`Open ticket ${retro.ticket_id}`} onPress={() => onOpen(retro.ticket_id)} style={[s.row, { flexShrink: 1 }]}>
        <Text numberOfLines={1} style={{ color: c.accent, fontSize: 13, fontWeight: "700", flexShrink: 1 }}>#{retro.ticket_id} {retro.ticket_title}</Text>
      </Pressable>
      {retro.ticket_archived && <Chip c={c} label="archived" tone="muted" />}
      <View style={{ flex: 1 }} />
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{relativeTime(retro.created_at)}</Text>
    </View>
    <View style={[s.row, { flexWrap: "wrap" }]}>
      <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>{retro.label}</Text>
      <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{retroAuthor(retro)}</Text>
      <Chip c={c} label={`stage ${retro.stage}`} tone="muted" />
    </View>
    <Text selectable numberOfLines={all ? undefined : CLAMP_LINES} style={{ color: c.foreground, fontSize: 13, lineHeight: 18 }}>{retro.body}</Text>
    {long && <Pressable accessibilityRole="button" onPress={() => setAll(!all)} style={{ alignSelf: "flex-start" }}>
      <Text style={{ color: c.accent, fontSize: 12, fontWeight: "600" }}>{all ? "Show less" : "Show all"}</Text>
    </Pressable>}
  </View>;
}

/** The body of the project's Retros section: the retros of the project, newest first. */
export function ProjectRetros({ c, retros, loading, error, filtered, onOpen }: {
  c: Colors; retros: ProjectRetro[]; loading: boolean; error: unknown; filtered: boolean; onOpen: (ticketId: number) => void;
}) {
  const [shown, setShown] = useState(PAGE);
  if (error) return <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 13 }}>{error instanceof Error ? error.message : "Could not load the retros."}</Text>;
  if (loading) return <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>Loading retros…</Text>;
  if (!retros.length) return <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>No retros{filtered ? " match your filter" : " recorded yet"}.</Text>;
  return <View style={{ gap: 8 }}>
    {retros.slice(0, shown).map(r => <Entry key={`${r.ticket_id}:${r.number}`} c={c} retro={r} onOpen={onOpen} />)}
    {retros.length > shown && <Pressable accessibilityRole="button" onPress={() => setShown(shown + PAGE)} style={{ paddingVertical: 6, alignSelf: "flex-start" }}>
      <Text style={{ color: c.accent, fontSize: 12, fontWeight: "600" }}>Show {retros.length - shown} more</Text>
    </Pressable>}
  </View>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 8 },
  entry: { borderWidth: 1, borderRadius: 8, padding: 12, gap: 6 },
});
