/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ReplyToFinding = {
    /**
     * The stage agent may reply fixed, disputed or comment. The reviewer may reply resolved, reopened or comment.
     */
    action: ReplyToFinding.action;
    message?: string;
};
export namespace ReplyToFinding {
    /**
     * The stage agent may reply fixed, disputed or comment. The reviewer may reply resolved, reopened or comment.
     */
    export enum action {
        FIXED = 'fixed',
        DISPUTED = 'disputed',
        RESOLVED = 'resolved',
        REOPENED = 'reopened',
        COMMENT = 'comment',
    }
}

