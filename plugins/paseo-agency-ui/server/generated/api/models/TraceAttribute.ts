/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type TraceAttribute = {
    key: string;
    type: TraceAttribute.type;
    /**
     * JSON string, number, boolean or array matching type.
     */
    value: any;
};
export namespace TraceAttribute {
    export enum type {
        STRING = 'string',
        INT = 'int',
        DOUBLE = 'double',
        BOOL = 'bool',
        STRING_ARRAY = 'string_array',
        INT_ARRAY = 'int_array',
        DOUBLE_ARRAY = 'double_array',
        BOOL_ARRAY = 'bool_array',
    }
}

