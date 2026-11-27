/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { TraceAttribute } from './TraceAttribute.ts';
import type { TraceEvent } from './TraceEvent.ts';
import type { TraceLink } from './TraceLink.ts';
export type TraceSpan = {
    trace_id: string;
    span_id: string;
    parent_span_id?: string;
    name: string;
    kind: TraceSpan.kind;
    /**
     * RFC 3339 with nanosecond precision.
     */
    start_time: string;
    /**
     * Absent while the span is running.
     */
    end_time?: string;
    status: TraceSpan.status;
    status_message?: string;
    attributes: Array<TraceAttribute>;
    events?: Array<TraceEvent>;
    links?: Array<TraceLink>;
};
export namespace TraceSpan {
    export enum kind {
        SpanKindInternal = 'internal',
        SpanKindServer = 'server',
        SpanKindClient = 'client',
        SpanKindProducer = 'producer',
        SpanKindConsumer = 'consumer',
    }
    export enum status {
        UNSET = 'unset',
        OK = 'ok',
        ERROR = 'error',
    }
}

