package agentruntime

import (
	"context"
	"time"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"

	"agency/internal/tracing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// withPaseoSpan runs fn on a daemon connection inside a client span named for
// the Paseo operation. The span is a child of the caller's span; without a
// recording span in ctx nothing is stored. fn may add the workspace and agent
// IDs it learns to the span in its context with tracePaseoIDs.
func withPaseoSpan(ctx context.Context, name string, kv []attribute.KeyValue, fn func(context.Context, *paseo.Client) error) error {
	return withPaseoSpanFor(ctx, name, kv, paseoTimeout, fn)
}

// withPaseoSpanFor is withPaseoSpan with another budget for the operation.
func withPaseoSpanFor(ctx context.Context, name string, kv []attribute.KeyValue, budget time.Duration, fn func(context.Context, *paseo.Client) error) error {
	ctx, span := tracing.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String(tracing.KeyServerAddress, paseoHost())), trace.WithAttributes(kv...))
	err := withPaseoFor(ctx, budget, fn)
	tracing.End(span, err)
	return err
}

// tracePaseoIDs records Paseo IDs on the span in ctx; empty parts are skipped.
func tracePaseoIDs(ctx context.Context, host, workspace, agent string) {
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(tracing.PaseoAgent(host, workspace, agent)...)
	}
}

// traceConnectFailure records a failed dial as its own span.
func traceConnectFailure(ctx context.Context, err error) {
	_, span := tracing.Start(ctx, "paseo.connect", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String(tracing.KeyServerAddress, paseoHost())))
	tracing.End(span, tracing.ErrorType(err, "paseo_unavailable"))
}
