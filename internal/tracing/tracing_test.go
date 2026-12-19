package tracing

import (
	"context"
	"errors"
	"testing"

	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestConfigured(t *testing.T) {
	t.Parallel()

	tests := [...]struct {
		name string
		env  []string
		want bool
	}{
		{"Nothing set", nil, false},
		{"Endpoint set", []string{"OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318"}, true},
		{"Traces endpoint set", []string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://localhost:4318"}, true},
		{"Exporter is otlp", []string{"OTEL_TRACES_EXPORTER=otlp"}, true},
		{"None wins over endpoint", []string{
			"OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318",
			"OTEL_TRACES_EXPORTER=none",
		}, false},
		{"None wins over otlp", []string{"OTEL_TRACES_EXPORTER=NONE"}, false},
		{"Empty endpoint", []string{"OTEL_EXPORTER_OTLP_ENDPOINT="}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tt.want, configured(tt.env))
		})
	}
}

func TestIsFalse(t *testing.T) {
	t.Parallel()

	for _, v := range []string{"0", "false", "FALSE", " No ", "off"} {
		require.True(t, isFalse(v), v)
	}
	for _, v := range []string{"", "1", "true", "yes"} {
		require.False(t, isFalse(v), v)
	}
}

// OTEL_SERVICE_NAME is the agent name of every run span.
func TestBuildResource_ServiceName(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")

	for _, tt := range [...]struct{ name, env, want string }{
		{"default", "", "crush"},
		{"override", "my-crush", "my-crush"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("OTEL_SERVICE_NAME", tt.env)

			res, err := buildResource(t.Context(), Options{})
			require.NoError(t, err)
			name, ok := res.Set().Value("service.name")
			require.True(t, ok)
			require.Equal(t, tt.want, name.AsString())
			_, ok = res.Set().Value("telemetry.sdk.language")
			require.True(t, ok, "the SDK's own description is kept")
		})
	}
}

func TestBuildResource_AttributesFromEnv(t *testing.T) {
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=ci")

	res, err := buildResource(t.Context(), Options{})
	require.NoError(t, err)
	v, ok := res.Set().Value("deployment.environment.name")
	require.True(t, ok)
	require.Equal(t, "ci", v.AsString())
}

func TestInitWithoutEnvStaysOff(t *testing.T) {
	for _, k := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_TRACES_EXPORTER",
	} {
		t.Setenv(k, "")
	}

	Init(t.Context(), Options{})
	require.False(t, Enabled())
	// Shutting down what was never started is not an error.
	Shutdown(t.Context())
}

// A nil Run, Step or Tool means tracing is off and does nothing.
func TestNilSpansAreNoOps(t *testing.T) {
	t.Parallel()

	var (
		run  *Run
		step *Step
		tool *Tool
	)
	run.End(t.Context(), "out", nil, false)
	step.End(t.Context(), "out", nil)
	step.SetUsage(Usage{})
	tool.End(t.Context(), "out", nil, false)
}

// A running test provider spans the tests that need one; they cannot be
// parallel with each other.
func testSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()

	rec, stop := StartTesting(t.Context())
	t.Cleanup(stop)
	require.True(t, Enabled())
	return rec
}

func findSpan(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()

	for _, s := range spans {
		if s.Name() == name {
			return s
		}
	}
	require.FailNow(t, "no span named "+name)
	return nil
}

func spanAttrs(s sdktrace.ReadOnlySpan) map[string]string {
	attrs := map[string]string{}
	for _, kv := range s.Attributes() {
		attrs[string(kv.Key)] = kv.Value.String()
	}
	return attrs
}

