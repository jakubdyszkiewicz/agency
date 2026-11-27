/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type PullRequestRound = {
    number: number;
    start_head: string;
    remote_head?: string;
    conditions: Array<'conflict' | 'behind' | 'head_moved'>;
    items: Array<string>;
    granted_by?: string;
    message?: string;
    opened_at: string;
    submitted_at?: string;
    submitted_head?: string;
};

