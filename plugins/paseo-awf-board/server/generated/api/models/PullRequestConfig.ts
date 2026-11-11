/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Marks a stage whose agent opens a pull request and looks after it until a human merges it.
 */
export type PullRequestConfig = {
    /**
     * How many times AWF may wake the agent for the PR before it stops and asks an admin. Defaults to 20.
     */
    maxRounds?: number;
};

