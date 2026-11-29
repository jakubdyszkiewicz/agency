import type { PluginSurfaceProps } from "@getpaseo/plugin/client";
import { useRpc } from "@getpaseo/plugin/client";
import { copyText, Icon, Markdown, ScrollView } from "@getpaseo/plugin/client/ui";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { ActivityIndicator, Pressable, StyleSheet, Text, View, useWindowDimensions, type ScrollView as NativeScrollView } from "react-native";
import { Attachments, type Attachment } from "./attachments";
import { listAttachments, listReviews, listVerifications, stageReviews } from "../shared/board";
import { Conversation, type ConversationActions } from "./conversation";
import { Retros } from "./retros";
import { MoveOnPanel, PullRequestPanel, type PullRequestActions } from "./pull-request";
import { ReviewCard, ReviewHistory, type ReviewActions } from "./review";
import { Chip, IconAction, useScrollInto, type Colors } from "./ui";
import { Trace, type Focus, type FocusTarget } from "./trace";
import { reviewsQuery, verificationsQuery } from "./queries";
import { agentStateLabel, answerableQuestion, collectingRetrosLabel, attentionReason, canMoveOn, createdByLabel, canResumePullRequest, relativeTime, stageOrder, statusLabels, ticketPhase, ticketStatus, type Snapshot, type Ticket, type TicketStatus, type Verification } from "../shared/board";

type Agent = NonNullable<Ticket["agent"]>;
export type TicketActions = {
  dispatch?: { allowed: boolean; pending: boolean; run(): void };
  openAgent: { canOpen(agent: Agent): boolean; label(agent: Agent): string; openingId: string | null; run(agent: Agent): void };
  accept: { pendingId: string | null; run(gateId: string): void };
  archive: { pending: boolean; run(force?: boolean): void };
  delete: { pending: boolean; run(): void };
  review: ReviewActions;
  pullRequest: PullRequestActions;
  conversation: ConversationActions;
};


/** Header shown in the dialog's title bar: location, ticket number, title and the stage stepper. */
export function TicketHeader({ c, ticket, projects, link, viewStage, onViewStage }: {
  c: Colors; ticket: Ticket; projects: Snapshot["projects"]; link: string | null; viewStage: string; onViewStage(stage: string): void;
}) {
  const [copied, setCopied] = useState(false);
  const workflow = ticket.workflow ? projects.find(p => p.metadata.project === ticket.project)?.spec.workflows[ticket.workflow] : undefined;
  const stages = workflow ? stageOrder(workflow) : ticket.stage ? [ticket.stage] : [];
  return <View style={{ gap: 12, flex: 1, minWidth: 0 }}>
    <View style={[s.row, { gap: 8, flexWrap: "wrap" }]}>
      <Chip c={c} label={`${ticket.project ?? "Unassigned"}${ticket.workflow ? ` / ${ticket.workflow}` : ""}`} icon="FolderKanban" />
      <Text selectable style={{ color: c.foregroundMuted, fontSize: 12, fontWeight: "600" }}>#{ticket.id}</Text>
      {link && <Pressable accessibilityRole="button" accessibilityLabel="Copy link to ticket" onPress={() => void copyText(link).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1500); }, () => {})}
        style={({ hovered }: { pressed: boolean; hovered?: boolean }) => [s.row, s.link, { backgroundColor: hovered ? c.surface2 : "transparent" }]}>
        <Icon name={copied ? "Check" : "Link"} size={13} color={copied ? c.statusSuccess : c.foregroundMuted} />
        <Text style={{ color: copied ? c.statusSuccess : c.foregroundMuted, fontSize: 12 }}>{copied ? "Copied" : "Copy link"}</Text>
      </Pressable>}
    </View>
    <Text accessibilityRole="header" selectable style={{ color: c.foreground, fontSize: 20, fontWeight: "700", lineHeight: 26 }}>{ticket.title}</Text>
    <StageStepper c={c} stages={stages} current={ticket.stage} terminal={!!ticket.terminal} attention={!!attentionReason(ticket)} selected={viewStage} onSelect={onViewStage} />
  </View>;
}