// A run, a step beneath it and a tool beneath the step export as three
// linked spans with their own attributes.
func TestRunStepTool(t *testing.T) {
	rec := testSpans(t)
	ctx := t.Context()

	ctx, run := StartRun(ctx, "session-1", "Fix the bug")
	require.NotNil(t, run)
	stepCtx, step := StartStep(ctx, "claude-test")
	stepCtx, tool := StartTool(stepCtx, "bash", "ls -la")
	tool.End(stepCtx, "file.go", nil, false)
	step.SetUsage(Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CacheReadTokens: 3})
	step.End(ctx, "Done", nil)
	run.End(ctx, "All fixed", nil, false)

	spans := rec.Ended()
	require.Len(t, spans, 3)
	r, s, tl := findSpan(t, spans, "crush"), findSpan(t, spans, "claude-test"), findSpan(t, spans, "bash")

	require.Equal(t, r.SpanContext().SpanID(), s.Parent().SpanID(), "the step is a child of the run")
	require.Equal(t, s.SpanContext().SpanID(), tl.Parent().SpanID(), "the tool is a child of the step")
	require.Equal(t, r.SpanContext().TraceID(), tl.SpanContext().TraceID(), "all share a trace")

	ra := spanAttrs(r)
	require.Equal(t, "AGENT", ra["openinference.span.kind"])
	require.Equal(t, "crush", ra["gen_ai.agent.name"])
	require.Equal(t, "session-1", ra["session.id"])
	require.Equal(t, "Fix the bug", ra["input.value"])
	require.Equal(t, "All fixed", ra["output.value"])
	require.Equal(t, "text/plain", ra["input.mime_type"])
	require.Equal(t, "text/plain", ra["output.mime_type"])

	sa := spanAttrs(s)
	require.Equal(t, "LLM", sa["openinference.span.kind"])
	require.Equal(t, "claude-test", sa["gen_ai.request.model"])
	require.Equal(t, "Done", sa["output.value"])
	require.Equal(t, "10", sa["gen_ai.usage.input_tokens"])
	require.Equal(t, "5", sa["gen_ai.usage.output_tokens"])
	require.Equal(t, "15", sa["gen_ai.usage.total_tokens"])
	require.Equal(t, "3", sa["gen_ai.usage.cache_read_input_tokens"])
	require.Equal(t, "0", sa["gen_ai.usage.reasoning_tokens"])

	ta := spanAttrs(tl)
	require.Equal(t, "TOOL", ta["openinference.span.kind"])
	require.Equal(t, "bash", ta["tool.name"])
	require.Equal(t, "ls -la", ta["input.value"])
	require.Equal(t, "file.go", ta["output.value"])

	// The recorder only holds ended spans, so all three are closed.
	resAttrs := map[string]attribute.Value{}
	for _, kv := range spans[0].Resource().Attributes() {
		resAttrs[string(kv.Key)] = kv.Value
	}
	require.Equal(t, "crush", resAttrs["service.name"].AsString())
	require.Equal(t, "github.com/charmbracelet/crush", spans[0].InstrumentationScope().Name)
}

func TestRunEndsWithError(t *testing.T) {
	rec := testSpans(t)
	ctx := t.Context()

	ctx, run := StartRun(ctx, "session-1", "Go")
	run.End(ctx, "", errors.New("provider exploded"), false)
	run.End(ctx, "", nil, errors.Is(nil, context.Canceled))

	sp := findSpan(t, rec.Ended(), "crush")
	require.Equal(t, "Error", sp.Status().Code.String())
	require.Len(t, sp.Events(), 1, "the error is recorded as an event")
	_, ok := spanAttrs(sp)["output.value"]
	require.False(t, ok, "an empty output sets no attribute")
}

// A cancelled run is marked as such and is not an error.
func TestRunCancelled(t *testing.T) {
	rec := testSpans(t)
	ctx := t.Context()

	_, run := StartRun(ctx, "session-1", "Go")
	run.End(ctx, "", context.Canceled, true)

	sp := findSpan(t, rec.Ended(), "crush")
	attrs := spanAttrs(sp)
	require.Equal(t, "true", attrs["crush.cancelled"])
	require.Equal(t, "Unset", sp.Status().Code.String())
}

// A tool that reports a failure without a Go error is an error span.
func TestToolIsError(t *testing.T) {
	rec := testSpans(t)
	ctx := t.Context()

	_, tool := StartTool(ctx, "bash", "false")
	tool.End(ctx, "exit status 1", nil, true)

	sp := findSpan(t, rec.Ended(), "bash")
	require.Equal(t, "Error", sp.Status().Code.String())
}

