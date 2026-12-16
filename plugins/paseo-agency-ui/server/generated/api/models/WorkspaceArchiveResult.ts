/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type WorkspaceArchiveResult = {
    /**
     * Directory Paseo kept when it archived the workspace, such as a worktree with uncommitted changes.
     */
    directory_left_behind?: string;
    /**
     * Why Paseo kept the directory, such as uncommitted changes.
     */
    directory_left_behind_reason?: string;
    error?: string;
    status: string;
};

