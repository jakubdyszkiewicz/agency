/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Wakeup } from './Wakeup.ts';
export type HumanGate = {
    accepted_at?: string;
    attempt_id: string;
    check_name: string;
    created_at: string;
    id: string;
    stage: string;
    status: string;
    ticket_id: number;
    /**
     * Target stage of the transition awaiting approval.
     */
    to: string;
    wakeup?: Wakeup;
};