/** Workflow stages; select one to show its checks, gates, files and instructions below. */
function StageStepper({ c, stages, current, terminal, attention, selected, onSelect }: {
  c: Colors; stages: string[]; current?: string; terminal: boolean; attention: boolean; selected: string; onSelect(stage: string): void;
}) {
  const index = stages.indexOf(current ?? "");
  // On narrow screens the stepper scrolls; keep the current stage in view.
  const scroller = useRef<NativeScrollView>(null);
  return <ScrollView ref={scroller} horizontal showsHorizontalScrollIndicator={false} accessibilityRole="tablist" accessibilityLabel="Stages" contentContainerStyle={[s.row, { gap: 0 }]}>
    {stages.map((stage, i) => {
      const done = i < index || (terminal && i === index), now = i === index && !terminal;
      const tone = now ? (attention ? c.statusWarning : c.accent) : done ? c.statusSuccess : c.border;
      return <View key={stage} style={s.row} onLayout={i === index ? event => scroller.current?.scrollTo({ x: Math.max(0, event.nativeEvent.layout.x - 60), animated: false }) : undefined}>
        {i > 0 && <View style={{ width: 18, height: 2, marginHorizontal: 2, borderRadius: 1, backgroundColor: i <= index ? c.statusSuccess : c.border }} />}
        <Pressable accessibilityRole="tab" accessibilityLabel={`${stage} stage`} aria-selected={stage === selected} onPress={() => onSelect(stage)}
          style={({ hovered }: { pressed: boolean; hovered?: boolean }) => [s.row, s.stepTab, {
            backgroundColor: stage === selected ? c.surface2 : hovered ? c.surface1 : "transparent", borderColor: stage === selected ? c.border : "transparent",
          }]}>
          <View style={[s.step, { borderColor: tone, backgroundColor: done ? c.statusSuccess : "transparent" }]}>
            {done ? <Icon name="Check" size={11} color={c.surface0} /> : now ? <View style={{ width: 8, height: 8, borderRadius: 4, backgroundColor: tone }} /> : null}
          </View>
          <Text style={{ color: now || done || stage === selected ? c.foreground : c.foregroundMuted, fontSize: 12, fontWeight: now || stage === selected ? "700" : "500" }}>{stage}</Text>
        </Pressable>
      </View>;
    })}
  </ScrollView>;
}

