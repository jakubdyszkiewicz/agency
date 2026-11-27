/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PullRequestChecks } from './PullRequestChecks.ts';
import type { PullRequestItem } from './PullRequestItem.ts';
export type PullRequestSummary = {
    /**
     * Watch ID.
     */
    id: string;
    ticket_id: number;
    stage: string;
    stage_agent?: string;
    repository: string;
    number: number;
    url: string;
    /**
     * failed is reported while polling GitHub keeps failing; the watch recovers on the next successful observation.
     */
    status: PullRequestSummary.status;
    /**
     * GitHub login of the PR author: the bot account of the agent.
     */
    agent_login: string;
    head_branch: string;
    base_branch: string;
    draft?: boolean;
    round: number;
    /**
     * Configured rounds plus rounds granted by an admin.
     */
    max_rounds: number;
    /**
     * True while the stage agent handles a round.
     */
    round_open: boolean;
    /**
     * The PR is ready to merge.
     */
    ready: boolean;
    checks: PullRequestChecks;
    conditions: Array<'conflict' | 'behind' | 'head_moved'>;
    /**
     * The items of the current round, or of the latest round when none is open.
     */
    items: Array<PullRequestItem>;
    /**
     * Items that need work now, across the watch.
     */
    open_items?: number;
    review_decision?: string;
    escalation?: string;
    poll_error?: string;
    observed_at?: string;
    merge_commit?: string;
    merged_at?: string;
    merged_by?: string;
    warning?: string;
    /**
     * The stage requires the branch to be up to date with its base.
     */
    require_up_to_date?: boolean;
    /**
     * Head commit of the base branch in the latest comparison; only with require_up_to_date.
     */
    base_head?: string;
    /**
     * Commits of the base branch missing from the PR head in the latest comparison; absent while unknown.
     */
    behind_by?: number;
    created_at: string;
    finished_at?: string;
};
export namespace PullRequestSummary {
    /**
     * failed is reported while polling GitHub keeps failing; the watch recovers on the next successful observation.
     */
    export enum status {
        WATCHING = 'watching',
        ESCALATED = 'escalated',
        CLOSED = 'closed',
        MERGED = 'merged',
        ABANDONED = 'abandoned',
        FAILED = 'failed',
    }
}

