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
     * Calling runtime session ID. When supplied it must be the active ticket agent.
     */
    agent_id?: string;
};

