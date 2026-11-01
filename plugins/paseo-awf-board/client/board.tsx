import { Attachments, AttachmentViewer, type Attachment } from "./attachments";
import { TicketDialog } from "./ticket-dialog";
import type { PluginScreenProps, PluginSurfaceProps, PluginWorkspacePanelProps, SettingsState } from "@getpaseo/plugin/client";
import { getPaseoClient, useHosts, useRpc, useSettings } from "@getpaseo/plugin/client";
import { Icon, Markdown, Modal, ScrollView, TextInput } from "@getpaseo/plugin/client/ui";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";
import { acceptStage, archiveTicket, agentLinkState, boardGroups, canDispatch, createTicket, dispatchTicket, getBoard, preferences, type Ticket } from "../shared/board";

type BoardProps = Pick<PluginSurfaceProps, "theme" | "layout" | "host" | "navigation">;
type ReadySettings = Extract<SettingsState<typeof preferences.schema>, { status: "ready" }>;

function errorMessage(error: unknown): string {
  // Paseo RPC errors expose their user-facing message separately from protocol diagnostics.
  const message = error && typeof error === "object" && "userMessage" in error && typeof error.userMessage === "string"
    ? error.userMessage : error instanceof Error ? error.message : "The request failed. Refresh the board to check its latest state.";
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
  return <ConnectedBoard key={`${props.host.id}:${settings.values.serverUrl}`} {...props} settings={settings} />;
}