export function TicketDetails({ theme, serverUrl, ticket, projects, viewStage, onViewStage, actions, feedback, onPreview }: {
  theme: PluginSurfaceProps["theme"]; serverUrl: string; ticket: Ticket; projects: Snapshot["projects"]; viewStage: string; onViewStage(stage: string): void; actions: TicketActions;
  feedback: { tone: "danger" | "success"; text: string } | null; onPreview(attachment: Attachment): void;
}) {
  const c = theme.colors, wide = useWindowDimensions().width >= 960;
  // A trace link shows a stage and then focuses a check, review or pull request in it.
  const [focus, setFocus] = useState<Focus | null>(null);
  const showFromTrace = (stage: string, target: FocusTarget) => { onViewStage(stage); setFocus(prev => ({ ...target, seq: (prev?.seq ?? 0) + 1 })); };
  const pending = ticket.human_gates?.find(g => g.status === "pending");
  const failedWake = ticket.human_gates?.find(g => g.wakeup?.status === "failed");

  // Stage-specific banners belong to the current stage; Archived applies to the whole ticket.
  const onCurrentStage = viewStage === (ticket.stage ?? "");
  const banner = (() => {
    if (ticket.archived_at) return <Banner c={c} tone="muted" icon="Archive" title="Archived" text={`Archived ${new Date(ticket.archived_at).toLocaleString()}. Archived tickets are read-only; you can delete them from the side panel.`} />;
    if (!onCurrentStage) return null;
    if (pending) return <Banner c={c} tone="warning" icon="CircleAlert" title="Waiting for your acceptance"
      text="Check the agent's work and its checks below, then accept to let it move to the next stage."
      action={<PrimaryButton c={c} label={actions.accept.pendingId === pending.id ? "Saving acceptance…" : "Accept stage"} a11y={`Accept stage for ticket ${ticket.id}`}
        icon="Check" disabled={!!actions.accept.pendingId} onPress={() => actions.accept.run(pending.id)} />} />;
    if (ticket.review?.status === "escalated") return <Banner c={c} tone="warning" icon="Gavel" title="A review needs your decision"
      text={`${sentence(ticket.status_reason ?? "The agents could not agree on every finding")} Dismiss or uphold each escalated finding in the review below.`} />;
    const pr = ticket.pull_request;
    if (pr && pr.stage === ticket.stage && pr.status === "escalated") return <Banner c={c} tone="warning" icon="Gavel" title="The pull request needs your decision"
      text={`${sentence(pr.escalation ?? ticket.status_reason ?? "The agent could not finish the pull request")} Fix the cause, then resume the watch below.`} />;
    if (pr && pr.stage === ticket.stage && pr.status === "closed") return <Banner c={c} tone="warning" icon="GitPullRequestClosed" title={`Pull request #${pr.number} was closed without merging`}
      text="Reopen it on GitHub, resume to have the agent open a new one, or move the ticket on if the change landed another way." />;
    if (pr && pr.stage === ticket.stage && pr.status === "watching" && pr.ready) return <Banner c={c} tone="warning" icon="GitMerge" title={`Pull request #${pr.number} is ready to merge`}
      text="Checks pass and nothing is open. Merge it on GitHub; the ticket moves on once it is merged." />;
    if (failedWake) return <Banner c={c} tone="danger" icon="BellOff" title="Stage accepted, but the agent was not notified"
      text={failedWake.wakeup?.error ?? "Agency keeps retrying the wake-up."}
      action={<PrimaryButton c={c} label={actions.accept.pendingId === failedWake.id ? "Retrying…" : "Retry wake-up"} a11y={`Retry wake-up for ticket ${ticket.id}`}
        icon="RotateCw" disabled={!!actions.accept.pendingId} onPress={() => actions.accept.run(failedWake.id)} />} />;
    if (ticket.handoff?.status === "failed") return <Banner c={c} tone="danger" icon="TriangleAlert" title={`Handoff ${ticket.handoff.from_agent} → ${ticket.handoff.to_agent} failed`}
      text={`${ticket.handoff.error ?? "The next agent could not be started."} After ${ticket.handoff.attempts} attempts. Retry with: agency ticket transition ${ticket.id}`} />;
    // The side panel offers the agent thread, so these banners only explain.
    const status = ticketStatus(ticket), agent = ticket.agent;
    const question = answerableQuestion(ticket);
    if (question && ticket.question?.needs_admin && status === "awaiting_input") return <Banner c={c} tone="warning" icon="MessageCircleQuestion" title={`${question.label} needs your answer`}
      text={`${sentence(ticket.status_reason ?? "The worker asked a question")} Answer it in the conversation below; Agency wakes the worker with your answer.`} />;
    if (status === "awaiting_lead") return <Banner c={c} tone="muted" icon="Compass" title="Waiting for the project lead"
      text={`${sentence(ticket.status_reason ?? "The worker asked the project lead a question")} You can also answer it in the conversation below.`} />;
    if (status === "failed" && ticket.status_reason?.startsWith("Could not deliver")) return <Banner c={c} tone="danger" icon="TriangleAlert" title="A delivery keeps failing"
      text={`${sentence(ticket.status_reason)} Agency keeps retrying.`} />;
    if (status === "awaiting_input") return <Banner c={c} tone="warning" icon="MessageSquare"
      title={ticket.agent_state?.pending_permissions?.length ? "The agent needs your permission" : agent ? "The agent is waiting for you" : "No agent is working on this stage"}
      text={`${sentence(ticket.status_reason ?? "The ticket is not moving")}${agent ? " Open the agent thread to answer or tell it how to continue." : ""}`} />;
    if (status === "awaiting_external") return <Banner c={c} tone="muted" icon="Clock" title="Waiting for CI or reviewers"
      text={sentence(ticket.status_reason ?? "Waiting for something outside Agency")} />;
    if (status === "failed" && ticket.pull_request?.poll_error) return <Banner c={c} tone="danger" icon="TriangleAlert" title="Agency cannot watch the pull request"
      text={`${sentence(ticket.pull_request.poll_error)} Polling continues and recovers by itself once GitHub answers.`} />;
    if (ticket.stage === "done" && ticket.status_reason?.startsWith("Retro request")) return <Banner c={c} tone="warning" icon="TriangleAlert" title="A retro request could not be delivered"
      text={`${sentence(ticket.status_reason)} Ask again in the Retros section below.`} />;
    if (status === "failed") return <Banner c={c} tone="danger" icon="TriangleAlert" title="The agent stopped"
      text={`${sentence(ticket.status_reason ?? "The agent session is no longer running")} Open the agent thread to investigate.`} />;
    return null;
  })();
  const accepted = ticket.human_gates?.filter(g => g.status === "accepted" && g.wakeup?.status !== "failed") ?? [];

  const side = <View style={{ gap: 18, width: wide ? 260 : undefined }}>
    <MainAction c={c} ticket={ticket} actions={actions} />
    <ManageTicket key={`${ticket.id}:${!!ticket.archived_at}`} c={c} ticket={ticket} actions={actions} />
    <View style={{ gap: 10 }}>
      {ticket.handoff && ticket.handoff.status !== "sent" && ticket.handoff.status !== "failed" && <Property c={c} label="Handoff" value={`${ticket.handoff.from_agent} → ${ticket.handoff.to_agent}: ${ticket.handoff.status}`} />}
      {accepted.map(g => <Property key={g.id} c={c} label="Accepted" value={`${g.stage} → ${g.to}${g.wakeup ? ` · agent ${g.wakeup.status.replaceAll("_", " ")}` : ""}`} tone={c.statusSuccess} />)}
      <Property c={c} label="Status" value={statusLabels[ticketStatus(ticket)]} tone={statusTone(c, ticketStatus(ticket))} title={ticket.status_reason} />
      {createdByLabel(ticket) && <Property c={c} label="Created by" value={createdByLabel(ticket) ?? ""} />}
      <Property c={c} label="Created" value={relativeTime(ticket.created_at)} title={new Date(ticket.created_at).toLocaleString()} />
      <Property c={c} label="Updated" value={relativeTime(ticket.updated_at)} title={new Date(ticket.updated_at).toLocaleString()} />
    </View>
    <AgentList c={c} ticket={ticket} actions={actions} />
  </View>;

  const main = <View style={{ flex: wide ? 1 : undefined, minWidth: 0, gap: 26 }}>
    {!!ticket.description.trim() && <Collapsible c={c} title="Description" defaultOpen><Markdown>{ticket.description}</Markdown></Collapsible>}
    <StagePanel key={`${serverUrl}:${ticket.id}:${viewStage}`} theme={theme} serverUrl={serverUrl} ticket={ticket} projects={projects} stage={viewStage} actions={actions} onPreview={onPreview} focus={focus} />
    <Trace c={c} serverUrl={serverUrl} ticket={ticket} actions={{ openAgent: actions.openAgent, show: showFromTrace }} />
  </View>;

  return <View style={{ gap: 20 }}>
    {feedback && <View accessibilityRole="alert" style={[s.feedback, { borderColor: feedback.tone === "danger" ? c.statusDanger : c.statusSuccess }]}>
      <Text style={{ color: feedback.tone === "danger" ? c.statusDanger : c.statusSuccess, fontSize: 13 }}>{feedback.text}</Text>
    </View>}
    {banner}
    {wide ? <View style={{ flexDirection: "row", gap: 32, alignItems: "flex-start" }}>{main}<View style={[s.sidePanel, { borderColor: c.border, backgroundColor: c.surface0 }]}>{side}</View></View>
      : <View style={{ gap: 24 }}><View style={[s.sidePanel, { borderColor: c.border, backgroundColor: c.surface0 }]}>{side}</View>{main}</View>}
  </View>;
}

