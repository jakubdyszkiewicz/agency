/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type FindingComment = {
    id: number;
    round: number;
    /**
     * Authenticated subject that wrote the comment.
     */
    actor: string;
    role: FindingComment.role;
    action: FindingComment.action;
    commit?: string;
    message?: string;
    created_at: string;
};
export namespace FindingComment {
    export enum role {
        STAGE_AGENT = 'stage_agent',
        REVIEWER = 'reviewer',
        ADMIN = 'admin',
    }
    export enum action {
        OPEN = 'open',
        FIXED = 'fixed',
        DISPUTED = 'disputed',
        APPLIED = 'applied',
        DECLINED = 'declined',
        RESOLVED = 'resolved',
        REOPENED = 'reopened',
        UPHELD = 'upheld',
        DISMISSED = 'dismissed',
        COMMENT = 'comment',
    }
}

