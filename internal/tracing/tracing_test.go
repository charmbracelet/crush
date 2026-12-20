package tracing

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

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

// clearExporterEnv leaves the environment saying nothing about tracing.
func clearExporterEnv(t *testing.T) {
	t.Helper()

	for _, k := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_PROTOCOL",
		"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
		"OTEL_EXPORTER_OTLP_HEADERS",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS",
		"OTEL_TRACES_EXPORTER",
		"OTEL_SERVICE_NAME",
		"OTEL_RESOURCE_ATTRIBUTES",
	} {
		t.Setenv(k, "")
	}
}

func TestNewWithoutConfigurationStaysOff(t *testing.T) {
	clearExporterEnv(t)

	var nilTracer *Tracer
	tracer := New(t.Context(), Options{})
	for _, off := range []*Tracer{tracer, nilTracer} {
		require.False(t, off.Enabled())
		// Shutting down what was never started is not an error.
		off.Shutdown(t.Context())
		// Starting a run, a step or a tool makes no span.
		ctx, run := off.StartRun(t.Context(), "session-1", "", "Go")
		require.Nil(t, run)
		require.False(t, InRun(ctx))
		_, step := off.StartStep(ctx, "qwen", "")
		_, tool := off.StartTool(ctx, "bash", "ls", "")
		run.End(ctx, "", nil, false)
		step.End(ctx, "", nil)
		tool.End(ctx, "", nil, false)
	}
}

// A configured endpoint that is not a URL leaves tracing off, as promised,
// rather than silently sending spans to the exporter's default host.
func TestNewRejectsBadEndpoint(t *testing.T) {
	clearExporterEnv(t)

	for _, endpoint := range []string{"://bad", "not-a-url", "http://%zz", "https://", "ftp://collector.example"} {
		require.False(t, New(t.Context(), Options{Endpoint: endpoint}).Enabled(), endpoint)
		require.Error(t, ValidateEndpoint(endpoint), endpoint)
	}
	for _, endpoint := range []string{"", "http://localhost:4318", "https://collector.example/otlp/v1/traces"} {
		require.NoError(t, ValidateEndpoint(endpoint), endpoint)
	}
	require.Error(t, ValidateProtocol("grpc"))
	require.NoError(t, ValidateProtocol("json"))
	require.NoError(t, ValidateProtocol("http/protobuf"))
	require.False(t, New(t.Context(), Options{Endpoint: "http://localhost:4318", Protocol: "grpc"}).Enabled(),
		"an unknown protocol leaves tracing off")
}