function MainAction({ c, ticket, actions }: { c: Colors; ticket: Ticket; actions: TicketActions }) {
  const phase = ticketPhase(ticket);
  if (phase === "backlog" && actions.dispatch && !ticket.agent) return <View style={{ gap: 6 }}>
    <PrimaryButton c={c} label={actions.dispatch.pending ? "Starting agent…" : "Dispatch agent"} a11y={`Dispatch agent for ticket ${ticket.id}`} icon="Play" wide
      disabled={actions.dispatch.pending || !actions.dispatch.allowed} onPress={actions.dispatch.run} />
    {!actions.dispatch.allowed && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Configure the Paseo project in this workflow to dispatch an agent.</Text>}
  </View>;
  if (phase === "done" && collectingRetrosLabel(ticket)) return <ArchiveAnyway c={c} ticket={ticket} actions={actions} />;
  if (phase === "done") return <PrimaryButton c={c} label={actions.archive.pending ? "Archiving…" : "Archive ticket"} a11y={`Archive ticket ${ticket.id}`} icon="Archive" wide secondary
    disabled={actions.archive.pending} onPress={() => actions.archive.run()} />;
  if (ticket.agent) {
    const agent = ticket.agent, opening = actions.openAgent.openingId === agent.agent_id;
    return <PrimaryButton c={c} label={opening ? "Opening…" : actions.openAgent.canOpen(agent) ? "Open agent thread" : actions.openAgent.label(agent)} a11y={`Open agent thread for ticket ${ticket.id}`}
      icon="MessageSquare" wide secondary={phase !== "active"} disabled={!actions.openAgent.canOpen(agent) || !!actions.openAgent.openingId} onPress={() => actions.openAgent.run(agent)} />;
  }
  return null;
}

/**
 * A done ticket whose retros are still being collected cannot be archived
 * normally: Archive shows the pending count, and Archive anyway, after a
 * confirmation, discards the outstanding requests.
 */
function ArchiveAnyway({ c, ticket, actions }: { c: Colors; ticket: Ticket; actions: TicketActions }) {
  const [confirming, setConfirming] = useState(false);
  const pending = actions.archive.pending;
  return <View style={{ gap: 8 }}>
    <PrimaryButton c={c} label={collectingRetrosLabel(ticket) ?? ""} a11y={`Collecting retros for ticket ${ticket.id}`} icon="Archive" wide secondary disabled onPress={() => {}} />
    {!confirming ? <PrimaryButton c={c} label="Archive anyway" a11y={`Archive ticket ${ticket.id} anyway`} icon="Archive" wide secondary disabled={pending} onPress={() => setConfirming(true)} />
      : <View accessibilityRole="alert" style={[s.confirm, { borderColor: c.statusWarning }]}>
        <Text style={{ color: c.foreground, fontSize: 12, lineHeight: 17 }}>Archive without waiting? The outstanding retro requests are canceled and the agents that have not answered lose their sessions with the workspace, so their retros are lost. The ticket's history is kept.</Text>
        <View style={[s.row, { gap: 8, justifyContent: "flex-end" }]}>
          <Pressable accessibilityRole="button" accessibilityLabel={`Keep ticket ${ticket.id}`} disabled={pending} onPress={() => setConfirming(false)} style={s.confirmButton}>
            <Text style={{ color: c.foreground, fontSize: 12 }}>Keep</Text>
          </Pressable>
          <Pressable accessibilityRole="button" accessibilityLabel={`Confirm archive ticket ${ticket.id} anyway`} disabled={pending} onPress={() => actions.archive.run(true)} style={s.confirmButton}>
            <Text style={{ color: c.statusWarning, fontSize: 12, fontWeight: "700" }}>{pending ? "Archiving…" : "Archive anyway"}</Text>
          </Pressable>
        </View>
      </View>}
  </View>;
}

/**
 * Archive for unfinished tickets (done tickets archive from the main action) and
 * delete for archived ones. Both ask for confirmation first.
 */
