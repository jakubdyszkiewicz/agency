/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { TraceSpan } from './TraceSpan.ts';
export type TicketTrace = {
    ticket_id: number;
    spans: Array<TraceSpan>;
    /**
     * Present when more spans follow.
     */
    next_page_token?: string;
};

