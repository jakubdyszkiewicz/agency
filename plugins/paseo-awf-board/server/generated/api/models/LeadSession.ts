/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type LeadSession = {
    id: string;
    project: string;
    agent_name: string;
    status: LeadSession.status;
    host_id: string;
    workspace_id: string;
    agent_id: string;
    error?: string;
    started_by: string;
    created_at: string;
    ended_at?: string;
    ended_by?: string;
};
export namespace LeadSession {
    export enum status {
        PREPARING = 'preparing',
        LAUNCHING = 'launching',
        ACTIVE = 'active',
        FAILED = 'failed',
        ENDED = 'ended',
    }
}

