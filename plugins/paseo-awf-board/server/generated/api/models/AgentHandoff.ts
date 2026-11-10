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
     * stage, review_request, review_response or review_result.
     */
    purpose?: string;
    review_id?: string;
};

