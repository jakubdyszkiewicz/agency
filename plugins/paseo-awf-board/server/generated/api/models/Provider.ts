/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProviderSettings } from './ProviderSettings.ts';
export type Provider = {
    /**
     * Paseo provider name; defaults to kind when omitted.
     */
    name?: string;
    kind: Provider.kind;
    codex?: ProviderSettings;
    opencode?: ProviderSettings;
    mock?: ProviderSettings;
    claude?: ProviderSettings;
};
export namespace Provider {
    export enum kind {
        CODEX = 'codex',
        CLAUDE = 'claude',
        MOCK = 'mock',
        OPENCODE = 'opencode',
    }
}

