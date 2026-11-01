/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Check } from './Check.ts';
import type { Gate } from './Gate.ts';
export type Transition = {
    from: string;
    to: string;
    execution?: string;
    checks?: Array<Check>;
    gates?: Array<Gate>;
};