function ManageTicket({ c, ticket, actions }: { c: Colors; ticket: Ticket; actions: TicketActions }) {
  const [confirming, setConfirming] = useState(false);
  const archived = !!ticket.archived_at;
  if (!archived && ticketPhase(ticket) === "done") return null;
  const action = archived ? actions.delete : actions.archive;
  const verb = archived ? "Delete" : "Archive";
  if (!confirming) return <PrimaryButton c={c} label={`${verb} ticket`} a11y={`${verb} ticket ${ticket.id}`} icon={archived ? "Trash2" : "Archive"} wide secondary
    disabled={action.pending} onPress={() => setConfirming(true)} />;
  const message = archived ? "Permanently delete this ticket with its history and files? This cannot be undone."
    : ticket.agent ? "Archive this unfinished ticket? Agency archives its Paseo workspace, which stops its agents. The ticket's history is kept."
    : "Archive this unfinished ticket? It leaves the board; its history is kept.";
  return <View accessibilityRole="alert" style={[s.confirm, { borderColor: archived ? c.statusDanger : c.statusWarning }]}>
    <Text style={{ color: c.foreground, fontSize: 12, lineHeight: 17 }}>{message}</Text>
    <View style={[s.row, { gap: 8, justifyContent: "flex-end" }]}>
      <Pressable accessibilityRole="button" accessibilityLabel={`Keep ticket ${ticket.id}`} disabled={action.pending} onPress={() => setConfirming(false)} style={s.confirmButton}>
        <Text style={{ color: c.foreground, fontSize: 12 }}>Keep</Text>
      </Pressable>
      <Pressable accessibilityRole="button" accessibilityLabel={`Confirm ${verb.toLowerCase()} ticket ${ticket.id}`} disabled={action.pending} onPress={() => action.run()} style={s.confirmButton}>
        <Text style={{ color: archived ? c.statusDanger : c.statusWarning, fontSize: 12, fontWeight: "700" }}>{action.pending ? `${verb === "Delete" ? "Deleting" : "Archiving"}…` : verb}</Text>
      </Pressable>
    </View>
  </View>;
}

function AgentList({ c, ticket, actions }: { c: Colors; ticket: Ticket; actions: TicketActions }) {
  const agents = ticket.agents?.length ? ticket.agents : ticket.agent ? [ticket.agent] : [];
  if (!agents.length) return null;
  return <View style={{ gap: 8 }}>
    <Text style={[s.label, { color: c.foregroundMuted }]}>AGENTS</Text>
    {agents.map(agent => {
      const current = agent.agent_id === ticket.agent?.agent_id;
      return <View key={agent.agent_id} style={[s.row, { gap: 8 }]}>
        <View style={{ width: 7, height: 7, borderRadius: 4, backgroundColor: current && !ticket.terminal ? statusTone(c, ticketStatus(ticket)) ?? c.statusSuccess : c.foregroundMuted }} />
        <View style={{ flex: 1, minWidth: 0 }}>
          <Text numberOfLines={1} style={{ color: c.foreground, fontSize: 13, fontWeight: "600" }}>{agent.name ?? "Paseo agent"}</Text>
          <Text numberOfLines={1} selectable style={{ color: c.foregroundMuted, fontSize: 11 }}>{current ? ["Current", agentStateLabel(ticket)].filter(Boolean).join(" · ") : "Previous"} · {agent.agent_id.slice(0, 8)}</Text>
        </View>
        <IconAction c={c} icon="MessageSquare" label={actions.openAgent.canOpen(agent) ? "Open thread" : actions.openAgent.label(agent)} a11y={`Open ${agent.name} agent for ticket ${ticket.id}`}
          disabled={!actions.openAgent.canOpen(agent) || !!actions.openAgent.openingId} busy={actions.openAgent.openingId === agent.agent_id} onPress={() => actions.openAgent.run(agent)} />
      </View>;
    })}
  </View>;
}

const sentence = (text: string) => text.replace(/\.?$/, ".");

function statusTone(c: Colors, status: TicketStatus) {
  return ({ working: c.accent, awaiting_external: c.foregroundMuted, awaiting_lead: c.foregroundMuted, awaiting_gate: c.statusWarning, awaiting_input: c.statusWarning, failed: c.statusDanger, done: c.statusSuccess } as Partial<Record<TicketStatus, string>>)[status];
}

/** Reviews exist only when the ticket has one or its workflow asks for one. */
function reviewsPossible(ticket: Ticket, projects: Snapshot["projects"]) {
  if (ticket.review || ticket.handoff?.purpose?.startsWith("review")) return true;
  const workflow = ticket.workflow ? projects.find(p => p.metadata.project === ticket.project)?.spec.workflows[ticket.workflow] : undefined;
  return !!workflow?.stages.some(st => st.verification?.review);
}

const passed = (status: string) => ["passed", "succeeded", "success", "ok"].includes(status);
const failed = (status: string) => ["failed", "error", "timeout", "timed_out", "blocked"].includes(status);

/**
 * Checks, gates, files and agent instructions for one stage. Checks and gates
 * come from the transition attempts made from the stage.
 */
