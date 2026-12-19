package agent

import (
	"context"
	"errors"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/charmbracelet/crush/internal/tracing"
)

// recordedModel is a [fantasy.LanguageModel] that notes the call it was
// given and streams a fixed set of parts.
type recordedModel struct {
	fantasy.LanguageModel
	call   fantasy.Call
	parts  []fantasy.StreamPart
	err    error
	stream func(yield func(fantasy.StreamPart) bool)
}

func (m *recordedModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.call = call
	if m.err != nil {
		return nil, m.err
	}
	if m.stream != nil {
		return m.stream, nil
	}
	return func(yield func(fantasy.StreamPart) bool) {
		for _, part := range m.parts {
			if !yield(part) {
				return
			}
		}
	}, nil
}

// recordedTool is a [fantasy.AgentTool] that notes the call it was given
// and returns a fixed response.
type recordedTool struct {
	fantasy.AgentTool
	call fantasy.ToolCall
	resp fantasy.ToolResponse
	err  error
}

func (t *recordedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	t.call = call
	return t.resp, t.err
}

// testTracing turns tracing on for one test. Tracing is configured once per
// process, so the tests that use it cannot be parallel with each other.
func testTracing(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()

	rec, stop := tracing.StartTesting(t.Context())
	t.Cleanup(stop)
	t.Cleanup(func() {
		for _, span := range rec.Ended() {
			require.False(t, span.EndTime().IsZero(), "span %s was not ended", span.Name())
		}
	})
	return rec
}

func spanByName(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()

	for _, span := range spans {
		if span.Name() == name {
			return span
		}
	}
	require.FailNow(t, "no span named "+name)
	return nil
}

func spanAttr(t *testing.T, span sdktrace.ReadOnlySpan, key string) string {
	t.Helper()

	for _, kv := range span.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}
	require.FailNow(t, "span "+span.Name()+" has no attribute "+key)
	return ""
}

// streamAll drains the model's stream and returns every part it yielded.
func streamAll(t *testing.T, ctx context.Context, m fantasy.LanguageModel, call fantasy.Call) []fantasy.StreamPart {
	t.Helper()

	stream, err := m.Stream(ctx, call)
	require.NoError(t, err)
	var parts []fantasy.StreamPart
	stream(func(part fantasy.StreamPart) bool {
		parts = append(parts, part)
		return true
	})
	return parts
}

// With tracing off the model is called exactly as it would be without the
// wrapper: no span, and the headers as they were. This test runs first,
// before the others turn tracing on.
func TestTracingModelOff(t *testing.T) {
	require.False(t, tracing.Enabled())
	inner := &recordedModel{parts: []fantasy.StreamPart{{Type: fantasy.StreamPartTypeTextDelta, Delta: "hi"}}}
	call := fantasy.Call{Headers: map[string]string{"x": "y"}}

	parts := streamAll(t, t.Context(), newTracingModel(inner, "claude-test"), call)

	require.Len(t, parts, 1)
	require.Equal(t, "hi", parts[0].Delta)
	require.Equal(t, map[string]string{"x": "y"}, inner.call.Headers)
	require.Nil(t, newTracingModel(nil, "claude-test"))
}

func TestTracingModelCapturesStep(t *testing.T) {
	rec := testTracing(t)
	inner := &recordedModel{parts: []fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeTextStart},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "Hello"},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: ", world"},
		{Type: fantasy.StreamPartTypeFinish, Usage: fantasy.Usage{
			InputTokens: 12, OutputTokens: 3, TotalTokens: 15, CacheReadTokens: 7,
		}},
	}}

	// A run span is the parent the step hangs from.
	ctx, run := tracing.StartRun(t.Context(), "session-1", "Say hello")
	parts := streamAll(t, ctx, newTracingModel(inner, "claude-test"), fantasy.Call{
		Headers: map[string]string{"authorization": "Bearer token"},
	})
	run.End(t.Context(), "Hello, world", nil, false)

	require.Len(t, parts, 4, "every part reaches the consumer unchanged")
	require.Regexp(t, `^00-[0-9a-f]{32}-[0-9a-f]{16}-01$`, inner.call.Headers["traceparent"],
		"the request carries the step's trace context")
	require.Equal(t, "Bearer token", inner.call.Headers["authorization"], "existing headers are kept")

	span := spanByName(t, rec.Ended(), "claude-test")
	require.Equal(t, "LLM", spanAttr(t, span, "openinference.span.kind"))
	require.Equal(t, "claude-test", spanAttr(t, span, "gen_ai.request.model"))
	require.Equal(t, "Hello, world", spanAttr(t, span, "output.value"))
	require.Equal(t, "12", spanAttr(t, span, "gen_ai.usage.input_tokens"))
	require.Equal(t, "3", spanAttr(t, span, "gen_ai.usage.output_tokens"))
	require.Equal(t, "15", spanAttr(t, span, "gen_ai.usage.total_tokens"))
	require.Equal(t, "7", spanAttr(t, span, "gen_ai.usage.cache_read_input_tokens"))
	require.Equal(t, "Ok", span.Status().Code.String(), "a successful call is an ok span")
}

