import type { PluginSurfaceProps } from "@getpaseo/plugin/client";
import { Icon } from "@getpaseo/plugin/client/ui";
import { useState } from "react";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";

export type Colors = PluginSurfaceProps["theme"]["colors"];

/** Small reusable pieces that only depend on theme colors. */
export function Chip({ c, label, tone = "muted", icon }: { c: Colors; label: string; tone?: "muted" | "accent" | "success" | "warning" | "danger"; icon?: string }) {
  const color = { muted: c.foregroundMuted, accent: c.accent, success: c.statusSuccess, warning: c.statusWarning, danger: c.statusDanger }[tone];
  return <View style={[s.chip, { borderColor: tone === "muted" ? c.border : color, backgroundColor: c.surface1 }]}>
    {icon && <Icon name={icon} size={12} color={color} />}
    <Text numberOfLines={1} style={{ color, fontSize: 11, fontWeight: "600" }}>{label}</Text>
  </View>;
}

export function StagePipeline({ c, stages, current, terminal, inline }: { c: Colors; stages: string[]; current?: string; terminal?: boolean; inline?: boolean }) {
  const index = stages.indexOf(current ?? "");
  const bar = <View style={{ flexDirection: "row", gap: 3, width: inline ? 110 : undefined }}>
    {stages.map((stage, i) => <View key={stage} accessibilityLabel={stage}
      style={{ flex: 1, height: 5, borderRadius: 3, backgroundColor: terminal ? c.statusSuccess : i <= index ? c.accent : c.surface2, opacity: !terminal && i < index ? 0.4 : 1 }} />)}
  </View>;
  const name = <Text numberOfLines={1} style={{ color: c.foreground, fontSize: inline ? 12 : 11, fontWeight: "600", flexShrink: 1 }}>{current ?? "No stage"}</Text>;
  if (!stages.length) return name;
  return inline ? <View style={{ flexDirection: "row", alignItems: "center", gap: 10 }}>{bar}{name}</View> : <View style={{ gap: 6 }}>{bar}{name}</View>;
}

/** Compact icon action for list rows; its label appears as a tooltip on hover. */
export function IconAction({ c, icon, label, a11y, onPress, disabled, busy, primary }: {
  c: Colors; icon: string; label: string; a11y: string; onPress(): void; disabled?: boolean; busy?: boolean; primary?: boolean;
}) {
  const [hovered, setHovered] = useState(false);
  const color = primary ? c.accentForeground : c.foreground;
  return <View style={{ position: "relative" }}>
    <Pressable accessibilityRole="button" accessibilityLabel={a11y} accessibilityState={{ disabled: !!disabled, busy: !!busy }} disabled={disabled}
      onHoverIn={() => setHovered(true)} onHoverOut={() => setHovered(false)}
      onPress={event => { event.stopPropagation(); onPress(); }}
      style={({ pressed }) => [s.iconAction, { backgroundColor: primary ? c.accent : hovered ? c.surface2 : "transparent", borderColor: primary ? c.accent : c.border, opacity: disabled && !busy ? 0.45 : pressed ? 0.7 : 1 }]}>
      {busy ? <ActivityIndicator size="small" color={color} /> : <Icon name={icon} size={15} color={color} />}
    </Pressable>
    {hovered && <View pointerEvents="none" style={[s.tooltip, { backgroundColor: c.foreground }]}>
      <Text numberOfLines={1} style={{ color: c.surface0, fontSize: 11, fontWeight: "600" }}>{label}</Text>
    </View>}
  </View>;
}

const s = StyleSheet.create({
  chip: { flexDirection: "row", alignItems: "center", gap: 4, borderWidth: 1, borderRadius: 999, paddingHorizontal: 8, paddingVertical: 2 },
  iconAction: { width: 30, height: 30, borderWidth: 1, borderRadius: 7, alignItems: "center", justifyContent: "center" },
  tooltip: { position: "absolute", bottom: 36, right: 0, zIndex: 30, borderRadius: 6, paddingHorizontal: 8, paddingVertical: 4 },
});
