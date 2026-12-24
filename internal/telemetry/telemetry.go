// Package telemetry provides correlation IDs, tracing and Prometheus metrics.
package telemetry

import (
	"context"
	"log/slog"
	"os"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

type correlationKey struct{}

// correlation is shared by everything that handles a request. The caller is
// only known once it has been authenticated.
type correlation struct {
	requestID string
	callerID  atomic.Pointer[string]
}

// WithRequestID attaches the correlation ID that logs and responses carry.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationKey{}, &correlation{requestID: id})
}

// RequestID returns the current correlation ID, if any.
func RequestID(ctx context.Context) string {
	if c, ok := ctx.Value(correlationKey{}).(*correlation); ok {
		return c.requestID
	}
	return ""
}

// SetCaller names the authenticated caller in all further logs of the request,
// including those written by outer middleware.
func SetCaller(ctx context.Context, id string) {
	if c, ok := ctx.Value(correlationKey{}).(*correlation); ok {
		c.callerID.Store(&id)
	}
}

// LogHandler adds the request, trace and span IDs found in the context.
type LogHandler struct{ slog.Handler }

// Handle implements slog.Handler.
func (h LogHandler) Handle(ctx context.Context, r slog.Record) error {
	if c, ok := ctx.Value(correlationKey{}).(*correlation); ok {
		r.AddAttrs(slog.String("request_id", c.requestID))
		if id := c.callerID.Load(); id != nil {
			r.AddAttrs(slog.String("caller_id", *id))
		}
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs implements slog.Handler.
func (h LogHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return LogHandler{h.Handler.WithAttrs(as)}
}

// WithGroup implements slog.Handler.
func (h LogHandler) WithGroup(name string) slog.Handler { return LogHandler{h.Handler.WithGroup(name)} }

// Tracer returns Loom's tracer.
func Tracer() trace.Tracer { return otel.Tracer("github.com/R-zin/Loom") }

// SetupTracing installs a tracer provider that continues W3C trace contexts.
// Spans are exported over OTLP/HTTP if one of the standard OTEL_EXPORTER_OTLP_*
// endpoint variables is set; otherwise they only supply IDs for the logs. The
// returned function flushes and stops the provider.
func SetupTracing(ctx context.Context) (func(context.Context) error, error) {
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(resource.NewSchemaless(semconv.ServiceName("loom"))),
	}
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" {
		exp, err := otlptracehttp.New(ctx)
		if err != nil {
			return nil, err
		}
		opts = append(opts, sdktrace.WithBatcher(exp))
	}
	tp := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	return tp.Shutdown, nil
}
