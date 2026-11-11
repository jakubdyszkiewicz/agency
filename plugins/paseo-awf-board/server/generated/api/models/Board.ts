/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Config } from './Config.ts';
import type { LeadState } from './LeadState.ts';
import type { Ticket } from './Ticket.ts';
export type Board = {
    projects: Array<Config> | null;
    tickets: Array<Ticket> | null;
    /**
     * Lead state of projects that configure spec.lead.
     */
    leads?: Array<LeadState>;
};

