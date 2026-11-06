/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type LaunchDispatchReceipt = {
    ticket_id: number;
    dispatch_id: string;
    agent_runtime: string;
    status: string;
    agent_id: string;
    workspace: {
        workspace_id: string;
        directory: string;
        branch: string;
        host_id: string;
    };
};

