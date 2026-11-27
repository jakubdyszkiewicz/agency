import type { PluginSurfaceProps } from "@getpaseo/plugin/client";
import { Icon, ScrollView } from "@getpaseo/plugin/client/ui";
import type { ReactNode } from "react";
import { Modal, Pressable, StyleSheet, Text, View, useWindowDimensions } from "react-native";
import { useOverlayKeys } from "./keys";
import { SafeArea } from "./ui";

export function TicketDialog({ title, header, open, theme, onClose, children }: {
  /** Accessible dialog name. */ title: string; header?: ReactNode; open: boolean; theme: PluginSurfaceProps["theme"]; onClose(): void; children: ReactNode;
}) {
  const colors = theme.colors, window = useWindowDimensions(), compact = window.width < 600;
  useOverlayKeys(key => { if (key !== "Escape") return false; onClose(); return true; }, open);
  return <Modal visible={open} transparent animationType="none" onRequestClose={onClose}>
    <View style={[styles.backdrop, { padding: compact ? 0 : 32 }]}>
      {/* Clicking the dimmed area around the dialog closes it, like Escape. */}
      <Pressable testID="ticket-dialog-backdrop" accessible={false} onPress={onClose} style={StyleSheet.absoluteFill} />
      {/* Full screen on phones, so keep the header clear of the status bar. */}
      <SafeArea role="dialog" accessibilityLabel={title} style={[styles.dialog, {
        width: compact ? window.width : Math.min(1120, window.width - 64),
        height: compact ? window.height : window.height - 64,
        borderRadius: compact ? 0 : 14, borderColor: colors.border, backgroundColor: colors.surface1,
      }]}>
        <View style={[styles.header, { borderColor: colors.border, paddingHorizontal: compact ? 20 : 28 }]}>
          {header ?? <Text accessibilityRole="header" style={{ flex: 1, color: colors.foreground, fontSize: compact ? 16 : 19, fontWeight: "600" }}>{title}</Text>}
          <Pressable accessibilityRole="button" accessibilityLabel="Close ticket" onPress={onClose}
            style={({ pressed }) => [styles.close, { alignSelf: "flex-start", backgroundColor: pressed ? colors.surface2 : "transparent" }]}>
            <Icon name="X" color={colors.foregroundMuted} size={20} />
          </Pressable>
        </View>
        <ScrollView style={{ flex: 1, minHeight: 0 }} contentContainerStyle={{ padding: compact ? 20 : 28 }}>
          {children}
        </ScrollView>
      </SafeArea>
    </View>
  </Modal>;
}

const styles = StyleSheet.create({
  backdrop: { flex: 1, backgroundColor: "rgba(0, 0, 0, 0.55)", alignItems: "center", justifyContent: "center" },
  dialog: { borderWidth: 1, overflow: "hidden" },
  header: { paddingHorizontal: 24, paddingVertical: 20, borderBottomWidth: 1, flexDirection: "row", alignItems: "center", gap: 16 },
  close: { width: 40, height: 40, borderRadius: 8, alignItems: "center", justifyContent: "center" },
});
