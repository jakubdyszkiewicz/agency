/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Stage } from './Stage.ts';
import type { Transition } from './Transition.ts';
export type Workflow = {
    /**
     * Stage assigned to newly created tickets.
     */
    initialStage: string;
    stages: Record<string, Stage>;
    /**
     * Stage entered when work begins.
     */
    startStage: string;
    transitions?: Array<Transition> | null;
};

