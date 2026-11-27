/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FindingComment } from './FindingComment.ts';
export type Finding = {
    /**
     * Displayed as F1, F2 and so on.
     */
    number: number;
    reviewer: string;
    round_opened: number;
    severity: Finding.severity;
    status: Finding.status;
    file?: string;
    line?: number;
    title: string;
    body: string;
    reopen_count: number;
    comments: Array<FindingComment>;
};
export namespace Finding {
    export enum severity {
        BLOCKING = 'blocking',
        SUGGESTION = 'suggestion',
    }
    export enum status {
        PENDING = 'pending',
        OPEN = 'open',
        FIXED = 'fixed',
        DISPUTED = 'disputed',
        APPLIED = 'applied',
        DECLINED = 'declined',
        RESOLVED = 'resolved',
        REOPENED = 'reopened',
        ESCALATED = 'escalated',
        UPHELD = 'upheld',
        DISMISSED = 'dismissed',
    }
}

