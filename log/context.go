package log

import (
	"context"
	"os"
	"strings"
)

type (
	requestIDKey struct{}
	traceIDKey   struct{}
)

// WithRequestID returns ctx carrying the request ID its records log.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID returns ctx's request ID, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// WithTraceID returns ctx carrying the trace ID its records log.
func WithTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceIDKey{}, id)
}

// TraceID returns ctx's trace ID, or "".
func TraceID(ctx context.Context) string {
	id, _ := ctx.Value(traceIDKey{}).(string)
	return id
}

// Lambda returns ctx carrying a Lambda invocation's IDs: its request ID,
// which the caller takes from lambdacontext.LambdaContext.AwsRequestID,
// and the X-Ray trace ID Lambda puts in _X_AMZN_TRACE_ID for the
// invocation (https://docs.aws.amazon.com/lambda/latest/dg/configuration-envvars.html).
func Lambda(ctx context.Context, awsRequestID string) context.Context {
	if awsRequestID != "" {
		ctx = WithRequestID(ctx, awsRequestID)
	}
	if id := AmznTraceID(os.Getenv("_X_AMZN_TRACE_ID")); id != "" {
		ctx = WithTraceID(ctx, id)
	}
	return ctx
}

// AmznTraceID returns the Root of an X-Amzn-Trace-Id header value, such as
// Root=1-5759e988-bd862e3fe1be46a994272793;Parent=53995c3f42cd8ad8;Sampled=1,
// or "" when it has none
// (https://docs.aws.amazon.com/xray/latest/devguide/xray-concepts.html#xray-concepts-tracingheader).
func AmznTraceID(header string) string {
	for part := range strings.SplitSeq(header, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok && k == "Root" {
			return v
		}
	}
	return ""
}
