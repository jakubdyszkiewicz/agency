/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PullRequestConfig } from './PullRequestConfig.ts';
import type { Verification } from './Verification.ts';
export type Stage = {
    name: string;
    agent?: string;
    prompt?: string;
    verification?: Verification;
    pullRequest?: PullRequestConfig;
};

