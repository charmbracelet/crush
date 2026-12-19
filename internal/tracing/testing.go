package tracing

import (
	"context"
	"log/slog"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

// StartTesting turns tracing on without reading the environment, exporting
// to an in-memory recorder. It is for tests in other packages; tracing is
// configured once per process, so tests that use it cannot run in parallel
// with each other. The returned function turns tracing back off.
func StartTesting(ctx context.Context) (*tracetest.SpanRecorder, func()) {
	ensure(ctx)
	res, err := buildResource(ctx, Options{})
	if err != nil {
		slog.Error("Test tracing has no resource", "error", err)
	}
	rec := &tracetest.SpanRecorder{}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec), sdktrace.WithResource(res))
	mu.Lock()
	provider = tp
	tr = tp.Tracer(instrumentationName)
	captureText = true
	mu.Unlock()
	return rec, func() {
		mu.Lock()
		provider = nil
		tr = noop.NewTracerProvider().Tracer(instrumentationName)
		mu.Unlock()
		if err := tp.Shutdown(context.WithoutCancel(ctx)); err != nil {
			slog.Error("Failed to shut down test tracing", "error", err)
		}
	}
}
