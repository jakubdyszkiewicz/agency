/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Where the ticket is in its lifecycle, independent of its workflow stage.
 * Agency derives it on every read from the ticket, its gates and handoffs, and
 * the most recent observation of the current agent. It is not stored.
 *
 * - backlog: not started and no agent is linked.
 * - working: an agent is running, starting or receiving a handoff.
 * - awaiting_lead: the agent asked a question and the project lead has it.
 * - awaiting_gate: a human gate waits for acceptance, an escalated review
 * waits for an admin decision, or a pull request is ready to merge or
 * escalated.
 * - awaiting_input: the current agent stopped without moving the ticket, is
 * waiting for a permission, the stage has no agent, or the pull request of
 * a pull request stage was closed without merging.
 * - awaiting_external: the ticket waits for something outside Agency that is not
 * an admin decision, such as CI or reviewers on GitHub.
 * - failed: a handoff or wake-up failed, or the agent session errored or
 * disappeared.
 * - done: the ticket reached its terminal stage.
 * - archived: the ticket is archived.
 */
export enum TicketStatus {
    BACKLOG = 'backlog',
    WORKING = 'working',
    AWAITING_LEAD = 'awaiting_lead',
    AWAITING_GATE = 'awaiting_gate',
    AWAITING_INPUT = 'awaiting_input',
    AWAITING_EXTERNAL = 'awaiting_external',
    FAILED = 'failed',
    DONE = 'done',
    ARCHIVED = 'archived',
}
