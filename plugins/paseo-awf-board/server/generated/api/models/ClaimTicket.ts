/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ClaimTicket = {
    runtime: ClaimTicket.runtime;
    host_id: string;
    workspace_id?: string;
    agent_id: string;
    /**
     * Allow the current agent assignment to be handed off to another agent.
     */
    handoff?: boolean;
    /**
     * Dispatch identifier used to associate the claim with a pending dispatch.
     */
    dispatch_id?: string;
};
export namespace ClaimTicket {
    export enum runtime {
        PASEO = 'paseo',
    }
}