// Each Tracer is its own: shutting one down leaves another exporting, and a
// workspace whose configuration differs sends to where it says.
func TestTracersAreIndependent(t *testing.T) {
	recA, recB := &tracetest.SpanRecorder{}, &tracetest.SpanRecorder{}
	a := New(t.Context(), Options{Processor: recA})
	b := New(t.Context(), Options{Processor: recB})

	a.Shutdown(t.Context())
	require.False(t, a.Enabled(), "a shut down Tracer exports nothing more")
	require.True(t, b.Enabled(), "another workspace's Tracer is not touched")

	_, run := a.StartRun(t.Context(), "session-a", "", "Go")
	require.Nil(t, run, "a shut down Tracer starts no run")
	ctx, run := b.StartRun(t.Context(), "session-b", "", "Go")
	run.End(ctx, "", nil, false)
	require.Empty(t, recA.Ended())
	require.Len(t, recB.Ended(), 1)
	b.Shutdown(t.Context())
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

// testSpans returns a Tracer recording to memory and the recorder. A Tracer
// is one test's own, so tests that use one can run in parallel.
func testSpans(t *testing.T) (*Tracer, *tracetest.SpanRecorder) {
	t.Helper()

	rec := &tracetest.SpanRecorder{}
	tracer := New(t.Context(), Options{Processor: rec})
	t.Cleanup(func() { tracer.Shutdown(context.WithoutCancel(t.Context())) })
	require.True(t, tracer.Enabled())
	return tracer, rec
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
	tracer, rec := testSpans(t)
	ctx := t.Context()

	ctx, run := tracer.StartRun(ctx, "session-1", "", "Fix the bug")
	require.NotNil(t, run)
	stepCtx, step := tracer.StartStep(ctx, "claude-test", `[{"role":"user","content":"Fix the bug"}]`,
		attribute.String("llm.input_messages.0.message.role", "user"),
		attribute.String("llm.input_messages.0.message.content", "Fix the bug"))
	stepCtx, tool := tracer.StartTool(stepCtx, "bash", "ls -la", "call-1")
	tool.End(stepCtx, "file.go", nil, false)
	step.SetUsage(Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, CacheReadTokens: 3})
	step.SetResponseID("resp-123")
	step.End(ctx, "Done", nil)
	run.End(ctx, "All fixed", nil, false)

	spans := rec.Ended()
	require.Len(t, spans, 3)
	r, s, tl := findSpan(t, spans, "Turn 1: Fix the bug"), findSpan(t, spans, "crush.llm_request"), findSpan(t, spans, "Bash")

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
	require.Equal(t, "claude-test", sa["llm.model_name"])
	require.Equal(t, "crush", sa["gen_ai.agent.name"])
	require.Equal(t, "text/plain", sa["input.mime_type"])
	require.Equal(t, `[{"role":"user","content":"Fix the bug"}]`, sa["input.value"])
	require.Equal(t, "user", sa["llm.input_messages.0.message.role"])
	require.Equal(t, "Fix the bug", sa["llm.input_messages.0.message.content"])
	require.Equal(t, "resp-123", sa["gen_ai.response.id"])
	require.Equal(t, "Done", sa["output.value"])
	require.Equal(t, "10", sa["gen_ai.usage.input_tokens"])
	require.Equal(t, "5", sa["gen_ai.usage.output_tokens"])
	require.Equal(t, "15", sa["gen_ai.usage.total_tokens"])
	require.Equal(t, "3", sa["gen_ai.usage.cache_read_input_tokens"])
	require.Equal(t, "0", sa["gen_ai.usage.reasoning_tokens"])

	ta := spanAttrs(tl)
	require.Equal(t, "TOOL", ta["openinference.span.kind"])
	require.Equal(t, "bash", ta["tool.name"])
	require.Equal(t, "execute_tool", ta["gen_ai.operation.name"])
	require.Equal(t, "bash", ta["gen_ai.tool.name"])
	require.Equal(t, "call-1", ta["tool.id"])
	require.Equal(t, "call-1", ta["gen_ai.tool.call.id"])
	require.Equal(t, "ls -la", ta["input.value"])
	require.Equal(t, "file.go", ta["output.value"])

	// The recorder only holds ended spans, so all three are closed.
	resAttrs := map[string]attribute.Value{}
	for _, kv := range spans[0].Resource().Attributes() {
		resAttrs[string(kv.Key)] = kv.Value
	}
	require.Equal(t, "crush", resAttrs["service.name"].AsString())
	require.Equal(t, "openinference.instrumentation.crush", spans[0].InstrumentationScope().Name)
}

// A run traces under the conversation id it is given, and the steps and tool
// calls beneath it carry the same id, so a back end files a subagent with
// the run that dispatched it as one conversation. An empty conversation id
// falls back to the session.
func TestRunCarriesConversationID(t *testing.T) {
	tracer, rec := testSpans(t)

	ctx, run := tracer.StartRun(t.Context(), "session-1", "conv-1", "With conversation")
	require.Equal(t, "conv-1", ConversationID(ctx))
	_, step := tracer.StartStep(ctx, "qwen", "")
	_, tool := tracer.StartTool(ctx, "bash", "ls", "call-1")
	tool.End(ctx, "", nil, false)
	step.End(ctx, "", nil)
	run.End(ctx, "", nil, false)

	for _, name := range []string{"Turn 1: With conversation", "crush.llm_request", "Bash"} {
		require.Equal(t, "conv-1",
			spanAttrs(findSpan(t, rec.Ended(), name))["gen_ai.conversation.id"], name)
	}

	// Without a conversation id the run names its session.
	ctx2, fallback := tracer.StartRun(t.Context(), "session-2", "", "Without")
	require.Equal(t, "session-2", ConversationID(ctx2))
	fallback.End(ctx2, "", nil, false)
	require.Equal(t, "session-2",
		spanAttrs(findSpan(t, rec.Ended(), "Turn 1: Without"))["gen_ai.conversation.id"])
}

func TestRunEndsWithError(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx := t.Context()

	ctx, run := tracer.StartRun(ctx, "session-1", "", "Go")
	run.End(ctx, "", errors.New("provider exploded"), false)
	run.End(ctx, "", nil, false)

	sp := findSpan(t, rec.Ended(), "Turn 1: Go")
	require.Equal(t, "Error", sp.Status().Code.String())
	require.Len(t, sp.Events(), 1, "the error is recorded as an event")
	_, ok := spanAttrs(sp)["output.value"]
	require.False(t, ok, "an empty output sets no attribute")
}