// Every span of a run names the run's session. LiteLLM Lens gives a trace id
// by session, so a step or a tool call that names none is filed apart from
// its run.
func TestRunSpansNameTheSession(t *testing.T) {
	rec := testSpans(t)
	ctx := t.Context()

	ctx, run := StartRun(ctx, "session-7", "Go")
	_, step := StartStep(ctx, "qwen")
	step.End(ctx, "ok", nil)
	_, tool := StartTool(ctx, "bash", "ls")
	tool.End(ctx, "", nil, false)
	run.End(ctx, "ok", nil, false)

	for _, name := range []string{"crush", "qwen", "bash"} {
		require.Equal(t, "session-7", spanAttrs(findSpan(t, rec.Ended(), name))["session.id"], name)
	}
}

// A step or a tool call cut off by a cancelled run is marked cancelled, not
// failed: the user stopped it, and nothing broke.
func TestStepAndToolCancelled(t *testing.T) {
	rec := testSpans(t)
	ctx, cancel := context.WithCancel(t.Context())

	_, step := StartStep(ctx, "qwen")
	_, tool := StartTool(ctx, "bash", "sleep 100")
	cancel()
	step.End(ctx, "", context.Canceled)
	tool.End(ctx, "", nil, false)

	for _, name := range []string{"qwen", "bash"} {
		sp := findSpan(t, rec.Ended(), name)
		require.Equal(t, "Unset", sp.Status().Code.String(), name)
		require.Equal(t, "true", spanAttrs(sp)["crush.cancelled"], name)
	}
}

// Secrets are hidden in whatever a span carries.
func TestRedactsText(t *testing.T) {
	rec := testSpans(t)
	ctx := redact.WithEnabled(t.Context(), true)

	_, tool := StartTool(ctx, "bash", "export API_KEY=sk-hunter2hunter2hunter2")
	tool.End(ctx, "API_KEY=<-> Bearer sk-hunter2hunter2hunter2", nil, false)

	attrs := spanAttrs(findSpan(t, rec.Ended(), "bash"))
	require.NotContains(t, attrs["input.value"], "hunter2hunter2hunter2")
	require.NotContains(t, attrs["output.value"], "hunter2hunter2hunter2")
	require.Contains(t, attrs["input.value"], "API_KEY")
}

// CRUSH_OTEL_CAPTURE_CONTENT=false keeps the structure and drops the text.
func TestCaptureContentOff(t *testing.T) {
	rec := testSpans(t)
	mu.Lock()
	captureText = false
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		captureText = true
		mu.Unlock()
	})
	ctx := t.Context()

	ctx, run := StartRun(ctx, "session-1", "secret prompt")
	_, step := StartStep(ctx, "claude-test")
	step.End(ctx, "secret reply", nil)
	run.End(ctx, "secret output", nil, false)

	for _, sp := range rec.Ended() {
		attrs := spanAttrs(sp)
		require.NotContains(t, attrs, "input.value", sp.Name())
		require.NotContains(t, attrs, "output.value", sp.Name())
	}
	attrs := spanAttrs(findSpan(t, rec.Ended(), "crush"))
	require.Equal(t, "AGENT", attrs["openinference.span.kind"], "the structure is kept")
	attrs = spanAttrs(findSpan(t, rec.Ended(), "claude-test"))
	require.Equal(t, "claude-test", attrs["gen_ai.request.model"])
}

func TestInject(t *testing.T) {
	t.Run("Off", func(t *testing.T) {
		// This runs first, before the parallel subtest turns tracing on.
		require.False(t, Enabled())
		provided := map[string]string{"x": "y"}
		require.Equal(t, provided, Inject(t.Context(), provided))
		require.Equal(t, map[string]string{"x": "y"}, provided, "the map is returned untouched")
	})

	t.Run("On", func(t *testing.T) {
		testSpans(t)

		ctx, run := StartRun(t.Context(), "session-1", "Go")
		defer run.End(ctx, "", nil, false)

		original := map[string]string{"authorization": "Bearer token"}
		out := Inject(ctx, original)
		require.Equal(t, map[string]string{"authorization": "Bearer token"}, original)
		require.Equal(t, "Bearer token", out["authorization"])
		require.Regexp(t, `^00-[0-9a-f]{32}-[0-9a-f]{16}-01$`, out["traceparent"])

		// The header carries the run's trace and span.
		sc := trace.SpanContextFromContext(propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier(out)))
		require.Equal(t, run.span.SpanContext().TraceID(), sc.TraceID())
		require.Equal(t, run.span.SpanContext().SpanID(), sc.SpanID())

		// A nil map comes back usable.
		out = Inject(ctx, nil)
		require.Contains(t, out, "traceparent")
	})
}

