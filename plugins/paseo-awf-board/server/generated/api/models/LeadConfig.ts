/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The project's long-lived lead agent. Omit for projects without a lead.
 */
export type LeadConfig = {
    /**
     * A named agent from spec.agents that no stage or reviewer uses.
     */
    agent: string;
    /**
     * Project-specific lead instructions.
     */
    prompt?: string;
};