// A cancelled run is marked as such and is not an error.
func TestRunCancelled(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx := t.Context()

	_, run := tracer.StartRun(ctx, "session-1", "", "Go")
	run.End(ctx, "", context.Canceled, true)

	sp := findSpan(t, rec.Ended(), "Turn 1: Go")
	attrs := spanAttrs(sp)
	require.Equal(t, "true", attrs["crush.cancelled"])
	require.Equal(t, "Unset", sp.Status().Code.String())
}

// A tool that reports a failure without a Go error is an error span.
func TestToolIsError(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx := t.Context()

	_, tool := tracer.StartTool(ctx, "bash", "false", "call-false")
	tool.End(ctx, "exit status 1", nil, true)

	sp := findSpan(t, rec.Ended(), "Bash")
	require.Equal(t, "Error", sp.Status().Code.String())
}

// Every span of a run names the run's session. LiteLLM Lens gives a trace id
// by session, so a step or a tool call that names none is filed apart from
// its run.
func TestRunSpansNameTheSession(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx := t.Context()

	ctx, run := tracer.StartRun(ctx, "session-7", "", "Go")
	_, step := tracer.StartStep(ctx, "qwen", "")
	step.End(ctx, "ok", nil)
	_, tool := tracer.StartTool(ctx, "bash", "ls", "call-bash")
	tool.End(ctx, "", nil, false)
	run.End(ctx, "ok", nil, false)

	for _, name := range []string{"Turn 1: Go", "crush.llm_request", "Bash"} {
		require.Equal(t, "session-7", spanAttrs(findSpan(t, rec.Ended(), name))["session.id"], name)
	}
}

// A step or a tool call cut off by a cancelled run is marked cancelled, not
// failed: the user stopped it, and nothing broke.
func TestStepAndToolCancelled(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx, cancel := context.WithCancel(t.Context())

	_, step := tracer.StartStep(ctx, "qwen", "")
	_, tool := tracer.StartTool(ctx, "bash", "sleep 100", "call-sleep")
	cancel()
	step.End(ctx, "", context.Canceled)
	tool.End(ctx, "", nil, false)

	for _, name := range []string{"crush.llm_request", "Bash"} {
		sp := findSpan(t, rec.Ended(), name)
		require.Equal(t, "Unset", sp.Status().Code.String(), name)
		require.Equal(t, "true", spanAttrs(sp)["crush.cancelled"], name)
	}
}

// A deadline is not the user cancelling: the span is an error, as any other
// failure is.
func TestDeadlineIsNotCancellation(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)

	_, step := tracer.StartStep(ctx, "qwen", "")
	step.End(ctx, "", context.DeadlineExceeded)
	_, tool := tracer.StartTool(ctx, "bash", "sleep 100", "call-sleep")
	tool.End(ctx, "", nil, false)

	sp := findSpan(t, rec.Ended(), "crush.llm_request")
	require.Equal(t, "Error", sp.Status().Code.String())
	require.NotContains(t, spanAttrs(sp), "crush.cancelled")

	sp = findSpan(t, rec.Ended(), "Bash")
	require.NotContains(t, spanAttrs(sp), "crush.cancelled", "a tool that ran past the deadline is not a cancellation")
	require.Equal(t, "Ok", sp.Status().Code.String(), "and it did not fail either")
}

// A tool call made on the run's context, which is how an agent runs its
// tools, is a child of the latest model step, not a sibling of it. Before any
// step, and with the tracing off, the run is the parent.
func TestToolIsChildOfLatestStep(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx := t.Context()

	ctx, run := tracer.StartRun(ctx, "session-1", "", "Go")
	stepCtx, step := tracer.StartStep(ctx, "claude-test", "")
	step.End(stepCtx, "calling a tool", nil)
	toolCtx, tool := tracer.StartTool(ctx, "bash", "ls", "call-bash")
	tool.End(toolCtx, "file.go", nil, false)
	_, step = tracer.StartStep(ctx, "qwen", "")
	step.End(ctx, "done", nil)
	toolCtx, tool = tracer.StartTool(ctx, "view", "file.go", "call-view")
	tool.End(toolCtx, "", nil, false)
	run.End(ctx, "ok", nil, false)

	spans := rec.Ended()
	// Both steps are named crush.llm_request; tell them apart by their model.
	stepsByModel := map[string]sdktrace.ReadOnlySpan{}
	for _, sp := range spans {
		if sp.Name() == "crush.llm_request" {
			stepsByModel[spanAttrs(sp)["gen_ai.request.model"]] = sp
		}
	}
	for toolName, model := range map[string]string{"Bash": "claude-test", "view": "qwen"} {
		toolSpan := findSpan(t, spans, toolName)
		require.Equal(t, stepsByModel[model].SpanContext().SpanID(), toolSpan.Parent().SpanID(), toolName)
		require.Equal(t, "session-1", spanAttrs(toolSpan)["session.id"], toolName)
	}

	// The tool still runs in a context that carries the run's values.
	ctx, run = tracer.StartRun(ctx, "session-2", "", "Go")
	toolCtx, tool = tracer.StartTool(ctx, "ls", "-a", "call-ls2")
	require.True(t, InRun(toolCtx), "the tool's context is still inside the run")
	tool.End(toolCtx, "", nil, false)
	run.End(ctx, "", nil, false)
	require.Equal(t, run.span.SpanContext().SpanID(), findSpan(t, rec.Ended(), "ls").Parent().SpanID(),
		"a tool before any step is a child of the run")
}

