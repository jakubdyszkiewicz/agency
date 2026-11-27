/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Agent } from './Agent.ts';
import type { AgentHandoff } from './AgentHandoff.ts';
import type { AgentState } from './AgentState.ts';
import type { HumanGate } from './HumanGate.ts';
import type { PullRequestSummary } from './PullRequestSummary.ts';
import type { RetroRequest } from './RetroRequest.ts';
import type { ReviewSummary } from './ReviewSummary.ts';
import type { TicketQuestion } from './TicketQuestion.ts';
import type { TicketStatus } from './TicketStatus.ts';
import type { Verification } from './Verification.ts';
import type { VerificationResult } from './VerificationResult.ts';
export type Ticket = {
    agent?: Agent;
    archived_at?: string;
    created_at: string;
    description: string;
    human_gates?: Array<HumanGate> | null;
    id: number;
    /**
     * Stages reachable from the current stage.
     */
    next_stages?: Array<string> | null;
    previous_stage?: string;
    project?: string;
    /**
     * Guidance for the ticket’s current workflow stage.
     */
    prompt?: string;
    stage?: string;
    terminal?: boolean;
    title: string;
    updated_at: string;
    verification?: VerificationResult;
    workflow?: string;
    /**
     * Latest session for each named agent on this ticket.
     */
    agents?: Array<Agent>;
    handoff?: AgentHandoff;
    /**
     * When yield, end this turn; Agency activates the destination agent. No idle acknowledgement is required.
     */
    next_action?: Ticket.next_action;
    status: TicketStatus;
    /**
     * Why the ticket has its status, for example the pending gate or what the agent is waiting for.
     */
    status_reason?: string;
    agent_state?: AgentState;
    review?: ReviewSummary;
    pull_request?: PullRequestSummary;
    /**
     * Subject that created the ticket. Empty for tickets created before project leads.
     */
    created_by?: string;
    question?: TicketQuestion;
    /**
     * Number of retros on the ticket. Returned by getTicket to admins and the project lead; absent for workers and in board snapshots.
     */
    retro_count?: number;
    /**
     * Retro requests Agency sent to the ticket's stage agents, oldest first. Returned by getTicket to admins and the project lead; absent for workers and in board snapshots.
     */
    retro_requests?: Array<RetroRequest>;
    /**
     * Number of retro requests that block archiving the done ticket without force. Absent when none do.
     */
    retro_pending?: number;
    /**
     * What Agency verifies when the ticket leaves its current stage: command checks in order, the agent review, then human gates. From the latest applied project configuration. Absent when leaving the stage needs no verification, and for backlog, terminal and pull request stages, unassigned and archived tickets.
     */
    stage_verification?: Verification;
};
export namespace Ticket {
    /**
     * When yield, end this turn; Agency activates the destination agent. No idle acknowledgement is required.
     */
    export enum next_action {
        YIELD = 'yield',
    }
}

