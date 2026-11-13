/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Finding } from './Finding.ts';
import type { ReviewRound } from './ReviewRound.ts';
export type Review = {
    id: string;
    ticket_id: number;
    stage: string;
    status: Review.status;
    round: number;
    max_rounds: number;
    turn?: Review.turn;
    stage_agent: string;
    reviewer: string;
    reviewer_agent: string;
    open_blocking_findings: number;
    undecided_suggestions: number;
    applied_suggestions: number;
    declined_suggestions: number;
    base_commit: string;
    head_commit: string;
    approved_commit?: string;
    created_at: string;
    finished_at?: string;
    /**
     * The exact git diff range for the current round.
     */
    diff_range?: string;
    rounds: Array<ReviewRound>;
    findings: Array<Finding>;
};
export namespace Review {
    export enum status {
        REVIEWING = 'reviewing',
        CHANGES_REQUESTED = 'changes_requested',
        APPROVED = 'approved',
        ESCALATED = 'escalated',
        CANCELED = 'canceled',
    }
    export enum turn {
        REVIEWER = 'reviewer',
        STAGE_AGENT = 'stage_agent',
        ADMIN = 'admin',
    }
}