// Secrets are hidden in whatever a span carries.
// Secrets are hidden in whatever a span carries, the text of an error
// included, and whether or not text is being captured.
func TestRedactsText(t *testing.T) {
	tracer, rec := testSpans(t)
	ctx := redact.WithEnabled(t.Context(), true)

	_, tool := tracer.StartTool(ctx, "bash", "export API_KEY=sk-hunter2hunter2hunter2", "call-export")
	tool.End(ctx, "API_KEY=<-> Bearer sk-hunter2hunter2hunter2", nil, false)

	attrs := spanAttrs(findSpan(t, rec.Ended(), "Bash"))
	require.NotContains(t, attrs["input.value"], "hunter2hunter2hunter2")
	require.NotContains(t, attrs["output.value"], "hunter2hunter2hunter2")
	require.Contains(t, attrs["input.value"], "API_KEY")

	boom := errors.New("request failed: Bearer sk-hunter2hunter2hunter2")
	_, tool = tracer.StartTool(ctx, "bash", "true", "call-true")
	tool.End(ctx, "", boom, false)
	sp := rec.Ended()[len(rec.Ended())-1]
	require.Equal(t, "Bash", sp.Name())
	require.NotContains(t, sp.Status().Description, "hunter2hunter2hunter2")
	require.Len(t, sp.Events(), 1)
	for _, kv := range sp.Events()[0].Attributes {
		require.NotContains(t, kv.Value.AsString(), "hunter2hunter2hunter2", kv.Key)
	}
}

// CRUSH_OTEL_CAPTURE_CONTENT=false keeps the structure and drops the text.
func TestCaptureContentOff(t *testing.T) {
	rec := &tracetest.SpanRecorder{}
	no := false
	tracer := New(t.Context(), Options{Processor: rec, CaptureContent: &no})
	t.Cleanup(func() { tracer.Shutdown(context.WithoutCancel(t.Context())) })
	ctx := t.Context()

	ctx, run := tracer.StartRun(ctx, "session-1", "", "secret prompt")
	_, step := tracer.StartStep(ctx, "claude-test", "")
	step.End(ctx, "secret reply", nil)
	run.End(ctx, "secret output", nil, false)

	for _, sp := range rec.Ended() {
		attrs := spanAttrs(sp)
		require.NotContains(t, attrs, "input.value", sp.Name())
		require.NotContains(t, attrs, "output.value", sp.Name())
	}
	attrs := spanAttrs(findSpan(t, rec.Ended(), "Turn 1: secret prompt"))
	require.Equal(t, "AGENT", attrs["openinference.span.kind"], "the structure is kept")
	attrs = spanAttrs(findSpan(t, rec.Ended(), "crush.llm_request"))
	require.Equal(t, "claude-test", attrs["gen_ai.request.model"])
}

