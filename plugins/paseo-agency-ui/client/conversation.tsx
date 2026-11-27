import { useRpc } from "@getpaseo/plugin/client";
import { useQuery } from "@tanstack/react-query";
import { StyleSheet, Text, View } from "react-native";
import { Chip, type Colors } from "./ui";
import { AnswerForm, MessageForm } from "./lead";
import { answerableQuestion, canMessageWorker, conversationOf, getConversation, relativeTime, senderLabel, type Message, type Question, type Ticket } from "../shared/board";

export type ConversationActions = {
  /** The question being answered, if any. */
  answering: number | null;
  answer(question: Question, body: string): void;
  sending: boolean;
  send(body: string, interrupt: boolean): void;
};

const questionTone = (q: Question) => q.status === "answered" ? "success" : q.status === "canceled" ? "muted" : q.needs_admin ? "warning" : "accent";
const messageTone = (m: Message) => m.status === "delivered" ? "success" : m.status === "canceled" ? "muted" : m.status === "unrouted" ? "warning" : "accent";
const messageStatus = (m: Message) => m.status === "unrouted" ? "kept on the ticket" : m.status;

function QuestionEntry({ c, q }: { c: Colors; q: Question }) {
  return <View style={[s.entry, { borderColor: c.border, backgroundColor: c.surface0 }]}>
    <View style={[s.row, { flexWrap: "wrap" }]}>
      <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>{q.label}</Text>
      <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>the {q.agent_name} agent asks</Text>
      <View style={{ flex: 1 }} />
      <Chip c={c} label={q.status === "open" && q.needs_admin ? "open, no lead running" : q.status} tone={questionTone(q)} />
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{relativeTime(q.created_at)}</Text>
    </View>
    <Text selectable style={{ color: c.foreground, fontSize: 13, lineHeight: 18 }}>{q.body}</Text>
    {!!q.escalation && <Text selectable style={{ color: c.statusWarning, fontSize: 12 }}>{q.escalated_by ? "Escalated by the lead: " : ""}{q.escalation}</Text>}
    {!!q.answer && <View style={[s.answer, { borderLeftColor: c.statusSuccess }]}>
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>Answered by {/\/lead\//.test(q.answered_by ?? "") ? "the project lead" : `admin ${(q.answered_by ?? "").replace(/^admin\//, "")}`}</Text>
      <Text selectable style={{ color: c.foreground, fontSize: 13, lineHeight: 18 }}>{q.answer}</Text>
    </View>}
    {!!q.cancel_reason && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>Canceled: {q.cancel_reason}</Text>}
    {!!q.delivery_error && <Text selectable style={{ color: c.statusDanger, fontSize: 12 }}>Could not deliver to the lead: {q.delivery_error}</Text>}
  </View>;
}

function MessageEntry({ c, m }: { c: Colors; m: Message }) {
  return <View style={[s.entry, { borderColor: c.border, backgroundColor: c.surface0 }]}>
    <View style={[s.row, { flexWrap: "wrap" }]}>
      <Text style={{ color: c.foreground, fontSize: 13, fontWeight: "700" }}>{m.label}</Text>
      <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>from {senderLabel(m)}{m.direction === "to_worker" ? ` to the ${m.agent_name ?? "worker"} agent` : " to the lead"}{m.interrupt ? " · interrupting" : ""}</Text>
      <View style={{ flex: 1 }} />
      <Chip c={c} label={messageStatus(m)} tone={messageTone(m)} />
      <Text style={{ color: c.foregroundMuted, fontSize: 11 }}>{relativeTime(m.created_at)}</Text>
    </View>
    <Text selectable style={{ color: c.foreground, fontSize: 13, lineHeight: 18 }}>{m.body}</Text>
    {!!m.cancel_reason && <Text style={{ color: c.foregroundMuted, fontSize: 12 }}>{m.status === "canceled" ? "Canceled: " : ""}{m.cancel_reason}</Text>}
  </View>;
}

/** Questions and messages of the selected stage, with the admin's answer and message forms. */
export function Conversation({ c, serverUrl, ticket, stage, isCurrent, actions }: { c: Colors; serverUrl: string; ticket: Ticket; stage: string; isCurrent: boolean; actions: ConversationActions }) {
  const read = useRpc(getConversation);
  const query = useQuery({
    queryKey: ["agency-conversation", serverUrl, ticket.id, ticket.updated_at, ticket.question?.number, ticket.question?.status, ticket.handoff?.id],
    queryFn: () => read({ serverUrl, ticketId: ticket.id }), refetchInterval: 5000, retry: false, placeholderData: previous => previous,
  });
  const entries = conversationOf(stage, query.data?.questions ?? [], query.data?.messages ?? []);
  const answerable = isCurrent ? answerableQuestion(ticket) : undefined;
  const writable = isCurrent && canMessageWorker(ticket);
  if (!entries.length && !answerable && !writable) return null;
  return <View accessibilityLabel="Conversation" style={{ gap: 10 }}>
    <Text style={{ color: c.foregroundMuted, fontSize: 11, fontWeight: "700", letterSpacing: 0.8 }}>CONVERSATION</Text>
    {query.error && <Text accessibilityRole="alert" style={{ color: c.statusDanger, fontSize: 12 }}>{query.error instanceof Error ? query.error.message : "Could not load the conversation."}</Text>}
    {entries.map(e => e.kind === "question" ? <QuestionEntry key={`q${e.question.number}`} c={c} q={e.question} /> : <MessageEntry key={`m${e.message.number}`} c={c} m={e.message} />)}
    {answerable && <AnswerForm key={answerable.number} c={c} question={answerable} pending={actions.answering === answerable.number} onAnswer={body => actions.answer(answerable, body)} />}
    {writable && <MessageForm c={c} pending={actions.sending} onSend={actions.send} />}
  </View>;
}

const s = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", gap: 8 },
  entry: { borderWidth: 1, borderRadius: 8, padding: 12, gap: 6 },
  answer: { borderLeftWidth: 2, paddingLeft: 10, gap: 3 },
});
