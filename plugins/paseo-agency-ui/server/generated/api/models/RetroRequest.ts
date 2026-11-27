/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type RetroRequest = {
    id: string;
    /**
     * The stage agent asked.
     */
    agent_name: string;
    /**
     * Its Paseo session.
     */
    agent_id: string;
    status: RetroRequest.status;
    attempts: number;
    /**
     * Last delivery error.
     */
    error?: string;
    /**
     * Labels of retros this session submitted on the ticket.
     */
    retros: Array<string>;
    created_at: string;
};
export namespace RetroRequest {
    export enum status {
        PENDING = 'pending',
        DELIVERING = 'delivering',
        SENT = 'sent',
        FAILED = 'failed',
        CANCELED = 'canceled',
    }
}

