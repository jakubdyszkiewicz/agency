/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PullRequestCheck } from './PullRequestCheck.ts';
import type { PullRequestItem } from './PullRequestItem.ts';
import type { PullRequestRound } from './PullRequestRound.ts';
import type { PullRequestSummary } from './PullRequestSummary.ts';
export type PullRequest = {
    summary: PullRequestSummary;
    check_runs: Array<PullRequestCheck>;
    rounds: Array<PullRequestRound>;
    items: Array<PullRequestItem>;
};

