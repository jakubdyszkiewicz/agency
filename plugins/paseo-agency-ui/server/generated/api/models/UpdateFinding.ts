/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type UpdateFinding = {
    severity?: UpdateFinding.severity;
    file?: string;
    /**
     * Zero removes the line.
     */
    line?: number;
    title?: string;
    body?: string;
};
export namespace UpdateFinding {
    export enum severity {
        BLOCKING = 'blocking',
        SUGGESTION = 'suggestion',
    }
}

