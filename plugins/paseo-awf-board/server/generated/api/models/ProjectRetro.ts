/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ProjectRetro = {
    ticket_id: number;
    ticket_title: string;
    ticket_workflow: string;
    /**
     * Whether the ticket is archived.
     */
    ticket_archived: boolean;
    number: number;
    /**
     * Per-ticket identifier such as R1.
     */
    label: string;
    /**
     * The ticket's stage when the retro was recorded.
     */
    stage: string;
    /**
     * Authenticated subject of the author.
     */
    author: string;
    /**
     * The named worker agent that wrote it; absent for an admin.
     */
    agent_name?: string;
    /**
     * Runtime session of the worker's assignment; absent for an admin.
     */
    agent_id?: string;
    body: string;
    created_at: string;
};

