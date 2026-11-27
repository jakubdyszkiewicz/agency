/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type CheckResult = {
    command: string;
    duration_ms: number;
    error?: string;
    exit_code?: number;
    kind: string;
    name: string;
    status: string;
    stderr: string;
    stderr_truncated?: boolean;
    /**
     * Terminal output, which combines stdout and stderr. At most the last 32 KiB are kept, starting at a line.
     */
    stdout: string;
    /**
     * True when earlier output was dropped, either by Agency's 32 KiB limit or by the terminal's scrollback.
     */
    stdout_truncated?: boolean;
    working_directory: string;
};