function StagePanel({ theme, serverUrl, ticket, projects, stage, actions, onPreview, focus }: {
  theme: PluginSurfaceProps["theme"]; serverUrl: string; ticket: Ticket; projects: Snapshot["projects"]; stage: string; actions: TicketActions; onPreview(attachment: Attachment): void; focus: Focus | null;
}) {
  const c = theme.colors;
  const verifications = useRpc(listVerifications), files = useRpc(listAttachments);
  const history = useQuery(verificationsQuery(verifications, serverUrl, ticket));
  // Shares its cache with the attachment list below.
  const attachments = useQuery({ queryKey: ["attachments", serverUrl, ticket.id], queryFn: () => files({ serverUrl, ticketId: ticket.id }), retry: false, refetchInterval: 5000 }).data ?? [];
  const reviewsRpc = useRpc(listReviews);
  const reviewHistory = useQuery({ ...reviewsQuery(reviewsRpc, serverUrl, ticket), enabled: reviewsPossible(ticket, projects) });
  const { current: review, earlier } = stageReviews(reviewHistory.data ?? [], stage);
  const otherStages = (reviewHistory.data ?? []).filter(r => r.stage !== stage);
  const isCurrent = stage === ticket.stage;
  const pullRequest = ticket.pull_request?.stage === stage ? ticket.pull_request : undefined;
  const attempts = (history.data ?? []).filter(a => a.from === stage).reverse();
  const checkCount = attempts.reduce((sum, a) => sum + (a.checks?.length ?? 0), 0);
  const definition = ticket.workflow ? projects.find(p => p.metadata.project === ticket.project)?.spec.workflows[ticket.workflow] : undefined;
  const gates = isCurrent && ticket.human_gates?.length ? ticket.human_gates : attempts.find(a => a.gates?.length)?.gates ?? [];
  const moveOn = isCurrent && !pullRequest && canMoveOn(ticket, definition);
  const instructions = isCurrent && ticket.prompt ? ticket.prompt : definition?.stages.find(st => st.name === stage)?.prompt;
  // Files without a stage are shown with the current stage.
  const showsFile = (attachment: Attachment) => attachment.stage === stage || (isCurrent && !attachment.stage);
  const fileCount = attachments.filter(showsFile).length;
  const prFocus = focus?.kind === "pull_request", reviewFocus = focus?.kind === "review" ? focus : undefined;
  const prRef = useScrollInto(prFocus, focus?.seq ?? 0);
  const reviewRef = useScrollInto(!!review && reviewFocus?.reviewId === review.id, focus?.seq ?? 0);
  const checkFocus = focus?.kind === "check" ? focus : undefined;
  return <View style={{ gap: 26 }}>
    {history.error && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 13 }}>{history.error instanceof Error ? history.error.message : "Could not load checks."}</Text>}
    {reviewHistory.error && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 13 }}>{reviewHistory.error instanceof Error ? reviewHistory.error.message : "Could not load reviews."}</Text>}
    {pullRequest && <View ref={prRef} style={{ gap: 10 }}>
      <Text style={{ color: c.foregroundMuted, fontSize: 11, fontWeight: "700", letterSpacing: 0.8 }}>PULL REQUEST</Text>
      <PullRequestPanel c={c} serverUrl={serverUrl} summary={pullRequest} actions={actions.pullRequest} canResume={isCurrent && canResumePullRequest(ticket)} canMoveOn={isCurrent && canMoveOn(ticket, definition)} />
    </View>}
    {moveOn && <MoveOnPanel c={c} actions={actions.pullRequest} />}
    {review && <View ref={reviewRef} style={{ gap: 10 }}>
      <Text style={{ color: c.foregroundMuted, fontSize: 11, fontWeight: "700", letterSpacing: 0.8 }}>REVIEW</Text>
      <ReviewCard c={c} review={review} actions={actions.review} />
    </View>}
    <Conversation c={c} serverUrl={serverUrl} ticket={ticket} stage={stage} isCurrent={isCurrent} actions={actions.conversation} />
    <Retros c={c} serverUrl={serverUrl} ticket={ticket} />
    <ReviewHistory c={c} reviews={earlier} actions={actions.review} title="Earlier reviews of this stage" focus={reviewFocus} />
    {!review && <ReviewHistory c={c} reviews={otherStages} actions={actions.review} title="Review history" focus={reviewFocus} />}
    {checkCount > 0 && <Collapsible c={c} title="Checks" count={checkCount} defaultOpen forceOpen={checkFocus?.seq}>
      {attempts.filter(a => a.checks?.length).map(attempt => <View key={attempt.id} style={{ gap: 6 }}>
        <View style={[s.row, { gap: 8 }]}>
          <AttemptOutcome c={c} attempt={attempt} />
          <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{relativeTime(attempt.finished_at ?? attempt.started_at)}</Text>
        </View>
        <AttemptChecks c={c} attempt={attempt} focus={checkFocus?.attemptId === attempt.id ? checkFocus : undefined} />
      </View>)}
    </Collapsible>}
    {gates.length > 0 && <Collapsible c={c} title="Gates" count={gates.length} defaultOpen>
      <View style={[s.list, { borderColor: c.border }]}>{gates.map((gate, i) => <View key={gate.id} style={[s.row, s.listRow, { borderTopWidth: i ? 1 : 0, borderTopColor: c.border }]}>
        <Icon name={gate.status === "accepted" ? "CircleCheck" : "CircleAlert"} size={16} color={gate.status === "accepted" ? c.statusSuccess : c.statusWarning} />
        <Text style={{ flex: 1, color: c.foreground, fontSize: 13, fontWeight: "600" }}>{gate.name}</Text>
        <Text style={{ color: gate.status === "accepted" ? c.statusSuccess : c.statusWarning, fontSize: 12, fontWeight: "600" }}>
          {gate.status === "accepted" ? `Accepted${gate.accepted_at ? ` ${relativeTime(gate.accepted_at)}` : ""}${gate.wakeup ? ` · agent ${gate.wakeup.status.replaceAll("_", " ")}` : ""}` : "Pending"}
        </Text>
      </View>)}</View>
    </Collapsible>}
    {fileCount > 0 && <Collapsible c={c} title="Files" count={fileCount} defaultOpen>
      <Attachments serverUrl={serverUrl} ticketId={ticket.id} theme={theme} onPreview={onPreview} embedded filter={showsFile} />
    </Collapsible>}
    {!!instructions && <Collapsible c={c} title="Agent instructions" indent><Markdown>{instructions}</Markdown></Collapsible>}
  </View>;
}

