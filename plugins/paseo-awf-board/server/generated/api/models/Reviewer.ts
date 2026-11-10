/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type Reviewer = {
    /**
     * Requirement name, unique in the stage.
     */
    name: string;
    /**
     * Named agent that performs the review.
     */
    agent: string;
    /**
     * Review instructions appended to the reviewer agent's prompt.
     */
    prompt?: string;
};

