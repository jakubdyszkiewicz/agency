/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type TicketQuestion = {
    ticket_id: number;
    project?: string;
    ticket_title?: string;
    number: number;
    /**
     * Per-ticket identifier such as Q1.
     */
    label: string;
    stage: string;
    /**
     * The named agent that asked.
     */
    agent_name: string;
    body: string;
    status: TicketQuestion.status;
    escalation?: string;
    escalated_by?: string;
    answer?: string;
    answered_by?: string;
    cancel_reason?: string;
    /**
     * The question waits for an admin, either escalated or open without a running lead.
     */
    needs_admin?: boolean;
    /**
     * Why delivery to the project lead keeps failing.
     */
    delivery_error?: string;
    created_at: string;
    finished_at?: string;
};
export namespace TicketQuestion {
    export enum status {
        OPEN = 'open',
        ESCALATED = 'escalated',
        ANSWERED = 'answered',
        CANCELED = 'canceled',
    }
}

