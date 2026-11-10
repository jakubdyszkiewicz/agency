/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type CreateFinding = {
    severity: CreateFinding.severity;
    file?: string;
    line?: number;
    title: string;
    body: string;
};
export namespace CreateFinding {
    export enum severity {
        BLOCKING = 'blocking',
        SUGGESTION = 'suggestion',
    }
}

