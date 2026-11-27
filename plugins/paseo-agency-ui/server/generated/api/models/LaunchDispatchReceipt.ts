/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type LaunchDispatchReceipt = {
    ticket_id: number;
    dispatch_id: string;
    /**
     * Where the worktree starts. Agency fetches origin first, so ref can be origin/<requested>.
     */
    base: {
        /**
         * The --base value
         */
        requested: string;
        /**
         * The revision Paseo branched from
         */
        ref: string;
        /**
         * The commit the worktree started at; reviews compare against it
         */
        commit: string;
        /**
         * Set when origin could not be fetched and the local ref was used
         */
        warning: string;
    };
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

