/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Marks a stage whose agent opens a pull request and looks after it until a human merges it.
 */
export type PullRequestConfig = {
    /**
     * How many times Agency may wake the agent for the PR before it stops and asks an admin. Defaults to 20.
     */
    maxRounds?: number;
    /**
     * Require the PR branch to contain the current head of its base branch before the PR is ready to merge, whether or not GitHub requires it. Agency wakes the agent to merge the base and runs the previous stage's command checks on the result. Defaults to false.
     */
    requireUpToDate?: boolean;
};

