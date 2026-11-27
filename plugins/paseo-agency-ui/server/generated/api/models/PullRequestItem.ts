/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Something on the PR that the agent must answer or fix.
 */
export type PullRequestItem = {
    /**
     * T1 for a review thread, C1 for a conversation comment or review body, K1 for a failed check.
     */
    label: string;
    kind: PullRequestItem.kind;
    url: string;
    author?: string;
    path?: string;
    line?: number;
    excerpt?: string;
    /**
     * Workflow run of a failed check.
     */
    run_id?: string;
    /**
     * REST comment ID to reply to in a review thread.
     */
    reply_to?: string;
    status: PullRequestItem.status;
};
export namespace PullRequestItem {
    export enum kind {
        THREAD = 'thread',
        COMMENT = 'comment',
        CHECK = 'check',
    }
    export enum status {
        OPEN = 'open',
        ANSWERED = 'answered',
        RERUN = 'rerun',
        RESOLVED = 'resolved',
    }
}