// The configuration names an exporter where the environment does not, and
// loses to the environment where both do.
func TestExporterOptions(t *testing.T) {
	t.Parallel()

	nothing := exporterOptions(Options{}, nil)
	require.Empty(t, nothing, "with nothing set the exporter reads the environment")

	got := exporterOptions(Options{
		Endpoint: "https://collector.example/v1/traces",
		Protocol: "json",
		Headers:  map[string]string{"Authorization": "Bearer from-config", "X-From": "config"},
	}, []string{"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer from-env"})
	require.Len(t, got, 3)

	byEnv := exporterOptions(Options{Protocol: "http/protobuf"}, nil)
	require.Empty(t, byEnv, "http/protobuf is the default and needs no option")
}

func TestEnvHeaders(t *testing.T) {
	t.Parallel()

	require.Equal(t, map[string]string{"Authorization": "Bearer a b"}, envHeaders([]string{
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer%20a%20b",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS=Authorization=Bearer%20a%20b",
	}))
	require.Equal(t, map[string]string{"A": "1", "B": "2=x"}, envHeaders([]string{
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS=A=1,B=2%3Dx",
		"OTEL_EXPORTER_OTLP_HEADERS=C=3",
	}), "the traces-specific headers win over the generic ones")
	require.Empty(t, envHeaders([]string{"OTEL_EXPORTER_OTLP_HEADERS=oops"}))
}

// Text is captured unless told not to be, and the environment's word wins.
func TestCapturesContent(t *testing.T) {
	t.Parallel()

	yes, no := true, false
	require.True(t, capturesContent(nil, Options{}))
	require.False(t, capturesContent(nil, Options{CaptureContent: &no}))
	require.True(t, capturesContent(nil, Options{CaptureContent: &yes}))
	require.False(t, capturesContent([]string{"CRUSH_OTEL_CAPTURE_CONTENT=false"}, Options{CaptureContent: &yes}),
		"the environment wins over the configuration")
	require.False(t, capturesContent([]string{"CRUSH_OTEL_CAPTURE_CONTENT=off"}, Options{}))
}

// A service name in the configuration is the agent name, unless the
// environment names one.
func TestBuildResource_ServiceNameFromOptions(t *testing.T) {
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")

	for _, tt := range [...]struct {
		name string
		opts Options
		want string
	}{
		{"from the options", Options{ServiceName: "my-agent"}, "my-agent"},
		{"the default", Options{}, "crush"},
	} {
		res, err := buildResource(t.Context(), tt.opts)
		require.NoError(t, err)
		name, ok := res.Set().Value("service.name")
		require.True(t, ok)
		require.Equal(t, tt.want, name.AsString(), tt.name)
	}
}

// OTEL_TRACES_EXPORTER=none turns tracing off whatever else is set.
func TestExporterDisabled(t *testing.T) {
	t.Parallel()

	require.True(t, exporterDisabled([]string{"OTEL_TRACES_EXPORTER=none"}))
	require.True(t, exporterDisabled([]string{"OTEL_TRACES_EXPORTER=None", "OTEL_EXPORTER_OTLP_ENDPOINT=http://x"}))
	require.False(t, exporterDisabled([]string{"OTEL_TRACES_EXPORTER=otlp"}))
	require.False(t, exporterDisabled(nil))
}

// A base endpoint takes the usual traces path; one with a path is kept.
func TestEndpointURL(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"https://collector.example":                "https://collector.example/v1/traces",
		"https://collector.example/":               "https://collector.example/v1/traces",
		"http://localhost:4318":                    "http://localhost:4318/v1/traces",
		"https://collector.example/otlp/v1/traces": "https://collector.example/otlp/v1/traces",
	} {
		require.Equal(t, want, endpointURL(in), in)
	}
}
