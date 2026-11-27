/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type AgentHandoff = {
    id: string;
    from_agent: string;
    to_agent: string;
    stage: string;
    /**
     * pending, delivering, sent, failed, or canceled.
     */
    status: string;
    attempts: number;
    error?: string;
    /**
     * Destination Paseo session, once provisioned.
     */
    agent_id?: string;
    /**
     * stage, review_request, review_response, review_result, pull_request, pull_request_open (reminds the stage agent to open the PR), pull_request_merged, question or message.
     */
    purpose?: string;
    review_id?: string;
    pull_request_id?: string;
    /**
     * For question and message purposes, what is delivered, for example "the answer to Q2".
     */
    label?: string;
    behavior?: AgentHandoff.behavior;
};
export namespace AgentHandoff {
    export enum behavior {
        STEER = 'steer',
        QUEUE = 'queue',
    }
}

