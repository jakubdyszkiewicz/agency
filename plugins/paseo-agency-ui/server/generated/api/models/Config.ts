/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Metadata } from './Metadata.ts';
import type { Spec } from './Spec.ts';
export type Config = {
    /**
     * Project API version; must be agency/v1.
     */
    apiVersion: string;
    /**
     * Resource kind; must be Project.
     */
    kind: string;
    metadata: Metadata;
    spec: Spec;
};

