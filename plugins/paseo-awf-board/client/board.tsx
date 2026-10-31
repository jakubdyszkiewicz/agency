import type { PluginScreenProps, PluginSurfaceProps, PluginWorkspacePanelProps, SettingsState } from "@getpaseo/plugin/client";
import { getPaseoClient, useHosts, useRpc, useSettings } from "@getpaseo/plugin/client";
import { Icon, Markdown, Modal, ScrollView, TextInput } from "@getpaseo/plugin/client/ui";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";
import { agentLinkState, boardGroups, getBoard, preferences, type Ticket } from "../shared/board";

type BoardProps = Pick<PluginSurfaceProps, "theme" | "layout" | "host" | "navigation">;
type ReadySettings = Extract<SettingsState<typeof preferences.schema>, { status: "ready" }>;

function errorMessage(error: unknown): string {
  // Paseo RPC errors expose their user-facing message separately from protocol diagnostics.
  const message = error && typeof error === "object" && "userMessage" in error && typeof error.userMessage === "string"
    ? error.userMessage : error instanceof Error ? error.message : "Could not read the board.";
  return message.replace(/^Request failed:\s*/, "");
}

export function BoardScreen(props: PluginScreenProps) { return <Board {...props} />; }
export function BoardPanel(props: PluginWorkspacePanelProps) { return <Board {...props} />; }

function Board(props: BoardProps) {
  const settings = useSettings(preferences), c = props.theme.colors;
  if (settings.status !== "ready") return <View style={[s.center, { backgroundColor: c.surface0 }]}>
    {settings.status === "loading" ? <ActivityIndicator color={c.accent} /> : <>
      <Text style={{ color: c.statusDanger }}>Could not load the saved server connection: {settings.error}</Text>
      <Pressable accessibilityRole="button" onPress={() => void settings.reload()}><Text style={{ color: c.accent }}>Retry</Text></Pressable>
    </>}
  </View>;
  return <ConnectedBoard key={props.host.id} {...props} settings={settings} />;
}

