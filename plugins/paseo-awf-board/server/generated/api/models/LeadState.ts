/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AgentState } from './AgentState.ts';
import type { LeadSession } from './LeadSession.ts';
export type LeadState = {
    project: string;
    /**
     * Whether the project configuration has spec.lead.
     */
    configured: boolean;
    session?: LeadSession;
    agent_state?: AgentState;
    /**
     * Recently ended sessions, newest first.
     */
    recent?: Array<LeadSession>;
};

