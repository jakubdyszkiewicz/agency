/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type TransitionTicket = {
    /**
     * Target workflow stage.
     */
    to: string;
    /**
     * Optional runtime session ID. When supplied it must match the authenticated active ticket agent; it does not authenticate the caller.
     */
    agent_id?: string;
};

