/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Where the ticket is in its lifecycle, independent of its workflow stage.
 * AWF derives it on every read from the ticket, its gates and handoffs, and
 * the most recent observation of the current agent. It is not stored.
 *
 * - backlog: not started and no agent is linked.
 * - working: an agent is running, starting or receiving a handoff.
 * - awaiting_gate: a human gate waits for acceptance, or an escalated review
 * waits for an admin decision.
 * - awaiting_input: the current agent stopped without moving the ticket, is
 * waiting for a permission, or the stage has no agent.
 * - failed: a handoff or wake-up failed, or the agent session errored or
 * disappeared.
 * - done: the ticket reached its terminal stage.
 * - archived: the ticket is archived.
 */
export enum TicketStatus {
    BACKLOG = 'backlog',
    WORKING = 'working',
    AWAITING_GATE = 'awaiting_gate',
    AWAITING_INPUT = 'awaiting_input',
    FAILED = 'failed',
    DONE = 'done',
    ARCHIVED = 'archived',
}
