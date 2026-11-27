/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Agent } from './Agent.ts';
import type { CheckResult } from './CheckResult.ts';
import type { HumanGate } from './HumanGate.ts';
import type { PullRequestSummary } from './PullRequestSummary.ts';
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
     * running, passed, failed, waiting_for_human, waiting_for_review or waiting_for_pull_request.
     */
    status: string;
    ticket_id: number;
    to: string;
    review?: ReviewSummary;
    pull_request?: PullRequestSummary;
    /**
     * Who moved the ticket when Agency or an admin did, for example agency/pull-request.
     */
    actor?: string;
    /**
     * Digest of the workflow definition used for this verification.
     */
    workflow_digest: string;
    workspace?: string;
    gates?: Array<HumanGate>;
    /**
     * Attempt whose passed command checks this attempt relied on. Set when Agency did not rerun the checks because they had passed on the same commit the review approved.
     */
    checks_from?: string;
};

