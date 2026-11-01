/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Agent } from './Agent.ts';
import type { HumanGate } from './HumanGate.ts';
import type { VerificationResult } from './VerificationResult.ts';
export type Ticket = {
    agent?: Agent;
    archived_at?: string;
    created_at: string;
    description: string;
    human_gates?: Array<HumanGate> | null;
    id: number;
    /**
     * Stages reachable from the current stage.
     */
    next_stages?: Array<string> | null;
    previous_stage?: string;
    project?: string;
    /**
     * Guidance for the ticket’s current workflow stage.
     */
    prompt?: string;
    stage?: string;
    terminal?: boolean;
    title: string;
    updated_at: string;
    verification?: VerificationResult;
    workflow?: string;
};