func TestTracingModelError(t *testing.T) {
	rec := testTracing(t)
	boom := errors.New("the stream broke")

	// An error part ends the span as an error while the part still
	// reaches the consumer.
	inner := &recordedModel{parts: []fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "partial"},
		{Type: fantasy.StreamPartTypeError, Error: boom},
	}}
	ctx, run := tracing.StartRun(t.Context(), "session-1", "Say hello")
	parts := streamAll(t, ctx, newTracingModel(inner, "claude-test"), fantasy.Call{})
	run.End(t.Context(), "", boom, false)
	require.Len(t, parts, 2)
	span := spanByName(t, rec.Ended(), "claude-test")
	require.Equal(t, "Error", span.Status().Code.String())
	require.Equal(t, "partial", spanAttr(t, span, "output.value"))

	// A request that fails before it streams ends the span the same way.
	inner = &recordedModel{err: boom}
	ctx, run = tracing.StartRun(t.Context(), "session-1", "Say hello")
	_, err := newTracingModel(inner, "claude-test").Stream(ctx, fantasy.Call{})
	run.End(t.Context(), "", boom, false)
	require.ErrorIs(t, err, boom)
	spans := rec.Ended()
	require.Len(t, spans, 4, "two runs, each with its step")
	require.Equal(t, "Error", spans[2].Status().Code.String())
}

// The consumer may stop reading a stream early; the span is still ended.
func TestTracingModelStopsEarly(t *testing.T) {
	rec := testTracing(t)
	inner := &recordedModel{parts: []fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "one"},
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "two"},
	}}

	ctx, run := tracing.StartRun(t.Context(), "session-1", "Say hello")
	stream, err := newTracingModel(inner, "claude-test").Stream(ctx, fantasy.Call{})
	require.NoError(t, err)
	stream(func(fantasy.StreamPart) bool { return false })
	run.End(t.Context(), "one", nil, false)

	span := spanByName(t, rec.Ended(), "claude-test")
	require.Equal(t, "one", spanAttr(t, span, "output.value"))
}

func TestTracingTool(t *testing.T) {
	rec := testTracing(t)
	inner := &recordedTool{resp: fantasy.ToolResponse{Content: "file.go"}}

	ctx, run := tracing.StartRun(t.Context(), "session-1", "Show file.go")
	resp, err := traceTools([]fantasy.AgentTool{inner})[0].Run(ctx, fantasy.ToolCall{
		ID: "call-1", Name: "view", Input: "file.go",
	})
	require.NoError(t, err)
	require.Equal(t, "file.go", resp.Content)
	require.Equal(t, "call-1", inner.call.ID)

	span := spanByName(t, rec.Ended(), "view")
	require.Equal(t, "TOOL", spanAttr(t, span, "openinference.span.kind"))
	require.Equal(t, "view", spanAttr(t, span, "tool.name"))
	require.Equal(t, "file.go", spanAttr(t, span, "input.value"))
	require.Equal(t, "file.go", spanAttr(t, span, "output.value"))
	require.Equal(t, "Ok", span.Status().Code.String(), "a successful call is an ok span")

	// A failure the tool reports, and a Go error, both make an error span.
	failed := &recordedTool{resp: fantasy.ToolResponse{Content: "exit status 1", IsError: true}}
	_, _ = traceTools([]fantasy.AgentTool{failed})[0].Run(ctx, fantasy.ToolCall{Name: "bash"})
	broken := &recordedTool{resp: fantasy.ToolResponse{Content: "no such file"}, err: errors.New("open failed")}
	_, _ = traceTools([]fantasy.AgentTool{broken})[0].Run(ctx, fantasy.ToolCall{Name: "bash"})
	spans := rec.Ended()
	require.Len(t, spans, 3)
	for _, s := range spans[1:] {
		require.Equal(t, "Error", s.Status().Code.String())
	}
	run.End(t.Context(), "file.go", nil, false)
}

// A model request or a tool call outside any run is not traced. The request
// that titles a session is one: recorded, it would be a trace of its own
// that belongs to no agent.
func TestTracingSkipsOutsideARun(t *testing.T) {
	rec := testTracing(t)
	inner := &recordedModel{parts: []fantasy.StreamPart{
		{Type: fantasy.StreamPartTypeTextDelta, Delta: "A title"},
	}}

	streamAll(t, t.Context(), newTracingModel(inner, "small"), fantasy.Call{})
	_, _ = traceTools([]fantasy.AgentTool{&recordedTool{}})[0].Run(t.Context(), fantasy.ToolCall{Name: "view"})

	require.Empty(t, rec.Ended())
	require.NotContains(t, inner.call.Headers, "traceparent", "an untraced request is left as it was")
}

func TestTraceToolsEmpty(t *testing.T) {
	t.Parallel()

	require.Empty(t, traceTools(nil))
}