function AttemptChecks({ c, attempt, focus }: { c: Colors; attempt: Verification; focus?: { index: number; seq: number } }) {
  const checks = attempt.checks ?? [];
  return <View style={{ gap: 8 }}>
    <View style={[s.list, { borderColor: c.border }]}>{checks.map((check, i) => <CheckRow key={`${check.name}-${i}`} c={c} check={check} first={i === 0} focusSeq={focus?.index === i ? focus.seq : undefined} />)}</View>
    {/* Waiting-for-human errors are instructions to the agent, not failures. */}
    {!!attempt.error && attempt.status !== "waiting_for_human" && !checks.some(check => failed(check.status)) &&
      <Text selectable style={{ color: c.statusDanger, fontSize: 12 }}>{attempt.error}</Text>}
  </View>;
}

// Checks passed and a human gate opened: the banner covers the waiting, so show the check result.
function outcome(attempt: Verification) {
  if (passed(attempt.status) || attempt.status === "waiting_for_human") return { icon: "CircleCheck", label: "Passed", tone: "success" as const };
  if (failed(attempt.status)) return { icon: "CircleX", label: "Failed", tone: "danger" as const };
  return { icon: "CircleDashed", label: attempt.status.replaceAll("_", " "), tone: "muted" as const };
}

function AttemptOutcome({ c, attempt }: { c: Colors; attempt: Verification }) {
  const o = outcome(attempt);
  const color = { warning: c.statusWarning, success: c.statusSuccess, danger: c.statusDanger, muted: c.foregroundMuted }[o.tone];
  return <View style={[s.row, { gap: 5 }]}>
    <Icon name={o.icon} size={14} color={color} />
    <Text style={{ color, fontSize: 12, fontWeight: "600" }}>{o.label}</Text>
  </View>;
}

