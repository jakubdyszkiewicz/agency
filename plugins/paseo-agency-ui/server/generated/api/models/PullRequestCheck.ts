/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type PullRequestCheck = {
    name: string;
    /**
     * completed, in_progress or queued.
     */
    status: string;
    /**
     * success, failure, timed_out, cancelled, startup_failure, action_required, neutral, skipped or stale.
     */
    conclusion?: string;
    url?: string;
    run_id?: string;
};

