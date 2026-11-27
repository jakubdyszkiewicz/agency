/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ReviewSummary = {
    id: string;
    ticket_id: number;
    stage: string;
    status: ReviewSummary.status;
    round: number;
    /**
     * Configured rounds plus rounds granted by an admin.
     */
    max_rounds: number;
    /**
     * Who acts next. Absent when the review is canceled.
     */
    turn?: ReviewSummary.turn;
    stage_agent: string;
    /**
     * Reviewer requirement name.
     */
    reviewer: string;
    reviewer_agent: string;
    /**
     * Blocking findings that are not resolved or dismissed.
     */
    open_blocking_findings: number;
    /**
     * Submitted suggestions the stage agent has not applied or declined yet.
     */
    undecided_suggestions: number;
    /**
     * Suggestions the stage agent applied.
     */
    applied_suggestions: number;
    /**
     * Suggestions the stage agent declined with a reason.
     */
    declined_suggestions: number;
    /**
     * Merge base of the dispatch base and the first reviewed head.
     */
    base_commit: string;
    /**
     * Head commit of the current round.
     */
    head_commit: string;
    /**
     * The exact git diff range for the current round.
     */
    diff_range?: string;
    approved_commit?: string;
    created_at: string;
    finished_at?: string;
};
export namespace ReviewSummary {
    export enum status {
        REVIEWING = 'reviewing',
        CHANGES_REQUESTED = 'changes_requested',
        APPROVED = 'approved',
        ESCALATED = 'escalated',
        CANCELED = 'canceled',
    }
    /**
     * Who acts next. Absent when the review is canceled.
     */
    export enum turn {
        REVIEWER = 'reviewer',
        STAGE_AGENT = 'stage_agent',
        ADMIN = 'admin',
    }
}

