/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ReviewVerdict = {
    reviewer: string;
    agent: string;
    verdict?: ReviewVerdict.verdict;
    summary?: string;
    submitted_at?: string;
};
export namespace ReviewVerdict {
    export enum verdict {
        APPROVED = 'approved',
        CHANGES_REQUESTED = 'changes_requested',
        ESCALATED = 'escalated',
    }
}

