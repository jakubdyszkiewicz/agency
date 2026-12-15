import { Attachments, AttachmentViewer, type Attachment } from "./attachments";
import { boardQuery } from "./queries";
import { TicketDialog } from "./ticket-dialog";
import { currentScreenLink, replaceScreenParams } from "./navigation";
import { TicketDetails, TicketHeader } from "./ticket-details";
import { Chip, IconAction, StagePipeline } from "./ui";
import { PullRequestChips } from "./pull-request";
import { AnswerForm, LeadBar } from "./lead";
import { ProjectRetros } from "./project-retros";
import type { PluginScreenProps, PluginSurfaceProps, PluginWorkspacePanelProps, SettingsState } from "@getpaseo/plugin/client";
import { getPaseoClient, useHosts, useRpc, useSettings } from "@getpaseo/plugin/client";
import { Icon, Markdown, Modal, ScrollView, TextInput } from "@getpaseo/plugin/client/ui";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";
import {
  acceptStage, agentLinkState, collectingRetrosLabel, answerTicketQuestion, answerableQuestion, archiveTicket, attentionReason, canDispatch, sendTicketMessage, startLead, stopLead, createTicket, decideFinding, deleteTicket, dispatchTicket, getBoard, getProjectRetros, moveOnTicket, pullRequestCard, resumePullRequest,
  inProgress, matchesSearch, reviewBadge, preferences, projectRetroView, projectSummaries, relativeTime, ticketPhase, ticketStages, ticketStatus, type LeadState, type Question, type Review, type Snapshot, type Ticket, type TicketStatus,
} from "../shared/board";

// Screens receive route params (deep links); workspace panels keep their selection locally.
type BoardProps = Pick<PluginSurfaceProps, "theme" | "layout" | "host" | "navigation"> & { params?: Record<string, string> };
type ReadySettings = Extract<SettingsState<typeof preferences.schema>, { status: "ready" }>;
type View_ = { kind: "progress" } | { kind: "project"; project: string };

const UNASSIGNED = "@unassigned";
const DONE_PREVIEW = 5;

function errorMessage(error: unknown): string {
  // Paseo RPC errors expose their user-facing message separately from protocol diagnostics.
  const message = error && typeof error === "object" && "userMessage" in error && typeof error.userMessage === "string"
    ? error.userMessage : error instanceof Error ? error.message : "The request failed. Refresh the board to check its latest state.";
  return message.replace(/^Request failed:\s*/, "");
}

const projectLabel = (project: string) => project === UNASSIGNED ? "Unassigned" : project;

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

const viewFromParams = (params?: Record<string, string>): View_ => params?.project ? { kind: "project", project: params.project } : { kind: "progress" };

