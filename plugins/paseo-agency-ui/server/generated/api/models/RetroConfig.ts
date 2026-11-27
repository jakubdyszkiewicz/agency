/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Automatic retro collection when a ticket reaches done.
 */
export type RetroConfig = {
    /**
     * Ask each stage agent of a ticket for a retro when the ticket reaches done. Default false.
     */
    enabled?: boolean;
    /**
     * Extra instructions appended to Agency's built-in retro prompt.
     */
    prompt?: string;
    /**
     * Send the project lead a notice when retros are recorded. Requires spec.lead. Default false.
     */
    notifyLead?: boolean;
};

