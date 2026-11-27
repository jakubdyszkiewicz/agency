/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type Attachment = {
    /**
     * Commit associated with the attachment when uploaded.
     */
    commit?: string;
    created_at: string;
    filename: string;
    id: number;
    mime: string;
    size: number;
    /**
     * Ticket stage associated with the attachment when uploaded.
     */
    stage?: string;
    ticket_id: number;
};

