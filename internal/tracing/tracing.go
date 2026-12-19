// Package tracing exports OpenTelemetry traces of what an agent did: one
// span per run, one per model step and one per tool call. The spans follow
// OpenInference's conventions, so tracing back ends such as LiteLLM Lens can
// group them by agent and match model steps to a gateway's spend records.
//
// Tracing is off unless the environment asks for it: OTEL_EXPORTER_OTLP_
// ENDPOINT (or the traces-specific one) names where spans go, and
// OTEL_EXPORTER_OTLP_HEADERS carries the credential. OTEL_TRACES_EXPORTER=
// none turns it off whatever else is set. The exporter reads the rest of the
// usual variables (protocol, certificate, compression, timeout) and the
// resource reads OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES. The service
// name is also the agent name.
//
// Spans carry what the model and the tools read and wrote, which can hold
// source code and secrets. CRUSH_OTEL_CAPTURE_CONTENT=false keeps the
// structure, timing and token counts and drops that text.
package tracing

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/version"
)

const (
	instrumentationName = "github.com/charmbracelet/crush"

	// defaultServiceName is the service name, and so the agent name, when
	// OTEL_SERVICE_NAME does not set one.
	defaultServiceName = "crush"

	// captureContentEnv turns off the input and output text of every span.
	captureContentEnv = "CRUSH_OTEL_CAPTURE_CONTENT"
)

// The tracer, the provider behind it and what the environment decided. They
// are read under mu and written once, by ensure.
var (
	mu          sync.Mutex
	tr          trace.Tracer = noop.NewTracerProvider().Tracer(instrumentationName)
	provider    *sdktrace.TracerProvider
	agentName   = defaultServiceName
	captureText = true
	initialized bool
)

var errTool = errors.New("the tool reported an error")

// Enabled reports whether spans are being exported.
func Enabled() bool {
	ensure(context.Background())
	mu.Lock()
	defer mu.Unlock()
	return provider != nil
}

// Init builds the exporter from the environment. Call it once at startup so
// a misconfigured endpoint is reported at once rather than at the first
// span. It is safe to call again and from many goroutines. A tracing problem
// is logged and leaves tracing off: it never stops the agent.
func Init(ctx context.Context) {
	ensure(ctx)
}

// Shutdown flushes buffered spans. Call it before the process exits, with a
// deadline, or the last few seconds of spans are lost.
func Shutdown(ctx context.Context) {
	mu.Lock()
	tp := provider
	provider = nil
	tr = noop.NewTracerProvider().Tracer(instrumentationName)
	mu.Unlock()
	if tp != nil {
		if err := tp.Shutdown(ctx); err != nil {
			slog.Error("Failed to shut down tracing", "error", err)
		}
	}
}

func ensure(ctx context.Context) {
	mu.Lock()
	defer mu.Unlock()
	if initialized {
		return
	}
	initialized = true
	captureText = !isFalse(os.Getenv(captureContentEnv))
	if !configured(os.Environ()) {
		return
	}
	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		slog.Error("Tracing is off: could not build the OpenTelemetry exporter", "error", err)
		return
	}
	res, err := buildResource(ctx)
	if err != nil {
		slog.Error("Tracing is off: could not build the OpenTelemetry resource", "error", err)
		return
	}
	provider = sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
	)
	tr = provider.Tracer(instrumentationName)
	if name, ok := res.Set().Value("service.name"); ok {
		agentName = name.AsString()
	}
	slog.Debug("Tracing is on", "agent", agentName, "capture_content", captureText)
}

// buildResource describes the process the spans come from. The environment
// comes last so OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES win over the
// defaults.
func buildResource(ctx context.Context) (*resource.Resource, error) {
	return resource.New(ctx,
		resource.WithTelemetrySDK(),
		resource.WithAttributes(
			attribute.String("service.name", defaultServiceName),
			attribute.String("service.version", version.Version),
		),
		resource.WithFromEnv(),
	)
}

