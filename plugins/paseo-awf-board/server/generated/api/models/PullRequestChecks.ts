/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type PullRequestChecks = {
    total: number;
    /**
     * Succeeded, skipped or neutral checks.
     */
    passed: number;
    failed: number;
    /**
     * Checks that have not concluded.
     */
    pending: number;
};

