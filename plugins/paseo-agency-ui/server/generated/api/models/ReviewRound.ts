/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReviewVerdict } from './ReviewVerdict.ts';
export type ReviewRound = {
    number: number;
    scope: ReviewRound.scope;
    /**
     * The merge base for round 1, otherwise the previous round head.
     */
    prev_commit: string;
    head_commit: string;
    /**
     * The exact git diff range reviewed in this round.
     */
    diff_range?: string;
    changed_files: Array<string>;
    /**
     * Admin who granted this round after upholding findings.
     */
    granted_by?: string;
    submitted_at: string;
    verdicts: Array<ReviewVerdict>;
};
export namespace ReviewRound {
    export enum scope {
        FULL = 'full',
        INCREMENTAL = 'incremental',
    }
}