function CheckRow({ c, check, first, focusSeq }: { c: Colors; check: NonNullable<Verification["checks"]>[number]; first: boolean; focusSeq?: number }) {
  const ok = passed(check.status), bad = failed(check.status);
  const [open, setOpen] = useState(bad || focusSeq !== undefined);
  useEffect(() => { if (focusSeq !== undefined) setOpen(true); }, [focusSeq]);
  const ref = useScrollInto(focusSeq !== undefined, focusSeq ?? 0);
  const output = [check.stdout, check.stderr].filter(Boolean).join("\n").trimEnd();
  return <View ref={ref} style={{ borderTopWidth: first ? 0 : 1, borderTopColor: c.border }}>
    <Pressable accessibilityRole="button" accessibilityLabel={`Check ${check.name}: ${check.status}`} accessibilityState={{ expanded: open }} onPress={() => setOpen(!open)}
      style={({ hovered }: { pressed: boolean; hovered?: boolean }) => [s.row, s.checkRow, { backgroundColor: hovered ? c.surface2 : "transparent" }]}>
      <Icon name={ok ? "CircleCheck" : bad ? "CircleX" : "CircleDashed"} size={16} color={ok ? c.statusSuccess : bad ? c.statusDanger : c.foregroundMuted} />
      <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
        <Text numberOfLines={1} style={{ color: c.foreground, fontSize: 13, fontWeight: "600" }}>{check.name}</Text>
        <Text numberOfLines={1} style={[s.mono, { color: c.foregroundMuted }]}>{check.kind === "attachment" ? "Attachment uploaded in this stage" : check.command}</Text>
      </View>
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{check.exit_code !== undefined && !ok ? `exit ${check.exit_code} · ` : ""}{formatDuration(check.duration_ms)}</Text>
      <Icon name={open ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
    </Pressable>
    {open && <View style={[s.output, { backgroundColor: c.surface2 }]}>
      {!!check.error && <Text selectable style={[s.mono, { color: c.statusDanger }]}>{check.error}</Text>}
      <Text selectable style={[s.mono, { color: c.foreground }]}>{output || "No output."}</Text>
      {(check.stdout_truncated || check.stderr_truncated) && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Earlier output was dropped; the last 32 KiB are kept.</Text>}
    </View>}
  </View>;
}

const formatDuration = (ms: number) => ms < 1000 ? `${Math.round(ms)} ms` : ms < 60_000 ? `${(ms / 1000).toFixed(1)} s` : `${Math.round(ms / 60_000)} min`;

function Banner({ c, tone, icon, title, text, action }: { c: Colors; tone: "warning" | "danger" | "muted"; icon: string; title: string; text: string; action?: ReactNode }) {
  const color = tone === "warning" ? c.statusWarning : tone === "danger" ? c.statusDanger : c.foregroundMuted;
  return <View style={[s.banner, { borderColor: color, backgroundColor: c.surface0 }]}>
    <Icon name={icon} size={18} color={color} />
    <View style={{ flex: 1, minWidth: 200, gap: 3 }}>
      <Text style={{ color: c.foreground, fontSize: 14, fontWeight: "700" }}>{title}</Text>
      <Text selectable style={{ color: c.foregroundMuted, fontSize: 13, lineHeight: 18 }}>{text}</Text>
    </View>
    {action}
  </View>;
}

function PrimaryButton({ c, label, a11y, icon, onPress, disabled, wide, secondary }: {
  c: Colors; label: string; a11y: string; icon: string; onPress(): void; disabled?: boolean; wide?: boolean; secondary?: boolean;
}) {
  const fg = secondary ? c.foreground : c.accentForeground;
  return <Pressable accessibilityRole="button" accessibilityLabel={a11y} accessibilityState={{ disabled: !!disabled }} disabled={disabled} onPress={onPress}
    style={({ pressed }) => [s.primary, { alignSelf: wide ? "stretch" : "flex-start", backgroundColor: secondary ? c.surface1 : c.accent, borderColor: secondary ? c.border : c.accent, opacity: disabled ? 0.5 : pressed ? 0.75 : 1 }]}>
    <Icon name={icon} size={15} color={fg} />
    <Text style={{ color: fg, fontSize: 13, fontWeight: "700" }}>{label}</Text>
  </Pressable>;
}

function Property({ c, label, value, tone, title }: { c: Colors; label: string; value: string; tone?: string; title?: string }) {
  return <View style={[s.row, { alignItems: "flex-start", gap: 12 }]}>
    <Text style={{ width: 70, color: c.foregroundMuted, fontSize: 12 }}>{label}</Text>
    <Text selectable accessibilityHint={title} style={{ flex: 1, color: tone ?? c.foreground, fontSize: 12, fontWeight: "600" }}>{value}</Text>
  </View>;
}

function Collapsible({ c, title, count, defaultOpen = false, indent = false, forceOpen, children }: {
  c: Colors; title: string; count?: number; defaultOpen?: boolean; indent?: boolean; children: ReactNode;
  /** Opens the section each time this changes to a number. */
  forceOpen?: number;
}) {
  const [open, setOpen] = useState(defaultOpen);
  useEffect(() => { if (forceOpen !== undefined) setOpen(true); }, [forceOpen]);
  return <View style={{ gap: 10 }}>
    <Pressable accessibilityRole="button" accessibilityLabel={title} accessibilityState={{ expanded: open }} onPress={() => setOpen(!open)} style={[s.row, { gap: 6, alignSelf: "flex-start" }]}>
      <Icon name={open ? "ChevronDown" : "ChevronRight"} size={14} color={c.foregroundMuted} />
      <Text style={[s.label, { color: c.foregroundMuted }]}>{title.toUpperCase()}</Text>
      {count !== undefined && <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{count}</Text>}
    </Pressable>
    {open && (indent ? <View style={[s.instructions, { borderColor: c.border }]}>{children}</View> : <View style={{ gap: 10 }}>{children}</View>)}
  </View>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 10 },
  confirm: { borderWidth: 1, borderRadius: 8, padding: 10, gap: 8 },
  confirmButton: { paddingHorizontal: 8, paddingVertical: 6 },
  label: { fontSize: 11, fontWeight: "700", letterSpacing: 0.8 },
  link: { gap: 5, paddingHorizontal: 6, paddingVertical: 2, borderRadius: 6 },
  step: { width: 18, height: 18, borderRadius: 9, borderWidth: 2, alignItems: "center", justifyContent: "center" },
  feedback: { borderWidth: 1, borderRadius: 8, padding: 10 },
  banner: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", gap: 14, borderWidth: 1, borderLeftWidth: 4, borderRadius: 10, padding: 14 },
  sidePanel: { borderWidth: 1, borderRadius: 12, padding: 16 },
  primary: { flexDirection: "row", alignItems: "center", justifyContent: "center", gap: 8, borderWidth: 1, borderRadius: 8, paddingHorizontal: 14, minHeight: 38 },
  checkRow: { paddingHorizontal: 12, paddingVertical: 10 },
  output: { paddingHorizontal: 14, paddingVertical: 10, gap: 6 },
  mono: { fontFamily: "monospace", fontSize: 12, lineHeight: 17 },
  instructions: { borderLeftWidth: 2, paddingLeft: 12 },
  stepTab: { gap: 6, paddingHorizontal: 8, paddingVertical: 4, borderRadius: 8, borderWidth: 1 },
  list: { borderWidth: 1, borderRadius: 10, overflow: "hidden" },
  listRow: { paddingHorizontal: 12, paddingVertical: 10 },
});
