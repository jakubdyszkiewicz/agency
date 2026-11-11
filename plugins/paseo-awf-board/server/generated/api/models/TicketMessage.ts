/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type TicketMessage = {
    ticket_id: number;
    number: number;
    /**
     * Per-ticket identifier such as M1.
     */
    label: string;
    stage: string;
    /**
     * Authenticated subject of the sender.
     */
    sender: string;
    direction: TicketMessage.direction;
    /**
     * The named worker agent the message is from or for.
     */
    agent_name?: string;
    body: string;
    interrupt: boolean;
    status: TicketMessage.status;
    cancel_reason?: string;
    created_at: string;
    delivered_at?: string;
};
export namespace TicketMessage {
    export enum direction {
        TO_WORKER = 'to_worker',
        TO_LEAD = 'to_lead',
    }
    export enum status {
        PENDING = 'pending',
        DELIVERED = 'delivered',
        CANCELED = 'canceled',
        UNROUTED = 'unrouted',
    }
}