function ConnectedBoard({ theme, layout, host, navigation, settings }: BoardProps & { settings: ReadySettings }) {
  const c = theme.colors, serverUrl = settings.values.serverUrl;
  const readBoard = useRpc(getBoard);
  const hosts = useHosts();
  const [agentError, setAgentError] = useState<string | null>(null);
  const [openingId, setOpeningId] = useState<number | null>(null);
  const [draftUrl, setDraftUrl] = useState(serverUrl);
  const [project, setProject] = useState("");
  const [workflow, setWorkflow] = useState("");
  const [search, setSearch] = useState("");
  const [selectedId, setSelectedId] = useState<number | null>(null);
  useEffect(() => { setDraftUrl(serverUrl); setProject(""); setWorkflow(""); setSelectedId(null); setAgentError(null); }, [serverUrl]);
  const board = useQuery({
    queryKey: ["awf-board", host.id, serverUrl], queryFn: () => readBoard({ serverUrl }),
    refetchInterval: 5000, staleTime: 2000, retry: false,
  });
  const groups = board.data ? boardGroups(board.data, project, workflow, search) : [];
  const visible = groups.flatMap(group => group.tickets);
  const completed = visible.filter(ticket => ticket.terminal).length;
  const backlog = visible.filter(ticket => ticket.stage === "backlog").length;
  const selected = board.data?.tickets.find(ticket => ticket.id === selectedId);
  const workflows = [...new Set(board.data?.projects.filter(p => !project || p.metadata.project === project).flatMap(p => Object.keys(p.spec.workflows)) ?? [])].sort();
  const input = [s.input, { color: c.foreground, backgroundColor: c.surface2, borderColor: c.border }];

  function button(label: string, onPress: () => void, active = false, disabled = false) {
    return <Pressable key={label} accessibilityRole="button" accessibilityLabel={label} accessibilityState={{ disabled, selected: active }} disabled={disabled}
      onPress={onPress} style={({ pressed }) => [s.button, { backgroundColor: active ? c.accent : c.surface2, borderColor: active ? c.accent : c.border, opacity: disabled ? 0.5 : pressed ? 0.7 : 1 }]}>
      <Text style={{ color: active ? c.accentForeground : c.foreground, fontSize: 13, fontWeight: "600" }}>{label}</Text>
    </Pressable>;
  }
  function connect() {
    const next = draftUrl.trim().replace(/\/+$/, "");
    if (!next) return;
    if (next === serverUrl) { void board.refetch(); return; }
    void settings.save({ serverUrl: next }, settings.revision);
  }

  async function openAgent(ticket: Ticket) {
    if (!ticket.agent || !navigation?.openAgent || openingId !== null) return;
    setOpeningId(ticket.id); setAgentError(null);
    try {
      // Resolve the saved agent on its exact host before asking Paseo to navigate.
      const result = await getPaseoClient(ticket.agent.host_id).agents.ref(ticket.agent.agent_id).refresh();
      if (!result) throw new Error("The saved agent is no longer available on its Paseo host.");
      navigation.openAgent({ agentId: ticket.agent.agent_id, serverId: ticket.agent.host_id });
      setSelectedId(null);
    } catch (error) {
      setAgentError(`Could not open the agent thread for ticket #${ticket.id}. ${errorMessage(error)}`);
    } finally { setOpeningId(null); }
  }

  function agentControl(ticket: Ticket) {
    const link = agentLinkState(ticket.agent, hosts, !!navigation?.openAgent);
    return <View style={{ gap: 6 }}>
      {ticket.agent && <Text selectable style={{ color: c.foregroundMuted, fontSize: 11 }}>Paseo · {ticket.agent.agent_id.slice(0, 8)}</Text>}
      {ticket.agent ? <Pressable accessibilityRole="button" accessibilityLabel={`Open agent thread for ticket ${ticket.id}`} accessibilityState={{ disabled: !link.canOpen || openingId !== null }}
        disabled={!link.canOpen || openingId !== null} onPress={event => { event.stopPropagation(); void openAgent(ticket); }}
        style={[s.button, { borderColor: c.border, backgroundColor: c.surface2, opacity: link.canOpen ? 1 : 0.6 }]}>
        <Text style={{ color: link.canOpen ? c.accent : c.foregroundMuted, fontSize: 13, fontWeight: "600" }}>{openingId === ticket.id ? "Opening…" : link.label}</Text>
      </Pressable> : <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{link.label}</Text>}
    </View>;
  }

  return <View style={[s.root, { backgroundColor: c.surface0 }]}>
    <View style={[s.header, { padding: layout.compact ? 16 : 24, borderBottomColor: c.border }]}>
      <View style={[s.row, { justifyContent: "space-between" }]}>
        <View style={{ gap: 5 }}>
          <Text style={{ color: c.foreground, fontSize: 28, fontWeight: "700" }}>AWF Board</Text>
          <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>Projects, workflows and tickets</Text>
        </View>
        <View style={s.row}><Icon name="Eye" size={15} color={c.foregroundMuted} /><Text style={{ color: c.foregroundMuted, fontSize: 12 }}>View only</Text></View>
      </View>
      <View style={{ gap: 7 }}>
        <Text style={[s.label, { color: c.foregroundMuted }]}>AWF SERVER · CONNECTED FROM {host.label}</Text>
        <View style={[s.row, { flexWrap: "wrap" }]}>
          <TextInput accessibilityLabel="AWF server URL" placeholder="http://127.0.0.1:8080" placeholderTextColor={c.foregroundMuted}
            autoCapitalize="none" autoCorrect={false} value={draftUrl} onChangeText={setDraftUrl} onSubmitEditing={connect} style={[input, { flex: 1, minWidth: 200 }]} />
          {button(settings.saving ? "Connecting…" : "Connect", connect, true, settings.saving || !draftUrl.trim())}
          {button("Refresh", () => void board.refetch(), false, board.isFetching)}
        </View>
      </View>
      {(agentError || settings.saveError || board.error) && <View accessibilityRole="alert" style={[s.notice, { borderColor: c.statusDanger, backgroundColor: c.surface1 }]}>
        <Text style={{ color: c.statusDanger }}>{agentError ?? settings.saveError ?? errorMessage(board.error)}</Text>
        {board.error && board.data && <Text style={{ color: c.foregroundMuted }}>Showing the last snapshot. Refresh to retry.</Text>}
      </View>}
      <View style={[s.row, { flexWrap: "wrap", justifyContent: "space-between" }]}>
        <View style={s.row}>
          <Text style={{ color: c.foreground, fontWeight: "600" }}>{visible.length} tickets</Text>
          <Text style={{ color: c.foregroundMuted }}>{backlog} backlog</Text>
          <Text style={{ color: c.foregroundMuted }}>{visible.length - completed - backlog} active</Text>
          <Text style={{ color: c.statusSuccess }}>{completed} done</Text>
        </View>
        <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{board.isFetching ? "Refreshing…" : board.dataUpdatedAt ? `Updated ${new Date(board.dataUpdatedAt).toLocaleTimeString()} · Every 5s` : "Waiting for server"}</Text>
      </View>
      <TextInput accessibilityLabel="Search tickets" placeholder="Search by title, description, or ticket ID…" placeholderTextColor={c.foregroundMuted} value={search} onChangeText={setSearch} style={input} />
      <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={s.row}>
        {button("All projects", () => { setProject(""); setWorkflow(""); }, !project)}
        {board.data?.projects.map(p => button(p.metadata.project, () => { setProject(p.metadata.project); setWorkflow(""); }, project === p.metadata.project))}
        {board.data?.tickets.some(t => !t.project) && button("Unassigned", () => { setProject("@unassigned"); setWorkflow(""); }, project === "@unassigned")}
      </ScrollView>
      {workflows.length > 0 && <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={s.row}>
        {button("All workflows", () => setWorkflow(""), !workflow)}
        {workflows.map(name => button(name, () => setWorkflow(name), workflow === name))}
      </ScrollView>}
    </View>
    {board.isPending ? <View style={s.center}><ActivityIndicator color={c.accent} /><Text style={{ color: c.foregroundMuted }}>Connecting to AWF…</Text></View> :
      <ScrollView style={{ flex: 1, minHeight: 0 }} contentContainerStyle={{ padding: layout.compact ? 16 : 24, gap: 28 }}>
        {groups.length === 0 && !board.error && <View style={[s.notice, { borderColor: c.border, backgroundColor: c.surface1 }]}>
          <Text style={{ color: c.foreground, fontWeight: "600" }}>No matching workflows or tickets</Text>
          <Text style={{ color: c.foregroundMuted }}>Apply a project workflow and create tickets through awf, or adjust your filters.</Text>
        </View>}
        {groups.map(group => <View key={group.key} style={{ gap: 12 }}>
          <View style={s.row}><Text style={{ color: c.foregroundMuted, fontSize: 13 }}>{group.project}</Text>
            {!!group.workflow && <Text style={{ color: c.foreground, fontSize: 17, fontWeight: "600" }}>/ {group.workflow}</Text>}
            <Text style={{ color: c.foregroundMuted }}>{group.tickets.length}</Text>
          </View>
          <ScrollView horizontal showsHorizontalScrollIndicator contentContainerStyle={{ gap: 14, paddingBottom: 8 }}>
            {group.stages.map(stage => {
              const tickets = group.tickets.filter(t => group.key === "@unassigned" || t.stage === stage.name);
              return <View key={stage.name} style={[s.column, { width: layout.compact ? 260 : 300, backgroundColor: c.surface1, borderColor: c.border }]}>
                <View style={[s.row, { padding: 14, borderBottomWidth: 1, borderBottomColor: c.border }]}>
                  <View style={{ width: 7, height: 7, borderRadius: 4, backgroundColor: stage.terminal ? c.statusSuccess : c.accent }} />
                  <Text style={{ color: c.foreground, fontWeight: "600", flex: 1 }}>{stage.name}</Text>
                  <Text style={{ color: c.foregroundMuted }}>{tickets.length}</Text>
                </View>
                <View style={{ gap: 10, padding: 10 }}>
                  {tickets.length === 0 && <Text style={{ color: c.foregroundMuted, padding: 12, fontSize: 13 }}>No tickets</Text>}
                  {tickets.map(ticket => <Pressable key={ticket.id} accessibilityRole="button" accessibilityLabel={`Open ticket ${ticket.id}: ${ticket.title}`} onPress={() => setSelectedId(ticket.id)}
                    style={({ pressed }) => [s.card, { backgroundColor: pressed ? c.surface2 : c.surface0, borderColor: c.border }]}>
                    <View style={[s.row, { justifyContent: "space-between" }]}><Text style={{ color: c.foregroundMuted, fontSize: 12 }}>#{ticket.id}</Text>
                      {ticket.terminal && <Icon name="CircleCheck" size={15} color={c.statusSuccess} />}</View>
                    <Text style={{ color: c.foreground, fontSize: 15, fontWeight: "600", lineHeight: 21 }}>{ticket.title}</Text>
                    {!!ticket.description && <Text numberOfLines={3} style={{ color: c.foregroundMuted, lineHeight: 19, fontSize: 13 }}>{ticket.description}</Text>}
                    <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Updated {new Date(ticket.updated_at).toLocaleString()}</Text>
                    {agentControl(ticket)}
                  </Pressable>)}
                </View>
              </View>;
            })}
          </ScrollView>
        </View>)}
      </ScrollView>}
    <Modal title={selected ? `#${selected.id} ${selected.title}` : "Ticket"} open={!!selected} onOpenChange={open => { if (!open) setSelectedId(null); }}>
      <Modal.Content>
        {selected && <View style={{ gap: 18 }}>
          <Text selectable style={{ color: c.foregroundMuted }}>{selected.project ?? "Unassigned"} / {selected.workflow ?? "No workflow"} / {selected.stage ?? "No stage"}</Text>
          {agentControl(selected)}
          <View style={{ gap: 6 }}><Text style={[s.label, { color: c.foregroundMuted }]}>DESCRIPTION</Text><Markdown>{selected.description || "No description."}</Markdown></View>
          {!!selected.prompt && <View style={{ gap: 6 }}><Text style={[s.label, { color: c.foregroundMuted }]}>STAGE INSTRUCTIONS</Text><Markdown>{selected.prompt}</Markdown></View>}
          <Text style={{ color: selected.terminal ? c.statusSuccess : c.foregroundMuted }}>{selected.terminal ? "Terminal stage" : `Next stages: ${selected.next_stages?.join(", ") || "None defined"}`}</Text>
          <Text selectable style={{ color: c.foregroundMuted, fontSize: 12 }}>Created {new Date(selected.created_at).toLocaleString()}{"\n"}Updated {new Date(selected.updated_at).toLocaleString()}</Text>
        </View>}
      </Modal.Content>
    </Modal>
  </View>;
}

const s = StyleSheet.create({
  root: { flex: 1, minHeight: 0 }, center: { flex: 1, padding: 24, gap: 12, alignItems: "center", justifyContent: "center" },
  header: { gap: 16, borderBottomWidth: 1 }, row: { flexDirection: "row", alignItems: "center", gap: 10 },
  label: { fontSize: 11, fontWeight: "600", letterSpacing: 1 },
  input: { minHeight: 40, borderWidth: 1, borderRadius: 8, paddingHorizontal: 12, paddingVertical: 10, fontSize: 13 },
  button: { borderWidth: 1, borderRadius: 8, paddingHorizontal: 13, paddingVertical: 10, alignItems: "center", justifyContent: "center" },
  notice: { padding: 14, gap: 7, borderWidth: 1, borderRadius: 8 },
  column: { borderWidth: 1, borderRadius: 10, minHeight: 240, alignSelf: "flex-start", overflow: "hidden" },
  card: { borderWidth: 1, borderRadius: 8, padding: 14, gap: 9 },
});