func configured(env []string) bool {
	vars := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		vars[k] = v
	}
	if strings.EqualFold(strings.TrimSpace(vars["OTEL_TRACES_EXPORTER"]), "none") {
		return false
	}
	if vars["OTEL_EXPORTER_OTLP_ENDPOINT"] != "" || vars["OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"] != "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(vars["OTEL_TRACES_EXPORTER"]), "otlp")
}

func isFalse(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

// Run is one turn of a session: a prompt in, a reply out, with the model
// steps and tool calls of the turn beneath it. A nil Run means tracing is
// off; its methods do nothing.
type Run struct {
	span trace.Span
	// session is the session of the run, put on every span beneath it.
	session string
}

// runKey holds the run a context is inside.
type runKey struct{}

// InRun reports whether ctx is inside a run's span. A model request or a
// tool call made outside one, such as the request that titles a session,
// is not part of any trace: recorded, it would show up as a trace of its
// own that belongs to no agent.
func InRun(ctx context.Context) bool {
	return ctx.Value(runKey{}) != nil
}

// StartRun starts the span for a turn and returns the context to run the
// turn in, so that its steps and tool calls become its children.
func StartRun(ctx context.Context, sessionID, prompt string) (context.Context, *Run) {
	if !Enabled() {
		return ctx, nil
	}
	attrs := []attribute.KeyValue{
		attribute.String("openinference.span.kind", "AGENT"),
		attribute.String("gen_ai.agent.name", agentName),
		attribute.String("session.id", sessionID),
		attribute.String("input.mime_type", "text/plain"),
	}
	if capturesText() {
		attrs = append(attrs, attribute.String("input.value", redact.Hide(ctx, prompt)))
	}
	// The span is named for the agent, as the service names it. Tracing back
	// ends list a run by its root span's name: LiteLLM Lens does, whatever
	// gen_ai.agent.name says, so a fixed name here would list every agent
	// as the same one.
	ctx, span := currentTracer().Start(ctx, agentName, trace.WithAttributes(attrs...))
	run := &Run{span: span, session: sessionID}
	return context.WithValue(ctx, runKey{}, run), run
}

// sessionAttr is the session of the run ctx is in, for a span beneath it. A
// tracing back end may file a trace by it: LiteLLM Lens gives every span
// that names a session one trace id and leaves the rest in another, so a
// run's steps and tool calls must name the session too or they come apart
// from the run.
func sessionAttr(ctx context.Context) attribute.KeyValue {
	if run, ok := ctx.Value(runKey{}).(*Run); ok && run != nil {
		return attribute.String("session.id", run.session)
	}
	return attribute.String("session.id", "")
}

// End closes the run's span with the reply the session showed and the error
// that stopped it, if one did. A cancelled run is not an error. Text is
// passed through redact, so secrets are hidden wherever the run hid them.
func (r *Run) End(ctx context.Context, output string, err error, cancelled bool) {
	if r == nil {
		return
	}
	if output := redact.Hide(ctx, output); capturesText() && output != "" {
		r.span.SetAttributes(
			attribute.String("output.mime_type", "text/plain"),
			attribute.String("output.value", output),
		)
	}
	end(r.span, err, cancelled)
}

// Step is one request to a model. A nil Step means tracing is off.
type Step struct {
	span trace.Span
}

// StartStep starts the span for a model request and returns the context to
// make the request in.
func StartStep(ctx context.Context, model string) (context.Context, *Step) {
	if !Enabled() {
		return ctx, nil
	}
	attrs := []attribute.KeyValue{
		attribute.String("openinference.span.kind", "LLM"),
		attribute.String("gen_ai.request.model", model),
		attribute.String("output.mime_type", "text/plain"),
	}
	if InRun(ctx) {
		attrs = append(attrs, sessionAttr(ctx))
	}
	ctx, span := currentTracer().Start(ctx, model, trace.WithAttributes(attrs...))
	return ctx, &Step{span: span}
}

// SetUsage records the tokens the model reported for the step.
func (s *Step) SetUsage(usage Usage) {
	if s == nil {
		return
	}
	s.span.SetAttributes(
		attribute.Int64("gen_ai.usage.input_tokens", usage.InputTokens),
		attribute.Int64("gen_ai.usage.output_tokens", usage.OutputTokens),
		attribute.Int64("gen_ai.usage.total_tokens", usage.TotalTokens),
		attribute.Int64("gen_ai.usage.reasoning_tokens", usage.ReasoningTokens),
		attribute.Int64("gen_ai.usage.cache_read_input_tokens", usage.CacheReadTokens),
		attribute.Int64("gen_ai.usage.cache_creation_input_tokens", usage.CacheCreationTokens),
	)
}

// End closes the step's span with the text the model replied and the error
// that ended the stream, if one did. A step cut off by a cancelled run is not
// an error.
func (s *Step) End(ctx context.Context, output string, err error) {
	if s == nil {
		return
	}
	if output := redact.Hide(ctx, output); capturesText() && output != "" {
		s.span.SetAttributes(attribute.String("output.value", output))
	}
	end(s.span, err, cancelled(ctx, err))
}

// Usage is the token count of a model step.
type Usage struct {
	InputTokens         int64
	OutputTokens        int64
	TotalTokens         int64
	ReasoningTokens     int64
	CacheCreationTokens int64
	CacheReadTokens     int64
}

// Inject adds the trace context of ctx to headers as traceparent and
// tracestate, so a gateway receiving the request can tie what it spent on it
// to this step. It never writes to the map it is given.
func Inject(ctx context.Context, headers map[string]string) map[string]string {
	if !Enabled() {
		return headers
	}
	out := make(map[string]string, len(headers)+2)
	for k, v := range headers {
		out[k] = v
	}
	propagation.TraceContext{}.Inject(ctx, propagation.MapCarrier(out))
	return out
}

// Tool is one call to a tool. A nil Tool means tracing is off.
type Tool struct {
	span trace.Span
}

// StartTool starts the span for a tool call and returns the context to run
// the tool in.
func StartTool(ctx context.Context, name, input string) (context.Context, *Tool) {
	if !Enabled() {
		return ctx, nil
	}
	attrs := []attribute.KeyValue{
		attribute.String("openinference.span.kind", "TOOL"),
		attribute.String("tool.name", name),
		attribute.String("input.mime_type", "text/plain"),
	}
	if InRun(ctx) {
		attrs = append(attrs, sessionAttr(ctx))
	}
	if capturesText() {
		attrs = append(attrs, attribute.String("input.value", redact.Hide(ctx, input)))
	}
	ctx, span := currentTracer().Start(ctx, name, trace.WithAttributes(attrs...))
	return ctx, &Tool{span: span}
}

// End closes the tool's span with what the tool returned. isError marks a
// result the tool reported as a failure without returning a Go error. A call
// cut off by a cancelled run is not an error.
func (t *Tool) End(ctx context.Context, output string, err error, isError bool) {
	if t == nil {
		return
	}
	if output := redact.Hide(ctx, output); capturesText() && output != "" {
		t.span.SetAttributes(
			attribute.String("output.mime_type", "text/plain"),
			attribute.String("output.value", output),
		)
	}
	if isError && err == nil {
		err = errTool
	}
	end(t.span, err, cancelled(ctx, err))
}

func currentTracer() trace.Tracer {
	mu.Lock()
	defer mu.Unlock()
	return tr
}

func capturesText() bool {
	mu.Lock()
	defer mu.Unlock()
	return captureText
}

// cancelled reports whether a step or a tool call ended because its run was
// cancelled, which is how the user stopped it and not a failure of its own.
func cancelled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || ctx.Err() != nil
}

func end(span trace.Span, err error, cancelled bool) {
	switch {
	case cancelled:
		span.SetAttributes(attribute.Bool("crush.cancelled", true))
	case err == nil:
		span.SetStatus(codes.Ok, "")
	default:
		span.SetStatus(codes.Error, err.Error())
		span.RecordError(err)
	}
	span.End()
}
