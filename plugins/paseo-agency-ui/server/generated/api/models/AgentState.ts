/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The latest runtime observation of the ticket's current agent. Agency polls the agent runtime in the background, so the observation can be a few seconds old.
 */
export type AgentState = {
    agent_id: string;
    /**
     * Runtime lifecycle state. closed means Paseo unloaded an inactive session, which a message resumes; missing means the runtime no longer has the session or it is archived; unknown means Agency could not observe it.
     */
    state: AgentState.state;
    /**
     * Tools the agent is waiting for permission to use.
     */
    pending_permissions?: Array<string>;
    /**
     * Why the state could not be observed, when it is unknown.
     */
    detail?: string;
    /**
     * When Agency first observed the agent in this state.
     */
    since: string;
    /**
     * When Agency last observed the agent.
     */
    observed_at: string;
};
export namespace AgentState {
    /**
     * Runtime lifecycle state. closed means Paseo unloaded an inactive session, which a message resumes; missing means the runtime no longer has the session or it is archived; unknown means Agency could not observe it.
     */
    export enum state {
        INITIALIZING = 'initializing',
        RUNNING = 'running',
        IDLE = 'idle',
        ERROR = 'error',
        CLOSED = 'closed',
        MISSING = 'missing',
        UNKNOWN = 'unknown',
    }
}

