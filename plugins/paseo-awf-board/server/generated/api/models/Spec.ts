/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AgentDefinition } from './AgentDefinition.ts';
import type { AgentRuntime } from './AgentRuntime.ts';
import type { LeadConfig } from './LeadConfig.ts';
import type { RetroConfig } from './RetroConfig.ts';
import type { Workflow } from './Workflow.ts';
export type Spec = {
    /**
     * The project's repository as HOST/OWNER/NAME.
     */
    repository: string;
    agentRuntime?: AgentRuntime;
    agents?: Array<AgentDefinition>;
    lead?: LeadConfig;
    retro?: RetroConfig;
    workflows: Record<string, Workflow>;
};

