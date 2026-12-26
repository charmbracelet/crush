// Package tracetest records the spans of a Tracer in memory, for tests in
// other packages.
package tracetest

import (
	"context"

	oteltest "go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/charmbracelet/crush/internal/tracing"
)

// Start returns a Tracer that exports to an in-memory recorder instead of an
// exporter, without reading the environment. The Tracer is one workspace's,
// so tests that use it can run in parallel with each other. Call the Tracer's
// Shutdown when done.
func Start(ctx context.Context) (*tracing.Tracer, *oteltest.SpanRecorder) {
	rec := &oteltest.SpanRecorder{}
	return tracing.New(ctx, tracing.Options{Processor: rec}), rec
}