func TestInject(t *testing.T) {
	t.Run("Outside a run", func(t *testing.T) {
		provided := map[string]string{"x": "y"}
		require.Equal(t, provided, Inject(t.Context(), provided))
		require.Equal(t, map[string]string{"x": "y"}, provided, "the map is returned untouched")
	})

	t.Run("In a run", func(t *testing.T) {
		tracer, _ := testSpans(t)

		ctx, run := tracer.StartRun(t.Context(), "session-1", "", "Go")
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

// A collector for a test, counting what each content type it was sent.
type collector struct {
	srv      *httptest.Server
	mu       sync.Mutex
	requests []string // the content type of each request
}

func newCollector(t *testing.T) *collector {
	t.Helper()

	c := &collector{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// An endpoint from the environment with no path is posted to the
		// root, as the exporter's own reader of it does.
		c.mu.Lock()
		defer c.mu.Unlock()
		ct := r.Header.Get("Content-Type")
		if len(body) < 2 {
			ct = "empty"
		}
		c.requests = append(c.requests, ct)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *collector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

// export sends one span through a Tracer built from opts and the environment,
// and returns how many requests each collector had by then.
func export(t *testing.T, opts Options) func(*collector) int {
	t.Helper()

	tracer := New(t.Context(), opts)
	require.True(t, tracer.Enabled(), "tracing is on")
	ctx, run := tracer.StartRun(t.Context(), "session-1", "", "Go")
	run.End(ctx, "", nil, false)
	require.NoError(t, tracer.provider.ForceFlush(t.Context()))
	tracer.Shutdown(t.Context())
	return (*collector).count
}

// Where both the configuration and the environment name an endpoint or a
// protocol, the environment wins, as the OpenTelemetry convention says.
func TestEnvironmentWinsOverOptions(t *testing.T) {
	clearExporterEnv(t)

	configured, fromEnv := newCollector(t), newCollector(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", fromEnv.srv.URL)
	count := export(t, Options{Endpoint: configured.srv.URL + "/v1/traces"})
	require.Equal(t, 1, count(fromEnv), "the environment's endpoint receives the spans")
	require.Equal(t, 0, count(configured), "the configured endpoint receives none")

	configured, fromEnv = newCollector(t), newCollector(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", fromEnv.srv.URL)
	count = export(t, Options{Endpoint: configured.srv.URL})
	require.Equal(t, 1, count(fromEnv))
	require.Equal(t, 0, count(configured))
}

func TestProtocolPrecedence(t *testing.T) {
	clearExporterEnv(t)

	// The configuration's protocol, with nothing in the environment.
	c := newCollector(t)
	export(t, Options{Endpoint: c.srv.URL, Protocol: "json"})
	require.Equal(t, []string{"application/json"}, c.requests)

	c = newCollector(t)
	export(t, Options{Endpoint: c.srv.URL})
	require.Equal(t, []string{"application/x-protobuf"}, c.requests, "http/protobuf is the default")

	// The environment's protocol, with both naming one.
	c = newCollector(t)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/protobuf")
	export(t, Options{Endpoint: c.srv.URL, Protocol: "json"})
	require.Equal(t, []string{"application/x-protobuf"}, c.requests)

	c = newCollector(t)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/json")
	export(t, Options{Endpoint: c.srv.URL, Protocol: "http/protobuf"})
	require.Equal(t, []string{"application/json"}, c.requests)
}

// Configured headers are sent, under the environment's where both name one.
func TestHeadersAreSent(t *testing.T) {
	clearExporterEnv(t)

	var mu sync.Mutex
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=Bearer%20from-env,x-shared=env")
	export(t, Options{
		Endpoint: srv.URL,
		Headers:  map[string]string{"Authorization": "Bearer from-config", "X-Shared": "config", "X-Only-Config": "1"},
	})
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, "Bearer from-env", got.Get("Authorization"), "the environment's header wins")
	require.Equal(t, "env", got.Get("X-Shared"))
	require.Equal(t, "1", got.Get("X-Only-Config"), "the configuration fills what the environment leaves")

	require.False(t, New(t.Context(), Options{
		Endpoint: srv.URL,
		Headers:  map[string]string{"bad name": "1"},
	}).Enabled(), "a header HTTP cannot carry leaves tracing off")
}

func TestEnvironmentHeaders(t *testing.T) {
	t.Parallel()

	require.Equal(t, map[string]string{"Authorization": "Bearer a b"}, envHeaders([]string{
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer%20a%20b",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS=Authorization=Bearer%20a%20b",
	}))
	require.Equal(t, map[string]string{"A": "1", "B": "2=x"}, envHeaders([]string{
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS=A=1,B=2%3Dx",
		"OTEL_EXPORTER_OTLP_HEADERS=C=3",
	}), "the traces-specific headers win over the generic ones")
	require.Equal(t, map[string]string{"Authorization": "Bearer abc+def"}, envHeaders([]string{
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer abc+def",
	}), "a plus is a plus, as in the exporter's own reader, not a space")
	require.Equal(t, map[string]string{"X-A": " 1 "}, envHeaders([]string{
		"OTEL_EXPORTER_OTLP_HEADERS= X-A = %201%20 ",
	}), "surrounding whitespace is trimmed, and encoded whitespace kept")
	require.Empty(t, envHeaders([]string{"OTEL_EXPORTER_OTLP_HEADERS=oops"}))
	require.Empty(t, envHeaders([]string{"OTEL_EXPORTER_OTLP_HEADERS=bad name=1"}), "an invalid name is dropped")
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