function ConnectedBoard({ theme, layout, host, navigation, params, settings }: BoardProps & { settings: ReadySettings }) {
  const c = theme.colors, serverUrl = settings.values.serverUrl;
  const readBoard = useRpc(getBoard);
  const create = useRpc(createTicket), dispatch = useRpc(dispatchTicket), queryClient = useQueryClient();
  const accept = useRpc(acceptStage), decide = useRpc(decideFinding), resume = useRpc(resumePullRequest), moveOn = useRpc(moveOnTicket);
  const archive = useRpc(archiveTicket), remove = useRpc(deleteTicket);
  const answerRpc = useRpc(answerTicketQuestion), sendRpc = useRpc(sendTicketMessage), startLeadRpc = useRpc(startLead), stopLeadRpc = useRpc(stopLead);
  const [width, setWidth] = useState(0);
  const [view, setView] = useState<View_>(() => viewFromParams(params));
  // Section headings the user collapsed. Archived and Retros start collapsed so they load only on request.
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set(["Archived", "Retros"]));
  const [archiveError, setArchiveError] = useState<string | null>(null);
  const archiveGuard = useRef(false);
  const [acceptError, setAcceptError] = useState<{ id: number; message: string } | null>(null);
  const acceptGuard = useRef(false);
  const hosts = useHosts();
  const [agentError, setAgentError] = useState<string | null>(null);
  const [openingId, setOpeningId] = useState<number | null>(null);
  const [openingAgent, setOpeningAgent] = useState<string | null>(null);
  // Stage shown in the ticket details; null follows the ticket's current stage.
  const [viewStage, setViewStage] = useState<string | null>(null);
  const [draftUrl, setDraftUrl] = useState(serverUrl);
  const [draftToken, setDraftToken] = useState(settings.values.token);
  const [workflow, setWorkflow] = useState("");
  const [menuOpen, setMenuOpen] = useState(false);
  // Only a refresh the user asked for is reflected in the UI; background polling stays invisible.
  const [refreshing, setRefreshing] = useState(false);
  const [search, setSearch] = useState("");
  const [expandedDone, setExpandedDone] = useState<Set<string>>(new Set());
  const [selectedId, setSelectedId] = useState<number | null>(() => Number(params?.ticket) > 0 ? Number(params?.ticket) : null);
  useEffect(() => setViewStage(null), [selectedId]);
  const [previewAttachment, setPreviewAttachment] = useState<Attachment | null>(null);
  const [creating, setCreating] = useState(false);
  const [createProject, setCreateProject] = useState("");
  const [createWorkflow, setCreateWorkflow] = useState("");
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [notice, setNotice] = useState<string | null>(null);
  const [dispatchError, setDispatchError] = useState<string | null>(null);
  const [showSettings, setShowSettings] = useState(false);
  const [base, setBase] = useState(settings.values.base);
  const createGuard = useRef(false), dispatchGuard = useRef(false);
  useEffect(() => { setDraftUrl(serverUrl); setWorkflow(""); setAgentError(null); }, [serverUrl]);
  // Screens open on the project in their URL; later selections are written back to it.
  const routeProject = params?.project ?? "";
  useEffect(() => { if (params) { setView(viewFromParams(params)); setWorkflow(""); setSearch(""); } }, [routeProject]);
  useEffect(() => {
    if (params) replaceScreenParams({ ...(view.kind === "project" ? { project: view.project } : {}), ...(selectedId ? { ticket: String(selectedId) } : {}) });
  }, [view, selectedId]);
  // Also load archived tickets while resolving a ticket link that is not among the active ones.
  const [lookupArchived, setLookupArchived] = useState(false);
  const includeArchived = (view.kind === "project" && !collapsed.has("Archived")) || lookupArchived;
  const boardOptions = boardQuery(readBoard, host.id, serverUrl, settings.revision, includeArchived);
  const queryKey: unknown[] = [...boardOptions.queryKey];
  const board = useQuery({
    ...boardOptions,
    // Keep showing the current snapshot while archived tickets are added or removed.
    placeholderData: previous => previous,
  });
  // Retros load only while the project's Retros section is expanded.
  const readProjectRetros = useRpc(getProjectRetros);
  const retrosOpen = view.kind === "project" && view.project !== UNASSIGNED && !collapsed.has("Retros");
  const projectRetros = useQuery({
    queryKey: ["agency-project-retros", serverUrl, settings.revision, view.kind === "project" ? view.project : ""],
    queryFn: () => readProjectRetros({ serverUrl, project: view.kind === "project" ? view.project : "" }),
    enabled: retrosOpen, refetchInterval: 15000, retry: false, placeholderData: previous => previous,
  });
  const creation = useMutation({ mutationFn: create, retry: false });
  const dispatching = useMutation({ mutationFn: dispatch, retry: false });
  const accepting = useMutation({ mutationFn: accept, retry: false });
  const deciding = useMutation({ mutationFn: decide, retry: false });
  const [decisionKey, setDecisionKey] = useState<string | null>(null);
  const decideGuard = useRef(false);
  const [prAction, setPrAction] = useState<"resume" | "move_on" | null>(null);
  const answering = useMutation({ mutationFn: answerRpc, retry: false });
  const sending = useMutation({ mutationFn: sendRpc, retry: false });
  const [leadAction, setLeadAction] = useState<"start" | "replace" | "stop" | null>(null);
  const [leadError, setLeadError] = useState<string | null>(null);
  const leadGuard = useRef(false), conversationGuard = useRef(false);
  const archiving = useMutation({ mutationFn: archive, retry: false });
  const deleting = useMutation({ mutationFn: remove, retry: false });
  const data = board.data;
  const summaries = data ? projectSummaries(data) : [];
  const progress = data ? inProgress(data, search) : { attention: [], working: [], waiting: [], lead: [] };
  const allProgress = data ? inProgress(data, "") : { attention: [], working: [], waiting: [], lead: [] };
  const project = view.kind === "project" ? view.project : "";
  const selected = data?.tickets.find(ticket => ticket.id === selectedId);
  useEffect(() => {
    if (!selectedId || !data || selected || board.isPlaceholderData || board.isFetching) return;
    if (!includeArchived) { setLookupArchived(true); return; }
    setSelectedId(null); setLookupArchived(false);
    setAgentError(`Ticket #${selectedId} was not found on this Agency server.`);
  }, [selectedId, data, selected, includeArchived, board.isPlaceholderData, board.isFetching]);
  const projectWorkflows = data?.projects.find(p => p.metadata.project === project)?.spec.workflows ?? {};
  // The lead UI exists only for projects that configure spec.lead (or still have a session after it was removed).
  const leadProjectConfig = data?.projects.find(p => p.metadata.project === project)?.spec.lead;
  const projectLead = data?.leads?.find(l => l.project === project);
  const wide = width >= 820;
  const pad = wide ? 28 : 16;
  const input = [s.input, { color: c.foreground, backgroundColor: c.surface1, borderColor: c.border }];
  const disconnected = !!board.error && !data;

  function button(label: string, onPress: () => void, active = false, disabled = false, icon?: string, a11y?: string) {
    return <Pressable key={label} accessibilityRole="button" accessibilityLabel={a11y ?? label} accessibilityState={{ disabled, selected: active }} disabled={disabled}
      onPress={onPress} style={({ pressed }) => [s.button, { backgroundColor: active ? c.accent : c.surface1, borderColor: active ? c.accent : c.border, opacity: disabled ? 0.5 : pressed ? 0.7 : 1 }]}>
      {icon && <Icon name={icon} size={14} color={active ? c.accentForeground : c.foreground} />}
      {!!label && <Text style={{ color: active ? c.accentForeground : c.foreground, fontSize: 13, fontWeight: "600" }}>{label}</Text>}
    </Pressable>;
  }
  function connect() {
    const next = draftUrl.trim().replace(/\/+$/, "");
    if (!next) return;
    if (next === serverUrl && draftToken.trim() === settings.values.token) { setShowSettings(false); void board.refetch(); return; }
    void settings.save({ ...settings.values, serverUrl: next, token: draftToken.trim() }, settings.revision).then(saved => { if (saved) void board.refetch(); });
  }
  async function refresh() {
    setRefreshing(true);
    try { await board.refetch(); } finally { setRefreshing(false); }
  }
  function openView(next: View_) { setView(next); setWorkflow(""); setSearch(""); }

  function newTicket() {
    const initial = data?.projects.find(p => p.metadata.project === project) ?? data?.projects[0];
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
      queryClient.setQueryData<Snapshot>(queryKey, snapshot => snapshot ? { ...snapshot, tickets: [...snapshot.tickets.filter(t => t.id !== ticket.id), ticket] } : snapshot);
      if (view.kind !== "project" || view.project !== createProject) openView({ kind: "project", project: createProject });
      setCreating(false); setSelectedId(ticket.id);
      setNotice(`Ticket #${ticket.id} created in ${ticket.stage}.`);
      void board.refetch();
    } catch { /* Keep the draft and show the mutation error in the form. */ }
    finally { createGuard.current = false; }
  }

  async function dispatchAgent(ticket: Ticket) {
    if (dispatchGuard.current || !data || !canDispatch(ticket, data.projects)) return;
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

  // Any unarchived ticket can be archived; Agency stops its agents with its Paseo workspace.
  async function archiveTicketNow(ticket: Ticket, force = false) {
    if (archiveGuard.current || ticket.archived_at) return;
    archiveGuard.current = true; setArchiveError(null); setNotice(null);
    try {
      const receipt = await archiving.mutateAsync({ serverUrl, ticketId: ticket.id, force });
      queryClient.setQueryData<Snapshot>(queryKey, snapshot => snapshot ? { ...snapshot, tickets: includeArchived ? snapshot.tickets.map(t => t.id === ticket.id ? receipt.ticket : t) : snapshot.tickets.filter(t => t.id !== ticket.id) } : snapshot);
      setSelectedId(null);
      const workspace = receipt.workspace_archive;
      setNotice(`Ticket #${ticket.id} archived. ${workspace.status === "archived" ? "Its Paseo workspace was archived." : workspace.status === "not_active" ? "The workspace is already archived or was not found; the ticket is archived." : ""}${workspace.directory_left_behind ? ` Paseo kept the directory ${workspace.directory_left_behind}${workspace.directory_left_behind_reason ? ` (${workspace.directory_left_behind_reason})` : ""}; remove it yourself after committing or discarding its changes.` : ""}`);
      if (workspace.error) setArchiveError(workspace.error);
    } catch (error) { setArchiveError(`Could not confirm archive for ticket #${ticket.id}. ${errorMessage(error)}`); }
    finally { await board.refetch(); archiveGuard.current = false; }
  }

  async function deleteArchivedTicket(ticket: Ticket) {
    if (archiveGuard.current || !ticket.archived_at) return;
    archiveGuard.current = true; setArchiveError(null); setNotice(null);
    try {
      await deleting.mutateAsync({ serverUrl, ticketId: ticket.id });
      queryClient.setQueryData<Snapshot>(queryKey, snapshot => snapshot ? { ...snapshot, tickets: snapshot.tickets.filter(t => t.id !== ticket.id) } : snapshot);
      setSelectedId(null);
      setNotice(`Ticket #${ticket.id} deleted.`);
    } catch (error) { setArchiveError(`Could not delete ticket #${ticket.id}. ${errorMessage(error)}`); }
    finally { await board.refetch(); archiveGuard.current = false; }
  }

  async function acceptTicket(ticket: Ticket, approvalId: string) {
    if (acceptGuard.current) return;
    acceptGuard.current = true; setAcceptError(null); setNotice(null);
    try {
      const receipt = await accepting.mutateAsync({ serverUrl, ticketId: ticket.id, approvalId });
      queryClient.setQueryData<Snapshot>(queryKey, snapshot => snapshot ? { ...snapshot, tickets: snapshot.tickets.map(t => t.id === ticket.id ? { ...t, human_gates: t.human_gates?.map(g => g.id === approvalId ? receipt.approval : g) } : t) } : snapshot);
      setNotice(`Stage accepted for ticket #${ticket.id}. ${receipt.approval.wakeup?.status === "not_applicable" ? "No agent is assigned; transition manually." : "The assigned agent will be notified to retry the transition."}`);
    } catch (error) {
      setAcceptError({ id: ticket.id, message: `Could not confirm acceptance for ticket #${ticket.id}. ${errorMessage(error)}` });
    } finally { await board.refetch(); acceptGuard.current = false; }
  }

  // An admin decision on escalated findings, one request per finding with the board's credential.
  async function decideFindings(ticket: Ticket, review: Review, findings: number[], decision: "dismiss" | "uphold", message: string) {
    if (decideGuard.current) return;
    decideGuard.current = true; setAcceptError(null); setNotice(null);
    setDecisionKey(findings.length === 1 ? `${review.id}:F${findings[0]}` : `${review.id}:all`);
    let decided = 0;
    try {
      for (const finding of findings) {
        await deciding.mutateAsync({ serverUrl, ticketId: ticket.id, reviewId: review.id, finding, decision, message: message.trim() || undefined });
        decided++;
      }
      setNotice(`${decision === "dismiss" ? "Dismissed" : "Upheld"} ${decided === 1 ? `F${findings[0]}` : `${decided} findings`} for ticket #${ticket.id}. ${decision === "dismiss" ? "The stage agent will be notified once every finding is decided." : "The stage agent will be asked to fix upheld findings."}`);
    } catch (error) {
      setAcceptError({ id: ticket.id, message: `Could not record the decision for ticket #${ticket.id}${decided ? ` after ${decided} of ${findings.length} findings` : ""}. ${errorMessage(error)}` });
    } finally {
      await Promise.all([board.refetch(), queryClient.invalidateQueries({ queryKey: ["agency-reviews", serverUrl, ticket.id] })]);
      setDecisionKey(null); decideGuard.current = false;
    }
  }

  // Admin actions on a ticket's pull request stage, with the board's credential.
  async function runPullRequestAction(ticket: Ticket, kind: "resume" | "move_on", run: () => Promise<string>) {
    if (decideGuard.current) return;
    decideGuard.current = true; setAcceptError(null); setNotice(null); setPrAction(kind);
    try { setNotice(await run()); }
    catch (error) { setAcceptError({ id: ticket.id, message: `Could not ${kind === "resume" ? "resume the pull request" : "move on"} for ticket #${ticket.id}. ${errorMessage(error)}` }); }
    finally {
      await Promise.all([board.refetch(), queryClient.invalidateQueries({ queryKey: ["agency-pull-request", serverUrl, ticket.id] })]);
      setPrAction(null); decideGuard.current = false;
    }
  }

  // An admin's answer or message, with the board's credential. Agency delivers it to the worker.
  async function answerQuestionNow(ticket: Ticket, question: Question, body: string) {
    if (conversationGuard.current) return;
    conversationGuard.current = true; setAcceptError(null); setNotice(null);
    try {
      await answering.mutateAsync({ serverUrl, ticketId: ticket.id, number: question.number, body });
      setNotice(`Answered ${question.label} on ticket #${ticket.id}. Agency delivers the answer and wakes the worker.`);
    } catch (error) {
      setAcceptError({ id: ticket.id, message: `Could not answer ${question.label} on ticket #${ticket.id}. ${errorMessage(error)}` });
    } finally {
      await Promise.all([board.refetch(), queryClient.invalidateQueries({ queryKey: ["agency-conversation", serverUrl, ticket.id] })]);
      conversationGuard.current = false;
    }
  }

  async function sendMessageNow(ticket: Ticket, body: string, interrupt: boolean) {
    if (conversationGuard.current) return;
    conversationGuard.current = true; setAcceptError(null); setNotice(null);
    try {
      const message = await sending.mutateAsync({ serverUrl, ticketId: ticket.id, body, interrupt });
      setNotice(`Message ${message.label} recorded on ticket #${ticket.id}. Agency delivers it to the current agent.`);
    } catch (error) {
      setAcceptError({ id: ticket.id, message: `Could not send the message for ticket #${ticket.id}. ${errorMessage(error)}` });
    } finally {
      await Promise.all([board.refetch(), queryClient.invalidateQueries({ queryKey: ["agency-conversation", serverUrl, ticket.id] })]);
      conversationGuard.current = false;
    }
  }

  // Starting, replacing and stopping the lead are never retried automatically: Agency reserves one lead session per project.
  async function runLead(kind: "start" | "replace" | "stop") {
    if (leadGuard.current || !project) return;
    leadGuard.current = true; setLeadError(null); setNotice(null); setLeadAction(kind);
    try {
      if (kind === "stop") { await stopLeadRpc({ serverUrl, project }); setNotice(`Stopped the lead of ${project}. Its unanswered questions went to you.`); }
      else { await startLeadRpc({ serverUrl, project, replace: kind === "replace" }); setNotice(`${kind === "replace" ? "Replaced" : "Started"} the lead of ${project}. Open its thread to groom features.`); }
    } catch (error) { setLeadError(`Could not ${kind} the lead of ${project}. ${errorMessage(error)} Refresh the board before trying again: the action may already have succeeded.`); }
    finally { await board.refetch(); setLeadAction(null); leadGuard.current = false; }
  }

  async function openLeadThread(session: NonNullable<LeadState["session"]>) {
    if (!navigation?.openAgent || !session.agent_id) return;
    setLeadError(null);
    try {
      const result = await getPaseoClient(session.host_id).agents.ref(session.agent_id).refresh();
      if (!result) throw new Error("The lead's agent is no longer available on its Paseo host.");
      navigation.openAgent({ agentId: session.agent_id, serverId: session.host_id });
    } catch (error) { setLeadError(`Could not open the lead thread. ${errorMessage(error)}`); }
  }

  // ---- Row actions (the ticket details have their own, labelled buttons) ----

  function archiveButton(ticket: Ticket) {
    const collecting = collectingRetrosLabel(ticket);
    return <IconAction c={c} icon="Archive" label={collecting ?? "Archive"} a11y={collecting ? `${collecting} for ticket ${ticket.id}` : `Archive ticket ${ticket.id}`} onPress={() => void archiveTicketNow(ticket)}
      disabled={archiving.isPending || !!collecting} busy={archiving.isPending && archiving.variables?.ticketId === ticket.id} />;
  }

  function dispatchButton(ticket: Ticket) {
    const allowed = !!data && canDispatch(ticket, data.projects);
    return <IconAction c={c} icon="Play" label={allowed ? "Dispatch agent" : "Dispatch unavailable: configure the Paseo project"} a11y={`Dispatch agent for ticket ${ticket.id}`}
      onPress={() => void dispatchAgent(ticket)} disabled={dispatching.isPending || !allowed} busy={dispatching.isPending && dispatching.variables?.ticketId === ticket.id} />;
  }

  function agentButton(ticket: Ticket) {
    const link = agentLinkState(ticket.agent, hosts, !!navigation?.openAgent);
    if (!ticket.agent) return null;
    return <IconAction c={c} icon="MessageSquare" label={link.canOpen ? "Open agent thread" : link.label} a11y={`Open agent thread for ticket ${ticket.id}`}
      onPress={() => void openAgent(ticket)} disabled={!link.canOpen || openingId !== null} busy={openingId === ticket.id} />;
  }



  // ---- Project selector ----

  function menuItem(label: string, a11y: string, active: boolean, onPress: () => void, icon: string, detail: string, attention = 0) {
    return <Pressable key={a11y} accessibilityRole="menuitem" accessibilityLabel={a11y} accessibilityState={{ selected: active }} onPress={() => { setMenuOpen(false); onPress(); }}
      style={({ pressed, hovered }: { pressed: boolean; hovered?: boolean }) => [s.menuItem, { backgroundColor: active ? c.surface2 : pressed || hovered ? c.surface1 : "transparent" }]}>
      <Icon name={icon} size={15} color={active ? c.accent : c.foregroundMuted} />
      <View style={{ flex: 1, minWidth: 0 }}>
        <Text numberOfLines={1} style={{ color: c.foreground, fontSize: 13, fontWeight: active ? "700" : "500" }}>{label}</Text>
        <Text numberOfLines={1} style={{ color: c.foregroundMuted, fontSize: 11 }}>{detail}</Text>
      </View>
      {attention > 0 && <View accessibilityLabel={`${attention} need attention`} style={[s.badge, { borderColor: c.statusWarning }]}><Text style={{ color: c.statusWarning, fontSize: 10, fontWeight: "700" }}>{attention}</Text></View>}
      {active && <Icon name="Check" size={14} color={c.accent} />}
    </Pressable>;
  }

  const status = board.error ? (data ? { color: c.statusWarning, label: "Stale" } : { color: c.statusDanger, label: "Disconnected" })
    : data ? { color: c.statusSuccess, label: "Connected" } : { color: c.foregroundMuted, label: "Connecting" };

  const menu = menuOpen && <View style={[s.menu, { backgroundColor: c.surface0, borderColor: c.border, top: wide ? 64 : 52, left: pad }]}>
    {menuItem("All projects", "Show all projects", view.kind === "progress", () => openView({ kind: "progress" }), "LayoutList",
      `${allProgress.working.length} working · ${allProgress.waiting.length} waiting · ${allProgress.attention.length} need attention`, allProgress.attention.length)}
    <View style={{ height: 1, backgroundColor: c.border, marginVertical: 4 }} />
    <ScrollView style={{ maxHeight: 360 }}>
      {summaries.map(p => menuItem(projectLabel(p.project), `Show project ${projectLabel(p.project)}`, project === p.project, () => openView({ kind: "project", project: p.project }),
        p.project === UNASSIGNED ? "Inbox" : "FolderKanban", `${p.backlog} backlog · ${p.active} active · ${p.done} done`, p.attention))}
      {data && !summaries.length && <Text style={{ color: c.foregroundMuted, fontSize: 12, padding: 10 }}>No projects applied yet.</Text>}
    </ScrollView>
    <View style={{ height: 1, backgroundColor: c.border, marginVertical: 4 }} />
    <Text numberOfLines={1} style={{ color: c.foregroundMuted, fontSize: 11, paddingHorizontal: 10, paddingVertical: 6 }}>{status.label} · {serverUrl.replace(/^https?:\/\//, "")}</Text>
  </View>;

  // ---- Views ----

  function progressRow(ticket: Ticket, inProject = false) {
    const reason = attentionReason(ticket), phase = ticketPhase(ticket), failed = ticketStatus(ticket) === "failed";
    const edge = failed ? c.statusDanger : reason ? c.statusWarning : phase === "active" ? c.accent : phase === "done" ? c.statusSuccess : c.border;
    const stages = data ? ticketStages(ticket, data.projects) : [];
    const context = inProject ? ticket.workflow ?? "" : `${projectLabel(ticket.project ?? UNASSIGNED)}${ticket.workflow ? ` / ${ticket.workflow}` : ""}`;
    const action = phase === "backlog" ? (ticket.project && !ticket.agent ? dispatchButton(ticket) : null)
      : phase === "done" ? archiveButton(ticket) : phase === "archived" ? null : agentButton(ticket);
    const id = <Text style={{ color: c.foregroundMuted, fontSize: 12, width: wide ? 40 : undefined }}>#{ticket.id}</Text>;
    const chip = !!context && <Chip c={c} label={context} icon={inProject ? "Workflow" : "FolderKanban"} />;
    const title = <Text numberOfLines={1} style={{ color: c.foreground, fontSize: 14, fontWeight: "600", flexShrink: 1 }}>{ticket.title}</Text>;
    const reviewing = reviewBadge(ticket);
    const pr = pullRequestCard(ticket);
    const prChips = pr && <PullRequestChips c={c} card={pr} />;
    const reviewChip = reviewing && <Chip c={c} label={reviewing} tone={ticket.review?.status === "escalated" ? "danger" : "accent"} icon="Eye" />;
    const badge = reason && <Chip c={c} label={reason} tone={failed ? "danger" : "warning"} icon={ticketStatus(ticket) === "awaiting_input" ? "MessageSquare" : "CircleAlert"} />;
    const time = <Text numberOfLines={1} style={{ color: c.foregroundMuted, fontSize: 11, width: wide ? 56 : undefined, textAlign: "right" }}>{relativeTime(ticket.archived_at ?? ticket.updated_at)}</Text>;
    const pipeline = <StagePipeline c={c} stages={stages} current={ticket.stage} terminal={ticket.terminal} inline={wide} />;
    return <Pressable key={ticket.id} accessibilityRole="button" accessibilityLabel={`Open ticket ${ticket.id}: ${ticket.title}`} onPress={() => setSelectedId(ticket.id)}
      style={({ pressed, hovered }: { pressed: boolean; hovered?: boolean }) => [s.progressRow, wide ? s.progressRowWide : null, {
        backgroundColor: pressed || hovered ? c.surface2 : c.surface1, borderColor: c.border, borderLeftColor: edge, opacity: phase === "archived" ? 0.65 : 1,
      }]}>
      {wide ? <>
        <View style={{ flexBasis: inProject ? 130 : 210, flexShrink: 1, minWidth: 90, alignItems: "flex-start" }}>{chip}</View>
        {id}
        <View style={[s.row, { flex: 1, minWidth: 160, columnGap: 8, rowGap: 4, flexWrap: "wrap" }]}>{title}{prChips}{reviewChip}{badge}</View>
        <View style={{ width: 250 }}>{pipeline}</View>
        {time}
        <View style={{ width: 32, alignItems: "flex-end" }}>{action}</View>
      </> : <>
        <View style={[s.row, { gap: 6, flexWrap: "wrap" }]}>{chip}{id}</View>
        {title}
        {(badge || reviewChip || prChips) && <View style={[s.row, { alignSelf: "flex-start", gap: 6, flexWrap: "wrap" }]}>{prChips}{reviewChip}{badge}</View>}
        <View style={[s.row, { gap: 10 }]}><View style={{ flex: 1, minWidth: 0 }}>{pipeline}</View>{time}{action}</View>
      </>}
    </Pressable>;
  }

  // A question that waits for an admin gets its answer form right in the list.
  function attentionRow(ticket: Ticket, inProject = false) {
    const question = answerableQuestion(ticket);
    return <View key={ticket.id} style={{ gap: 6 }}>
      {progressRow(ticket, inProject)}
      {question && ticket.question?.needs_admin && <AnswerForm c={c} question={question} pending={answering.isPending && answering.variables?.ticketId === ticket.id}
        onAnswer={body => void answerQuestionNow(ticket, question, body)} />}
    </View>;
  }

  function section(heading: string, count: number | null, tone: string, children: ReactNode) {
    const open = !collapsed.has(heading);
    return <View style={{ gap: 10 }}>
      <Pressable accessibilityRole="button" accessibilityLabel={heading} accessibilityState={{ expanded: open }}
        onPress={() => setCollapsed(prev => { const next = new Set(prev); if (open) next.add(heading); else next.delete(heading); return next; })}
        style={({ pressed, hovered }: { pressed: boolean; hovered?: boolean }) => [s.row, s.sectionHeader, { backgroundColor: pressed || hovered ? c.surface1 : "transparent" }]}>
        <Icon name={open ? "ChevronDown" : "ChevronRight"} size={15} color={c.foregroundMuted} />
        <View style={{ width: 8, height: 8, borderRadius: 4, backgroundColor: tone }} />
        <Text style={{ color: c.foreground, fontSize: 14, fontWeight: "700" }}>{heading}</Text>
        {count !== null && <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>{count}</Text>}
      </Pressable>
      {open && <View style={{ gap: 8 }}>{children}</View>}
    </View>;
  }

  function progressView() {
    const backlog = summaries.reduce((sum, p) => sum + p.backlog, 0);
    const empty = !progress.attention.length && !progress.working.length && !progress.waiting.length && !progress.lead.length;
    return <View style={{ gap: 28 }}>
      {wide && summaries.length > 0 && <View style={[s.row, { flexWrap: "wrap", gap: 10 }]}>
        {summaries.map(p => <Pressable key={p.project} accessibilityRole="button" accessibilityLabel={`Open project ${projectLabel(p.project)}`}
          onPress={() => openView({ kind: "project", project: p.project })}
          style={({ pressed, hovered }: { pressed: boolean; hovered?: boolean }) => [s.summary, { borderColor: c.border, backgroundColor: pressed || hovered ? c.surface2 : c.surface1 }]}>
          <View style={[s.row, { justifyContent: "space-between" }]}>
            <Text numberOfLines={1} style={{ color: c.foreground, fontWeight: "600", fontSize: 13, flex: 1 }}>{projectLabel(p.project)}</Text>
            {p.attention > 0 && <Icon name="CircleAlert" size={14} color={c.statusWarning} />}
          </View>
          <View style={[s.row, { gap: 14 }]}>
            {([["active", p.active, c.accent], ["backlog", p.backlog, c.foregroundMuted], ["done", p.done, c.statusSuccess]] as const).map(([name, n, color]) =>
              <View key={name} style={{ gap: 1 }}>
                <Text style={{ color, fontSize: 18, fontWeight: "700" }}>{n}</Text>
                <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{name}</Text>
              </View>)}
          </View>
        </Pressable>)}
      </View>}
      {progress.attention.length > 0 && section("Needs your attention", progress.attention.length, c.statusWarning, progress.attention.map(t => attentionRow(t)))}
      {progress.working.length > 0 && section("Agents working", progress.working.length, c.accent, progress.working.map(t => progressRow(t)))}
      {progress.waiting.length > 0 && section("Waiting for CI or reviewers", progress.waiting.length, c.foregroundMuted, progress.waiting.map(t => progressRow(t)))}
      {progress.lead.length > 0 && section("Waiting for the project lead", progress.lead.length, c.foregroundMuted, progress.lead.map(t => progressRow(t)))}
      {empty && <View style={[s.empty, { borderColor: c.border }]}>
        <Icon name="Coffee" size={22} color={c.foregroundMuted} />
        <Text style={{ color: c.foreground, fontWeight: "600" }}>{search ? "No in-progress tickets match your search" : "Nothing in progress"}</Text>
        <Text style={{ color: c.foregroundMuted, fontSize: 13, textAlign: "center" }}>
          {backlog ? `${backlog} ticket${backlog === 1 ? "" : "s"} waiting in backlog. Open a project to dispatch an agent.` : "Create a ticket and dispatch an agent to get started."}
        </Text>
      </View>}
    </View>;
  }

  function projectView() {
    const summary = summaries.find(p => p.project === project);
    const tickets = (data?.tickets ?? []).filter(t => (project === UNASSIGNED ? !t.project : t.project === project) && (!workflow || t.workflow === workflow) && matchesSearch(t, search))
      .sort((a, b) => b.updated_at.localeCompare(a.updated_at) || b.id - a.id);
    const attention = tickets.filter(t => !!attentionReason(t));
    const of = (status: TicketStatus) => tickets.filter(t => ticketStatus(t) === status);
    const waitingForLead = of("awaiting_lead");
    const working = of("working"), backlog = of("backlog"), done = of("done"), archived = of("archived");
    const doneKey = `${project}:${workflow}`, showAllDone = expandedDone.has(doneKey);
    const row = (t: Ticket) => progressRow(t, true);
    const retroList = projectRetroView(projectRetros.data ?? [], workflow, search);
    return <View style={{ gap: 28 }}>
      {!summary && data && <Text style={{ color: c.foregroundMuted }}>This project is no longer on the server.</Text>}
      {!tickets.length && !board.error && <View style={[s.empty, { borderColor: c.border }]}>
        <Icon name="Inbox" size={22} color={c.foregroundMuted} />
        <Text style={{ color: c.foreground, fontWeight: "600" }}>{search ? "No tickets match your search" : "No tickets yet"}</Text>
        <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>Create a ticket to add it to the backlog.</Text>
      </View>}
      {attention.length > 0 && section("Needs your attention", attention.length, c.statusWarning, attention.map(t => attentionRow(t, true)))}
      {working.length > 0 && section("Agents working", working.length, c.accent, working.map(row))}
      {waitingForLead.length > 0 && section("Waiting for the project lead", waitingForLead.length, c.foregroundMuted, waitingForLead.map(row))}
      {backlog.length > 0 && section("Backlog", backlog.length, c.foregroundMuted, backlog.map(row))}
      {done.length > 0 && section("Done", done.length, c.statusSuccess, <>
        {(showAllDone ? done : done.slice(0, DONE_PREVIEW)).map(row)}
        {done.length > DONE_PREVIEW && <Pressable accessibilityRole="button" onPress={() => setExpandedDone(prev => {
          const next = new Set(prev); if (next.has(doneKey)) next.delete(doneKey); else next.add(doneKey); return next;
        })} style={{ paddingVertical: 6, alignSelf: "flex-start" }}>
          <Text style={{ color: c.accent, fontSize: 12, fontWeight: "600" }}>{showAllDone ? "Show fewer" : `Show ${done.length - DONE_PREVIEW} more`}</Text>
        </Pressable>}
      </>)}
      {section("Archived", includeArchived && !board.isPlaceholderData ? archived.length : null, c.foregroundMuted,
        board.isPlaceholderData ? <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>Loading archived tickets…</Text>
          : archived.length ? archived.map(row) : <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>No archived tickets{search ? " match your search" : ""}.</Text>)}
      {project !== UNASSIGNED && section("Retros", retrosOpen && projectRetros.data ? retroList.length : null, c.foregroundMuted,
        <ProjectRetros c={c} retros={retroList} loading={projectRetros.isPending && !projectRetros.data} error={projectRetros.error} filtered={!!(workflow || search.trim())} onOpen={setSelectedId} />)}
    </View>;
  }

  // ---- Header ----

  const heading = view.kind === "progress" ? "All projects" : projectLabel(project);

  const settingsButtons = button("", () => { setDraftUrl(serverUrl); setDraftToken(settings.values.token); setBase(settings.values.base); setShowSettings(true); }, false, false, "Settings2", "Agency settings");

  const header = <View style={{ gap: 14, paddingHorizontal: pad, paddingTop: wide ? 20 : 12, paddingBottom: 14, borderBottomWidth: 1, borderBottomColor: c.border, zIndex: 10 }}>
    <View style={[s.row, { justifyContent: "space-between", flexWrap: "wrap", gap: 12 }]}>
      <View style={[s.row, { flexShrink: 1, width: wide ? undefined : "100%", alignItems: "flex-start" }]}>
      <View style={{ gap: 2, flexShrink: 1, flex: wide ? undefined : 1 }}>
        <Pressable accessibilityRole="button" accessibilityLabel="Select project" accessibilityState={{ expanded: menuOpen }} onPress={() => setMenuOpen(!menuOpen)}
          style={({ pressed, hovered }: { pressed: boolean; hovered?: boolean }) => [s.selector, { backgroundColor: menuOpen || pressed || hovered ? c.surface1 : "transparent" }]}>
          <Icon name={view.kind === "progress" ? "LayoutList" : "FolderKanban"} size={wide ? 20 : 17} color={c.accent} />
          <Text accessibilityRole="header" numberOfLines={1} style={{ color: c.foreground, fontSize: wide ? 22 : 19, fontWeight: "700", flexShrink: 1 }}>{heading}</Text>
          <Icon name="ChevronDown" size={18} color={c.foregroundMuted} />
        </Pressable>
        {!!board.error && <View style={[s.row, { gap: 6, paddingHorizontal: 8 }]}>
          <View style={{ width: 7, height: 7, borderRadius: 4, backgroundColor: status.color }} />
          <Text style={{ color: status.color, fontSize: 12, fontWeight: "600" }}>{status.label}</Text>
        </View>}
      </View>
      {!wide && <View style={[s.row, { gap: 6 }]}>{settingsButtons}</View>}
      </View>
      <View style={[s.row, { flexWrap: "wrap", width: wide ? undefined : "100%" }]}>
        <View style={[s.search, { borderColor: c.border, backgroundColor: c.surface1, width: wide ? 260 : undefined, flex: wide ? undefined : 1, minWidth: 140 }]}>
          <Icon name="Search" size={14} color={c.foregroundMuted} />
          <TextInput accessibilityLabel="Search tickets" placeholder={view.kind === "progress" ? "Search in progress…" : "Search tickets…"} placeholderTextColor={c.foregroundMuted}
            value={search} onChangeText={setSearch} style={{ flex: 1, color: c.foreground, fontSize: 13, paddingVertical: 8 }} />
        </View>
        {button("", () => void refresh(), false, refreshing, "RefreshCw", "Refresh")}
        {button("New ticket", newTicket, true, !data?.projects.length || !!board.error, "Plus")}
        {wide && settingsButtons}
      </View>
    </View>
    {view.kind === "project" && Object.keys(projectWorkflows).length > 1 && <View style={[s.row, { justifyContent: "space-between", flexWrap: "wrap" }]}>
      <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={[s.row, { gap: 6 }]}>
        {[["All workflows", ""], ...Object.keys(projectWorkflows).sort().map(name => [name, name])].map(([label, value]) =>
          <Pressable key={label} accessibilityRole="button" accessibilityLabel={label} accessibilityState={{ selected: workflow === value }} onPress={() => setWorkflow(value)}
            style={[s.segment, { backgroundColor: workflow === value ? c.surface2 : "transparent", borderColor: workflow === value ? c.border : "transparent" }]}>
            <Text style={{ color: workflow === value ? c.foreground : c.foregroundMuted, fontSize: 12, fontWeight: "600" }}>{label}</Text>
          </Pressable>)}
      </ScrollView>
    </View>}
    {view.kind === "project" && !!leadProjectConfig && <LeadBar c={c} lead={projectLead} actions={{
      pending: leadAction, start: replace => void runLead(replace ? "replace" : "start"), stop: () => void runLead("stop"),
      openThread: () => { if (projectLead?.session) void openLeadThread(projectLead.session); },
      ...(() => { const link = agentLinkState(projectLead?.session ? { runtime: "paseo", host_id: projectLead.session.host_id, agent_id: projectLead.session.agent_id, claimed_at: projectLead.session.created_at } : undefined, hosts, !!navigation?.openAgent); return { canOpen: link.canOpen, openLabel: link.label }; })(),
    }} />}
    {(agentError || archiveError || acceptError || dispatchError || leadError || settings.saveError || board.error) && <View accessibilityRole="alert" style={[s.notice, { borderColor: c.statusDanger, backgroundColor: c.surface1 }]}>
      <Text style={{ color: c.statusDanger }}>{agentError ?? archiveError ?? acceptError?.message ?? dispatchError ?? leadError ?? settings.saveError ?? errorMessage(board.error)}</Text>
      {board.error && data && <Text style={{ color: c.foregroundMuted }}>Showing the last snapshot. Refresh to retry.</Text>}
    </View>}
    {!!notice && <View accessibilityRole="alert" style={[s.notice, s.row, { borderColor: c.statusSuccess, backgroundColor: c.surface1 }]}>
      <Text style={{ color: c.statusSuccess, flex: 1 }}>{notice}</Text>
      <Pressable accessibilityRole="button" accessibilityLabel="Dismiss notice" onPress={() => setNotice(null)}><Icon name="X" size={14} color={c.foregroundMuted} /></Pressable>
    </View>}
  </View>;

  const connectionForm = <View style={{ gap: 12 }}>
    <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>Requests are made from the Paseo daemon on {host.label}, so the address must be reachable from there.</Text>
    <Text style={[s.label, { color: c.foregroundMuted }]}>Agency SERVER URL</Text>
    <TextInput accessibilityLabel="Agency server URL" placeholder="http://127.0.0.1:8080" placeholderTextColor={c.foregroundMuted}
      autoCapitalize="none" autoCorrect={false} value={draftUrl} onChangeText={value => { setDraftUrl(value); if (value.trim().replace(/\/+$/, "") !== serverUrl) setDraftToken(""); }} onSubmitEditing={connect} style={input} />
    <Text style={[s.label, { color: c.foregroundMuted }]}>ADMIN TOKEN</Text>
    <TextInput accessibilityLabel="Agency admin token" placeholder="Admin token" placeholderTextColor={c.foregroundMuted} secureTextEntry autoCapitalize="none" autoCorrect={false} value={draftToken} onChangeText={setDraftToken} onSubmitEditing={connect} style={input} />
    {!!settings.saveError && <Text accessibilityRole="alert" style={{ color: c.statusDanger }}>{settings.saveError}</Text>}
    <View style={[s.row, { justifyContent: "flex-end" }]}>
      {button(settings.saving ? "Connecting…" : "Connect", connect, true, settings.saving || !draftUrl.trim())}
    </View>
  </View>;

  return <View style={[s.root, { backgroundColor: c.surface0 }]} onLayout={event => setWidth(event.nativeEvent.layout.width)}>
    <View style={{ flex: 1, minWidth: 0, minHeight: 0 }}>
      {menuOpen && <Pressable accessibilityLabel="Close project menu" onPress={() => setMenuOpen(false)} style={[StyleSheet.absoluteFill, { zIndex: 5 }]} />}
      {header}
      {menu}
      {board.isPending ? <View style={s.center}><ActivityIndicator color={c.accent} /><Text style={{ color: c.foregroundMuted }}>Connecting to Agency…</Text></View> :
        <ScrollView style={{ flex: 1, minHeight: 0 }} contentContainerStyle={{ padding: pad, gap: 28 }}>
          {disconnected && !showSettings ? <View style={[s.notice, { borderColor: c.border, backgroundColor: c.surface1, maxWidth: 560, padding: 20 }]}>
            <Text style={{ color: c.foreground, fontSize: 16, fontWeight: "700" }}>Connect to an Agency server</Text>
            {connectionForm}
          </View> : view.kind === "progress" ? progressView() : projectView()}
        </ScrollView>}
    </View>
    <Modal title="New ticket" open={creating} onOpenChange={open => { if (!open && !creation.isPending) setCreating(false); }}>
      <Modal.Content>
        <Text style={{ color: c.foregroundMuted }}>Create a ticket in backlog. Dispatch an agent when it is ready to start.</Text>
        {view.kind === "progress" ? <>
          <Text style={[s.label, { color: c.foregroundMuted }]}>PROJECT</Text>
          <View style={[s.row, { flexWrap: "wrap" }]}>
            {data?.projects.map(p => button(p.metadata.project, () => {
              setCreateProject(p.metadata.project); setCreateWorkflow(Object.keys(p.spec.workflows).sort()[0] ?? "");
            }, createProject === p.metadata.project, creation.isPending))}
          </View>
        </> : <View style={[s.row, { gap: 6 }]}>
          <Icon name="FolderKanban" size={14} color={c.foregroundMuted} />
          <Text style={{ color: c.foreground, fontWeight: "600" }}>{createProject}</Text>
        </View>}
        <Text style={[s.label, { color: c.foregroundMuted }]}>WORKFLOW</Text>
        <View style={[s.row, { flexWrap: "wrap" }]}>
          {Object.keys(data?.projects.find(p => p.metadata.project === createProject)?.spec.workflows ?? {}).sort().map(name => button(name, () => setCreateWorkflow(name), name === createWorkflow, creation.isPending))}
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
    <Modal title="Agency settings" open={showSettings} onOpenChange={open => { if (!open && !settings.saving) setShowSettings(false); }}>
      <Modal.Content>
        <Text style={{ color: c.foreground, fontSize: 15, fontWeight: "700" }}>Connection</Text>
        {connectionForm}
        <View style={{ height: 1, backgroundColor: c.border }} />
        <Text style={{ color: c.foreground, fontSize: 15, fontWeight: "700" }}>Dispatch</Text>
        <Text style={{ color: c.foregroundMuted, fontSize: 13 }}>Launches run on {host.label}. Provider, model, and thinking settings come from the ticket's workflow.</Text>
        <Text style={[s.label, { color: c.foregroundMuted }]}>BASE BRANCH</Text>
        <TextInput accessibilityLabel="Dispatch base branch" value={base} onChangeText={setBase} autoCapitalize="none" autoCorrect={false} editable={!settings.saving} style={input} />
        <View style={[s.row, { justifyContent: "flex-end" }]}>
          {button("Cancel", () => setShowSettings(false), false, settings.saving)}
          {button(settings.saving ? "Saving…" : "Save settings", () => {
            void settings.save({ ...settings.values, base: base.trim() }, settings.revision).then(saved => { if (saved) setShowSettings(false); }).catch(() => {});
          }, true, settings.saving || !base.trim())}
        </View>
      </Modal.Content>
    </Modal>
    <TicketDialog title={selected ? `#${selected.id} ${selected.title}` : "Ticket"} open={!!selected && !previewAttachment} theme={theme} onClose={() => setSelectedId(null)}
      header={selected && data ? <TicketHeader c={c} ticket={selected} projects={data.projects} link={params ? currentScreenLink() : null} viewStage={viewStage ?? selected.stage ?? ""} onViewStage={setViewStage} /> : undefined}>
      {selected && <TicketDetails theme={theme} serverUrl={serverUrl} ticket={selected} projects={data?.projects ?? []} viewStage={viewStage ?? selected.stage ?? ""} onViewStage={setViewStage} onPreview={setPreviewAttachment}
        feedback={agentError || archiveError || dispatchError || (acceptError?.id === selected.id && acceptError.message)
          ? { tone: "danger", text: agentError ?? archiveError ?? dispatchError ?? acceptError?.message ?? "" }
          : notice ? { tone: "success", text: notice } : null}
        actions={{
          dispatch: selected.project ? { allowed: !!data && canDispatch(selected, data.projects), pending: dispatching.isPending && dispatching.variables?.ticketId === selected.id, run: () => void dispatchAgent(selected) } : undefined,
          openAgent: {
            canOpen: agent => agentLinkState(agent, hosts, !!navigation?.openAgent).canOpen,
            label: agent => agentLinkState(agent, hosts, !!navigation?.openAgent).label,
            openingId: openingId === selected.id ? openingAgent : null,
            run: agent => { setOpeningAgent(agent.agent_id); void openAgent({ ...selected, agent }); },
          },
          accept: { pendingId: accepting.isPending ? accepting.variables?.approvalId ?? null : null, run: gateId => void acceptTicket(selected, gateId) },
          archive: { pending: archiving.isPending && archiving.variables?.ticketId === selected.id, run: (force?: boolean) => void archiveTicketNow(selected, force === true) },
          delete: { pending: deleting.isPending && deleting.variables?.ticketId === selected.id, run: () => void deleteArchivedTicket(selected) },
          pullRequest: {
            pending: prAction,
            resume: (pr, rounds, message) => void runPullRequestAction(selected, "resume", async () => {
              await resume({ serverUrl, ticketId: selected.id, watchId: pr.id, rounds, message: message.trim() || undefined });
              return pr.status === "closed" ? `Resumed ticket #${selected.id}. The agent will open a new pull request.` : `Resumed the pull request of ticket #${selected.id}. The next poll opens a round.`;
            }),
            moveOn: () => void runPullRequestAction(selected, "move_on", async () => { await moveOn({ serverUrl, ticketId: selected.id }); return `Ticket #${selected.id} moved on without a merge.`; }),
          },
          conversation: {
            answering: answering.isPending && answering.variables?.ticketId === selected.id ? answering.variables.number : null,
            answer: (question, body) => void answerQuestionNow(selected, question, body),
            sending: sending.isPending && sending.variables?.ticketId === selected.id,
            send: (body, interrupt) => void sendMessageNow(selected, body, interrupt),
          },
          review: { pending: decisionKey, decide: (review, findings, decision, message) => void decideFindings(selected, review, findings, decision, message) },
        }} />}
    </TicketDialog>
    {selected && previewAttachment && <AttachmentViewer serverUrl={serverUrl} ticketId={selected.id} theme={theme} attachment={previewAttachment} onClose={() => setPreviewAttachment(null)} />}
  </View>;
}

const s = StyleSheet.create({
  root: { flex: 1, minHeight: 0 }, center: { flex: 1, padding: 24, gap: 12, alignItems: "center", justifyContent: "center" },
  row: { flexDirection: "row", alignItems: "center", gap: 10 },
  label: { fontSize: 11, fontWeight: "600", letterSpacing: 1 },
  input: { minHeight: 40, borderWidth: 1, borderRadius: 8, paddingHorizontal: 12, paddingVertical: 10, fontSize: 13 },
  button: { flexDirection: "row", gap: 6, borderWidth: 1, borderRadius: 8, paddingHorizontal: 12, minHeight: 36, alignItems: "center", justifyContent: "center" },
  notice: { padding: 12, gap: 7, borderWidth: 1, borderRadius: 8 },
  selector: { flexDirection: "row", alignItems: "center", gap: 8, paddingHorizontal: 8, paddingVertical: 4, borderRadius: 8, alignSelf: "flex-start" },
  menu: { position: "absolute", zIndex: 20, width: 300, borderWidth: 1, borderRadius: 10, padding: 6, shadowColor: "#000", shadowOpacity: 0.18, shadowRadius: 16, shadowOffset: { width: 0, height: 6 } },
  menuItem: { flexDirection: "row", alignItems: "center", gap: 10, paddingHorizontal: 10, paddingVertical: 8, borderRadius: 7 },
  badge: { minWidth: 18, height: 18, borderRadius: 9, borderWidth: 1, paddingHorizontal: 5, alignItems: "center", justifyContent: "center" },
  search: { flexDirection: "row", alignItems: "center", gap: 8, borderWidth: 1, borderRadius: 8, paddingHorizontal: 10, minHeight: 36 },
  sectionHeader: { alignSelf: "flex-start", gap: 8, paddingVertical: 4, paddingRight: 10, paddingLeft: 4, marginLeft: -4, borderRadius: 6 },
  segment: { borderWidth: 1, borderRadius: 7, paddingHorizontal: 10, paddingVertical: 6 },
  summary: { width: 200, borderWidth: 1, borderRadius: 10, padding: 14, gap: 10 },
  progressRowWide: { flexDirection: "row", alignItems: "center", paddingVertical: 8, gap: 12 },
  progressRow: { borderWidth: 1, borderLeftWidth: 3, borderRadius: 10, paddingHorizontal: 16, paddingVertical: 12, gap: 14 },
  empty: { borderWidth: 1, borderStyle: "dashed", borderRadius: 12, padding: 32, gap: 8, alignItems: "center" },
  panel: { borderWidth: 1, borderRadius: 10, padding: 14, gap: 12 },
});