function ConnectedBoard({ theme, layout, host, navigation, settings }: BoardProps & { settings: ReadySettings }) {
  const c = theme.colors, serverUrl = settings.values.serverUrl;
  const readBoard = useRpc(getBoard);
  const create = useRpc(createTicket), dispatch = useRpc(dispatchTicket), queryClient = useQueryClient();
  const accept = useRpc(acceptStage);
  const archive = useRpc(archiveTicket);
  const [includeArchived, setIncludeArchived] = useState(false);
  const [archiveError, setArchiveError] = useState<string | null>(null);
  const archiveGuard = useRef(false);
  const [acceptError, setAcceptError] = useState<{ id: number; message: string } | null>(null);
  const acceptGuard = useRef(false);
  const hosts = useHosts();
  const [agentError, setAgentError] = useState<string | null>(null);
  const [openingId, setOpeningId] = useState<number | null>(null);
  const [draftUrl, setDraftUrl] = useState(serverUrl);
  const [project, setProject] = useState("");
  const [workflow, setWorkflow] = useState("");
  const [search, setSearch] = useState("");
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [previewAttachment, setPreviewAttachment] = useState<Attachment | null>(null);
  const [creating, setCreating] = useState(false);
  const [createProject, setCreateProject] = useState("");
  const [createWorkflow, setCreateWorkflow] = useState("");
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [notice, setNotice] = useState<string | null>(null);
  const [dispatchError, setDispatchError] = useState<string | null>(null);
  const [showSettings, setShowSettings] = useState(false);
  const [awfExecutable, setAwfExecutable] = useState(settings.values.awfExecutable);
  const [base, setBase] = useState(settings.values.base);
  const createGuard = useRef(false), dispatchGuard = useRef(false);
  useEffect(() => { setDraftUrl(serverUrl); setProject(""); setWorkflow(""); setSelectedId(null); setAgentError(null); }, [serverUrl]);
  const queryKey = ["awf-board", host.id, serverUrl, includeArchived];
  const board = useQuery({
    queryKey, queryFn: () => readBoard({ serverUrl, includeArchived }),
    refetchInterval: 5000, staleTime: 2000, retry: false,
  });
  const creation = useMutation({ mutationFn: create, retry: false });
  const dispatching = useMutation({ mutationFn: dispatch, retry: false });
  const accepting = useMutation({ mutationFn: accept, retry: false });
  const archiving = useMutation({ mutationFn: archive, retry: false });
  const groups = board.data ? boardGroups(board.data, project, workflow, search) : [];
  const visible = groups.flatMap(group => group.tickets);
  const archived = visible.filter(ticket => !!ticket.archived_at).length;
  const completed = visible.filter(ticket => ticket.terminal && !ticket.archived_at).length;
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
    void settings.save({ ...settings.values, serverUrl: next }, settings.revision);
  }

  function newTicket() {
    const initial = board.data?.projects.find(p => p.metadata.project === project) ?? board.data?.projects[0];
    if (!initial) return;
    setCreateProject(initial.metadata.project);
    setCreateWorkflow(workflow && initial.spec.workflows[workflow] ? workflow : Object.keys(initial.spec.workflows).sort()[0] ?? "");
    setTitle(""); setDescription(""); creation.reset(); setSelectedId(null); setCreating(true);
  }

  async function submitTicket() {
    if (createGuard.current || !title.trim() || !createProject || !createWorkflow) return;
    createGuard.current = true;
    try {
      const ticket = await creation.mutateAsync({ serverUrl, project: createProject, workflow: createWorkflow, title: title.trim(), description });
      queryClient.setQueryData<typeof board.data>(queryKey, snapshot => snapshot ? { ...snapshot, tickets: [...snapshot.tickets.filter(t => t.id !== ticket.id), ticket] } : snapshot);
      setProject(createProject); setWorkflow(createWorkflow); setSearch(""); setCreating(false); setSelectedId(ticket.id);
      setNotice(`Ticket #${ticket.id} created in ${ticket.stage}.`);
      void board.refetch();
    } catch { /* Keep the draft and show the mutation error in the form. */ }
    finally { createGuard.current = false; }
  }

  async function dispatchAgent(ticket: Ticket) {
    if (dispatchGuard.current || !board.data || !canDispatch(ticket, board.data.projects)) return;
    dispatchGuard.current = true; setDispatchError(null); setNotice(null);
    try {
      await dispatching.mutateAsync({ serverUrl, ticketId: ticket.id });
      setNotice(`Agent started for ticket #${ticket.id}. Open its thread to follow progress.`);
    } catch (error) {
      setDispatchError(`Could not dispatch ticket #${ticket.id}. ${errorMessage(error)}`);
    } finally { await board.refetch(); dispatchGuard.current = false; }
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

  async function archiveCompletedTicket(ticket: Ticket) {
    if (archiveGuard.current || !ticket.terminal || ticket.archived_at) return;
    archiveGuard.current = true; setArchiveError(null); setNotice(null);
    try {
      const receipt = await archiving.mutateAsync({ serverUrl, ticketId: ticket.id });
      queryClient.setQueryData<typeof board.data>(queryKey, snapshot => snapshot ? { ...snapshot, tickets: includeArchived ? snapshot.tickets.map(t => t.id === ticket.id ? receipt.ticket : t) : snapshot.tickets.filter(t => t.id !== ticket.id) } : snapshot);
      setSelectedId(null);
      const workspace = receipt.workspace_archive;
      setNotice(`Ticket #${ticket.id} archived. ${workspace.status === "archived" ? "Its Paseo workspace was archived." : workspace.status === "not_active" ? "The workspace is already archived or was not found; the ticket is archived." : ""}`);
      if (workspace.error) setArchiveError(workspace.error);
    } catch (error) { setArchiveError(`Could not confirm archive for ticket #${ticket.id}. ${errorMessage(error)}`); }
    finally { await board.refetch(); archiveGuard.current = false; }
  }

  function archiveControl(ticket: Ticket) {
    if (ticket.archived_at) return <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Archived {new Date(ticket.archived_at).toLocaleString()}</Text>;
    if (!ticket.terminal) return null;
    return <Pressable accessibilityRole="button" accessibilityLabel={`Archive ticket ${ticket.id}`} disabled={archiving.isPending}
      accessibilityState={{ disabled: archiving.isPending }} onPress={event => { event.stopPropagation(); void archiveCompletedTicket(ticket); }}
      style={[s.button, { borderColor: c.border, backgroundColor: c.surface2, opacity: archiving.isPending ? 0.5 : 1 }]}>
      <Text style={{ color: c.foregroundMuted, fontSize: 13, fontWeight: "600" }}>{archiving.isPending && archiving.variables?.ticketId === ticket.id ? "Archiving…" : "Archive ticket"}</Text>
    </Pressable>;
  }

  async function acceptTicket(ticket: Ticket, approvalId: string) {
    if (acceptGuard.current) return;
    acceptGuard.current = true; setAcceptError(null); setNotice(null);
    try {
      const receipt = await accepting.mutateAsync({ serverUrl, ticketId: ticket.id, approvalId });
      queryClient.setQueryData<typeof board.data>(queryKey, snapshot => snapshot ? { ...snapshot, tickets: snapshot.tickets.map(t => t.id === ticket.id ? { ...t, human_gates: t.human_gates?.map(g => g.id === approvalId ? receipt.approval : g) } : t) } : snapshot);
      setNotice(`Stage accepted for ticket #${ticket.id}. ${receipt.approval.wakeup?.status === "not_applicable" ? "No agent is assigned; transition manually." : "The assigned agent will be notified to retry the transition."}`);
    } catch (error) {
      setAcceptError({ id: ticket.id, message: `Could not confirm acceptance for ticket #${ticket.id}. ${errorMessage(error)}` });
    } finally { await board.refetch(); acceptGuard.current = false; }
  }

  function handoffControl(ticket: Ticket) {
    if (!ticket.handoff || ticket.handoff.status === "sent") return null;
    const h=ticket.handoff;
    return <View style={{gap:4}}>
      <Text style={{color:h.status==="failed"?c.statusDanger:c.foregroundMuted,fontSize:12}}>
        Handoff {h.from_agent} → {h.to_agent}: {h.status}
      </Text>
      {h.error && <Text style={{color:c.foregroundMuted,fontSize:12}}>{h.error}</Text>}
      {h.status==="failed" && <Text selectable style={{color:c.foregroundMuted,fontSize:12}}>
        Handoff {h.id} · {h.attempts} attempts{"\n"}Retry: awf ticket transition --to {ticket.stage} {ticket.id}
      </Text>}
    </View>;
  }

  function humanControl(ticket: Ticket) {
    if (!ticket.human_gates?.length && acceptError?.id !== ticket.id) return null;
    return <View style={{ gap: 8 }}>
      {ticket.human_gates?.map(gate => <View key={gate.id} style={[s.notice, { borderColor: gate.status === "pending" ? c.accent : c.statusSuccess, backgroundColor: c.surface1 }]}>
        <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "600" }}>{gate.status === "pending" ? "Waiting for your acceptance" : "Stage accepted"}</Text>
        <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{gate.stage} → {gate.to} · {gate.name}</Text>
        {gate.status === "accepted" && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Wake-up: {gate.wakeup?.status?.replaceAll("_", " ") ?? "not queued"}</Text>}
        {!!gate.wakeup?.error && <Text style={{ color: c.statusDanger, fontSize: 12 }}>{gate.wakeup.error}</Text>}
        {(gate.status === "pending" || gate.wakeup?.status === "failed") && <Pressable accessibilityRole="button"
          accessibilityLabel={`${gate.status === "pending" ? "Accept stage" : "Retry wake-up"} for ticket ${ticket.id}`}
          accessibilityState={{ disabled: accepting.isPending }} disabled={accepting.isPending}
          onPress={event => { event.stopPropagation(); void acceptTicket(ticket, gate.id); }}
          style={[s.button, { borderColor: c.accent, backgroundColor: c.accent, opacity: accepting.isPending ? 0.5 : 1 }]}>
          <Text style={{ color: c.accentForeground, fontSize: 13, fontWeight: "600" }}>{accepting.isPending && accepting.variables?.approvalId === gate.id ? "Saving acceptance…" : gate.status === "pending" ? "Accept stage" : "Retry wake-up"}</Text>
        </Pressable>}
      </View>)}
      {acceptError?.id === ticket.id && <Text accessibilityRole="alert" style={{ color: c.statusDanger }}>{acceptError.message}</Text>}
    </View>;
  }

  function agentControl(ticket: Ticket) {
    const link = agentLinkState(ticket.agent, hosts, !!navigation?.openAgent);
    return <View style={{ gap: 6 }}>
      {ticket.agent && <Text selectable style={{ color: c.foregroundMuted, fontSize: 11 }}>{ticket.agent.name ?? "Paseo"} · {ticket.agent.agent_id.slice(0, 8)}</Text>}
      {ticket.agent ? <Pressable accessibilityRole="button" accessibilityLabel={`Open agent thread for ticket ${ticket.id}`} accessibilityState={{ disabled: !link.canOpen || openingId !== null }}
        disabled={!link.canOpen || openingId !== null} onPress={event => { event.stopPropagation(); void openAgent(ticket); }}
        style={[s.button, { borderColor: c.border, backgroundColor: c.surface2, opacity: link.canOpen ? 1 : 0.6 }]}>
        <Text style={{ color: link.canOpen ? c.accent : c.foregroundMuted, fontSize: 13, fontWeight: "600" }}>{openingId === ticket.id ? "Opening…" : link.label}</Text>
      </Pressable> : ticket.stage === "backlog" && ticket.project ? <>
        <Pressable accessibilityRole="button" accessibilityLabel={`Dispatch agent for ticket ${ticket.id}`}
          accessibilityState={{ disabled: dispatching.isPending || !board.data || !canDispatch(ticket, board.data.projects) }}
          disabled={dispatching.isPending || !board.data || !canDispatch(ticket, board.data.projects)}
          onPress={event => { event.stopPropagation(); void dispatchAgent(ticket); }}
          style={[s.button, { borderColor: c.accent, backgroundColor: c.accent, opacity: dispatching.isPending || !board.data || !canDispatch(ticket, board.data.projects) ? 0.5 : 1 }]}>
          <Text style={{ color: c.accentForeground, fontSize: 13, fontWeight: "600" }}>{dispatching.isPending && dispatching.variables?.ticketId === ticket.id ? "Starting agent…" : "Dispatch agent"}</Text>
        </Pressable>
        {board.data && !canDispatch(ticket, board.data.projects) && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Configure the Paseo project in this workflow to dispatch an agent.</Text>}
      </> : <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{link.label}</Text>}
    </View>;
  }

  return <View style={[s.root, { backgroundColor: c.surface0 }]}>
    <View style={[s.header, { padding: layout.compact ? 16 : 24, borderBottomColor: c.border }]}>
      <View style={[s.row, { justifyContent: "space-between" }]}>
        <View style={{ gap: 5 }}>
          <Text style={{ color: c.foreground, fontSize: 28, fontWeight: "700" }}>AWF Board</Text>
          <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>Projects, workflows and tickets</Text>
        </View>
        {button("New ticket", newTicket, true, !board.data?.projects.length || !!board.error)}
      </View>
      <View style={{ gap: 7 }}>
        <Text style={[s.label, { color: c.foregroundMuted }]}>AWF SERVER · CONNECTED FROM {host.label}</Text>
        <View style={[s.row, { flexWrap: "wrap" }]}>
          <TextInput accessibilityLabel="AWF server URL" placeholder="http://127.0.0.1:8080" placeholderTextColor={c.foregroundMuted}
            autoCapitalize="none" autoCorrect={false} value={draftUrl} onChangeText={setDraftUrl} onSubmitEditing={connect} style={[input, { flex: 1, minWidth: 200 }]} />
          {button(settings.saving ? "Connecting…" : "Connect", connect, true, settings.saving || !draftUrl.trim())}
          {button("Refresh", () => void board.refetch(), false, board.isFetching)}
          {button(includeArchived ? "Hide archived" : "Show archived", () => { setIncludeArchived(!includeArchived); setSelectedId(null); }, includeArchived)}
          {button("Dispatch settings", () => { setAwfExecutable(settings.values.awfExecutable); setBase(settings.values.base); setShowSettings(true); })}
        </View>
      </View>
      {(agentError || archiveError || acceptError || dispatchError || settings.saveError || board.error) && <View accessibilityRole="alert" style={[s.notice, { borderColor: c.statusDanger, backgroundColor: c.surface1 }]}>
        <Text style={{ color: c.statusDanger }}>{agentError ?? archiveError ?? acceptError?.message ?? dispatchError ?? settings.saveError ?? errorMessage(board.error)}</Text>
        {board.error && board.data && <Text style={{ color: c.foregroundMuted }}>Showing the last snapshot. Refresh to retry.</Text>}
      </View>}
      {!!notice && <View accessibilityRole="alert" style={[s.notice, { borderColor: c.statusSuccess, backgroundColor: c.surface1 }]}>
        <Text style={{ color: c.statusSuccess }}>{notice}</Text>
      </View>}
      <View style={[s.row, { flexWrap: "wrap", justifyContent: "space-between" }]}>
        <View style={s.row}>
          <Text style={{ color: c.foreground, fontWeight: "600" }}>{visible.length} tickets</Text>
          <Text style={{ color: c.foregroundMuted }}>{backlog} backlog</Text>
          <Text style={{ color: c.foregroundMuted }}>{visible.length - completed - backlog - archived} active</Text>
          <Text style={{ color: c.statusSuccess }}>{completed} done</Text>
          {includeArchived && <Text style={{ color: c.foregroundMuted }}>{archived} archived</Text>}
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
          <Text style={{ color: c.foregroundMuted }}>Apply a project workflow to AWF, create a ticket, or adjust your filters.</Text>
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
                    {handoffControl(ticket)}
                    {humanControl(ticket)}
                    {archiveControl(ticket)}
                  </Pressable>)}
                </View>
              </View>;
            })}
          </ScrollView>
        </View>)}
      </ScrollView>}
    <Modal title="New ticket" open={creating} onOpenChange={open => { if (!open && !creation.isPending) setCreating(false); }}>
      <Modal.Content>
        <Text style={{ color: c.foregroundMuted }}>Create a ticket in backlog. Dispatch an agent when it is ready to start.</Text>
        <Text style={[s.label, { color: c.foregroundMuted }]}>PROJECT</Text>
        <View style={[s.row, { flexWrap: "wrap" }]}>
          {board.data?.projects.map(p => button(p.metadata.project, () => {
            setCreateProject(p.metadata.project); setCreateWorkflow(Object.keys(p.spec.workflows).sort()[0] ?? "");
          }, createProject === p.metadata.project, creation.isPending))}
        </View>
        <Text style={[s.label, { color: c.foregroundMuted }]}>WORKFLOW</Text>
        <View style={[s.row, { flexWrap: "wrap" }]}>
          {Object.keys(board.data?.projects.find(p => p.metadata.project === createProject)?.spec.workflows ?? {}).sort().map(name => button(name, () => setCreateWorkflow(name), name === createWorkflow, creation.isPending))}
        </View>
        <Text style={[s.label, { color: c.foregroundMuted }]}>TITLE</Text>
        <TextInput accessibilityLabel="Ticket title" placeholder="What needs to be done?" placeholderTextColor={c.foregroundMuted} value={title} onChangeText={setTitle} editable={!creation.isPending} style={input} />
        <Text style={[s.label, { color: c.foregroundMuted }]}>DESCRIPTION</Text>
        <TextInput accessibilityLabel="Ticket description" placeholder="Context, requirements, and acceptance criteria…" placeholderTextColor={c.foregroundMuted} value={description} onChangeText={setDescription} editable={!creation.isPending} multiline style={[input, { minHeight: 140, textAlignVertical: "top" }]} />
        {creation.error && <Text accessibilityRole="alert" style={{ color: c.statusDanger }}>{errorMessage(creation.error)} Check the board before retrying if the connection was interrupted.</Text>}
        <View style={[s.row, { justifyContent: "flex-end" }]}>
          {button("Cancel", () => setCreating(false), false, creation.isPending)}
          {button(creation.isPending ? "Creating…" : "Create ticket", () => void submitTicket(), true, creation.isPending || !title.trim() || !createProject || !createWorkflow)}
        </View>
      </Modal.Content>
    </Modal>
    <Modal title="Dispatch settings" open={showSettings} onOpenChange={open => { if (!open && !settings.saving) setShowSettings(false); }}>
      <Modal.Content>
        <Text style={{ color: c.foregroundMuted }}>Launches run on {host.label}. Provider, model, and thinking settings come from the ticket's workflow.</Text>
        <Text style={[s.label, { color: c.foregroundMuted }]}>BASE BRANCH</Text>
        <TextInput accessibilityLabel="Dispatch base branch" value={base} onChangeText={setBase} autoCapitalize="none" autoCorrect={false} editable={!settings.saving} style={input} />
        <Text style={[s.label, { color: c.foregroundMuted }]}>AWF EXECUTABLE</Text>
        <TextInput accessibilityLabel="AWF executable path" value={awfExecutable} onChangeText={setAwfExecutable} autoCapitalize="none" autoCorrect={false} editable={!settings.saving} style={input} />
        <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Use awf when installed on the host's PATH, or enter the full path to its executable.</Text>
        {!!settings.saveError && <Text accessibilityRole="alert" style={{ color: c.statusDanger }}>{settings.saveError}</Text>}
        <View style={[s.row, { justifyContent: "flex-end" }]}>
          {button("Cancel", () => setShowSettings(false), false, settings.saving)}
          {button(settings.saving ? "Saving…" : "Save settings", () => {
            void settings.save({ ...settings.values, awfExecutable: awfExecutable.trim(), base: base.trim() }, settings.revision).then(saved => { if (saved) setShowSettings(false); }).catch(() => {});
          }, true, settings.saving || !awfExecutable.trim() || !base.trim())}
        </View>
      </Modal.Content>
    </Modal>
    <TicketDialog title={selected ? `#${selected.id} ${selected.title}` : "Ticket"} open={!!selected && !previewAttachment} theme={theme} onClose={() => setSelectedId(null)}>
        {selected && <View style={{ gap: 18 }}>
          <Text selectable style={{ color: c.foregroundMuted }}>{selected.project ?? "Unassigned"} / {selected.workflow ?? "No workflow"} / {selected.stage ?? "No stage"}</Text>
          {agentControl(selected)}
          {handoffControl(selected)}
          {humanControl(selected)}
          {(selected.agents?.length ?? 0)>1 && <View style={{gap:8}}>
            <Text style={{color:c.foreground,fontWeight:"600"}}>Ticket agents</Text>
            {selected.agents?.map(agent => <Pressable key={agent.agent_id}
              accessibilityRole="button" accessibilityLabel={`Open ${agent.name} agent for ticket ${selected.id}`}
              onPress={()=>void openAgent({...selected,agent})}>
              <Text style={{color:c.foreground}}>{agent.name} · {agent.agent_id===selected.agent?.agent_id?"current":"previous"} · Open thread</Text>
            </Pressable>)}
          </View>}
          {archiveControl(selected)}
          <Attachments key={`${serverUrl}:${selected.id}`} serverUrl={serverUrl} ticketId={selected.id} theme={theme} onPreview={setPreviewAttachment} />
          <View style={{ gap: 6 }}><Text style={[s.label, { color: c.foregroundMuted }]}>DESCRIPTION</Text><Markdown>{selected.description || "No description."}</Markdown></View>
          {!!selected.prompt && <View style={{ gap: 6 }}><Text style={[s.label, { color: c.foregroundMuted }]}>STAGE INSTRUCTIONS</Text><Markdown>{selected.prompt}</Markdown></View>}
          <Text style={{ color: selected.terminal ? c.statusSuccess : c.foregroundMuted }}>{selected.terminal ? "Terminal stage" : `Next stages: ${selected.next_stages?.join(", ") || "None defined"}`}</Text>
          <Text selectable style={{ color: c.foregroundMuted, fontSize: 12 }}>Created {new Date(selected.created_at).toLocaleString()}{"\n"}Updated {new Date(selected.updated_at).toLocaleString()}</Text>
        </View>}
    </TicketDialog>
    {selected && previewAttachment && <AttachmentViewer serverUrl={serverUrl} ticketId={selected.id} theme={theme} attachment={previewAttachment} onClose={() => setPreviewAttachment(null)} />}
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
