/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Reviewer } from './Reviewer.ts';
/**
 * Agent review required before the stage can advance. It runs after command checks and before gates.
 */
export type ReviewConfig = {
    /**
     * Reviewer verdicts allowed before unresolved findings escalate. Defaults to 3.
     */
    maxRounds?: number;
    /**
     * Reviewers of the stage. Exactly one is supported.
     */
    reviewers: Array<Reviewer>;
};

