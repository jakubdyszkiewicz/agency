import type { PluginSurfaceProps } from "@getpaseo/plugin/client";
import { Icon, ScrollView } from "@getpaseo/plugin/client/ui";
import type { ReactNode } from "react";
import { useEffect } from "react";
import { Modal, Platform, Pressable, StyleSheet, Text, View, useWindowDimensions } from "react-native";

type TicketKeyEvent = { key: string; preventDefault(): void; stopPropagation(): void };
declare const document: {
  addEventListener(type: "keydown", listener: (event: TicketKeyEvent) => void, capture: boolean): void;
  removeEventListener(type: "keydown", listener: (event: TicketKeyEvent) => void, capture: boolean): void;
};

export function TicketDialog({ title, open, theme, onClose, children }: {
  title: string; open: boolean; theme: PluginSurfaceProps["theme"]; onClose(): void; children: ReactNode;
}) {
  const colors = theme.colors, window = useWindowDimensions(), compact = window.width < 600;
  useEffect(() => {
    if (!open || Platform.OS !== "web") return;
    const keydown = (event: TicketKeyEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault(); event.stopPropagation(); onClose();
    };
    document.addEventListener("keydown", keydown, true);
    return () => document.removeEventListener("keydown", keydown, true);
  }, [open, onClose]);
  return <Modal visible={open} transparent animationType="none" onRequestClose={onClose}>
    <View style={[styles.backdrop, { padding: compact ? 0 : 32 }]}>
      {/* Clicking the dimmed area around the dialog closes it, like Escape. */}
      <Pressable testID="ticket-dialog-backdrop" accessible={false} onPress={onClose} style={StyleSheet.absoluteFill} />
      <View role="dialog" accessibilityLabel={title} style={[styles.dialog, {
        width: compact ? window.width : Math.min(920, window.width - 64),
        height: compact ? window.height : window.height - 64,
        borderRadius: compact ? 0 : 14, borderColor: colors.border, backgroundColor: colors.surface1,
      }]}>
        <View style={[styles.header, { borderColor: colors.border }]}>
          <View style={{ flex: 1, minWidth: 0, gap: 5 }}>
            <Text style={{ color: colors.foregroundMuted, fontSize: 11, fontWeight: "600", letterSpacing: 1 }}>TICKET DETAILS</Text>
            <Text accessibilityRole="header" style={{ color: colors.foreground, fontSize: compact ? 16 : 19, fontWeight: "600" }}>{title}</Text>
          </View>
          <Pressable accessibilityRole="button" accessibilityLabel="Close ticket" onPress={onClose}
            style={({ pressed }) => [styles.close, { backgroundColor: pressed ? colors.surface2 : "transparent" }]}>
            <Icon name="X" color={colors.foregroundMuted} size={20} />
          </Pressable>
        </View>
        <ScrollView style={{ flex: 1, minHeight: 0 }} contentContainerStyle={{ padding: compact ? 20 : 28 }}>
          {children}
        </ScrollView>
      </View>
    </View>
  </Modal>;
}

const styles = StyleSheet.create({
  backdrop: { flex: 1, backgroundColor: "rgba(0, 0, 0, 0.55)", alignItems: "center", justifyContent: "center" },
  dialog: { borderWidth: 1, overflow: "hidden" },
  header: { paddingHorizontal: 24, paddingVertical: 20, borderBottomWidth: 1, flexDirection: "row", alignItems: "center", gap: 16 },
  close: { width: 40, height: 40, borderRadius: 8, alignItems: "center", justifyContent: "center" },
});
