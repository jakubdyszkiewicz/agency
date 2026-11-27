/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type UpdateDispatch = {
    /**
     * Dispatch outcome after preparation: launching or failed.
     */
    status: UpdateDispatch.status;
    error?: string;
};
export namespace UpdateDispatch {
    /**
     * Dispatch outcome after preparation: launching or failed.
     */
    export enum status {
        LAUNCHING = 'launching',
        FAILED = 'failed',
    }
}

