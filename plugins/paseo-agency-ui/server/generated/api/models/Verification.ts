/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Check } from './Check.ts';
import type { Gate } from './Gate.ts';
import type { ReviewConfig } from './ReviewConfig.ts';
export type Verification = {
    execution?: string;
    checks?: Array<Check>;
    gates?: Array<Gate>;
    review?: ReviewConfig;
};

