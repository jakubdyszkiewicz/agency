/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Agent } from './Agent.ts';
import type { CheckResult } from './CheckResult.ts';
import type { HumanGate } from './HumanGate.ts';
import type { ReviewSummary } from './ReviewSummary.ts';
import type { Verification } from './Verification.ts';
export type VerificationResult = {
    agent?: Agent;
    checks: Array<CheckResult> | null;
    commit?: string;
    definition: Verification;
    error?: string;
    finished_at?: string;
    from: string;
    id: string;
    started_at: string;
    /**
     * running, passed, failed, waiting_for_human or waiting_for_review.
     */
    status: string;
    ticket_id: number;
    to: string;
    review?: ReviewSummary;
    /**
     * Digest of the workflow definition used for this verification.
     */
    workflow_digest: string;
    workspace?: string;
    gates?: Array<HumanGate>;
};

