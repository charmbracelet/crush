package agent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/openrouter"
	"github.com/stretchr/testify/require"
)

// toolTurnModel streams a tool call that ends with the configured finish
// reason, then answers with text once the tool result is back.
type toolTurnModel struct {
	fakeLanguageModel
	reason           fantasy.FinishReason
	providerExecuted bool
	input            string
	calls            atomic.Int32
}

func (m *toolTurnModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	if m.calls.Add(1) > 1 {
		return func(yield func(fantasy.StreamPart) bool) {
			_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"}) &&
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: "done"}) &&
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t"}) &&
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
		}, nil
	}
	input := m.input
	if input == "" {
		input = `{}`
	}
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{
			Type:             fantasy.StreamPartTypeToolCall,
			ID:               "call_1",
			ToolCallName:     "echo",
			ToolCallInput:    input,
			ProviderExecuted: m.providerExecuted,
		}) && yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: m.reason})
	}, nil
}

func lastFinish(t *testing.T, model fantasy.LanguageModel) fantasy.FinishReason {
	t.Helper()
	stream, err := model.Stream(t.Context(), fantasy.Call{})
	require.NoError(t, err)
	var last fantasy.StreamPart
	for part := range stream {
		last = part
	}
	require.Equal(t, fantasy.StreamPartTypeFinish, last.Type)
	return last.FinishReason
}

func TestToolCallFinishModel_FinishReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		reason           fantasy.FinishReason
		providerExecuted bool
		want             fantasy.FinishReason
	}{
		{"stop with tool calls", fantasy.FinishReasonStop, false, fantasy.FinishReasonToolCalls},
		{"tool calls untouched", fantasy.FinishReasonToolCalls, false, fantasy.FinishReasonToolCalls},
		{"length stays truncated", fantasy.FinishReasonLength, false, fantasy.FinishReasonLength},
		{"error stays an error", fantasy.FinishReasonError, false, fantasy.FinishReasonError},
		{"provider-executed call is not ours to run", fantasy.FinishReasonStop, true, fantasy.FinishReasonStop},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := newToolCallFinishModel(&toolTurnModel{reason: tt.reason, providerExecuted: tt.providerExecuted})
			require.Equal(t, tt.want, lastFinish(t, model))
		})
	}
}

// A stop-finished step whose call arguments are cut off must not be promoted
// to a tool-calls step: fantasy would repair and run the truncated input.
func TestToolCallFinishModel_TruncatedArgsStayStopAndRunNothing(t *testing.T) {
	t.Parallel()

	inner := &toolTurnModel{reason: fantasy.FinishReasonStop, input: `{"a":"b`}
	require.Equal(t, fantasy.FinishReasonStop, lastFinish(t, newToolCallFinishModel(inner)))

	var ran atomic.Int32
	inner = &toolTurnModel{reason: fantasy.FinishReasonStop, input: `{"a":"b`}
	_, err := fantasy.NewAgent(newToolCallFinishModel(inner), fantasy.WithTools(newEchoTool(&ran))).
		Stream(t.Context(), fantasy.AgentStreamCall{Prompt: "go"})
	require.NoError(t, err)
	require.Zero(t, ran.Load())
	require.EqualValues(t, 1, inner.calls.Load())
}

func TestToolCallFinishModel_StopWithoutToolCallsEndsTurn(t *testing.T) {
	t.Parallel()
	model := newToolCallFinishModel(&refusingModel{})
	require.Equal(t, fantasy.FinishReasonStop, lastFinish(t, model))
}

func TestToolCallFinishModel_NilModel(t *testing.T) {
	t.Parallel()
	require.Nil(t, newToolCallFinishModel(nil))
}

type echoInput struct{}

func newEchoTool(ran *atomic.Int32) fantasy.AgentTool {
	return fantasy.NewAgentTool("echo", "echo", func(context.Context, echoInput, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		ran.Add(1)
		return fantasy.NewTextResponse("ok"), nil
	})
}

// A step that ends "stop" with a tool call runs the tool and reaches the
// model again instead of ending the turn.
func TestToolCallFinishModel_AgentRunsToolAndContinues(t *testing.T) {
	t.Parallel()

	var ran atomic.Int32
	inner := &toolTurnModel{reason: fantasy.FinishReasonStop}
	result, err := fantasy.NewAgent(newToolCallFinishModel(inner), fantasy.WithTools(newEchoTool(&ran))).
		Stream(t.Context(), fantasy.AgentStreamCall{Prompt: "go"})
	require.NoError(t, err)
	require.EqualValues(t, 1, ran.Load())
	require.EqualValues(t, 2, inner.calls.Load())
	require.Equal(t, "done", result.Response.Content.Text())
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// OpenRouter streams that end a tool turn with finish_reason "stop", as many
// upstream providers do, must still run the tool and continue.
func TestToolCallFinishModel_OpenRouterStopWithToolCall(t *testing.T) {
	t.Parallel()

	const toolTurn = `data: {"id":"1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"echo","arguments":"{}"}}]},"finish_reason":null}]}

data: {"id":"1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`
	const textTurn = `data: {"id":"2","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":null}]}

data: {"id":"2","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		body := textTurn
		if requests.Add(1) == 1 {
			body = toolTurn
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	provider, err := openrouter.New(openrouter.WithAPIKey("k"), openrouter.WithHTTPClient(client))
	require.NoError(t, err)
	lm, err := provider.LanguageModel(t.Context(), "m")
	require.NoError(t, err)

	run := func(model fantasy.LanguageModel) (int32, int32, string) {
		requests.Store(0)
		var ran atomic.Int32
		result, err := fantasy.NewAgent(model, fantasy.WithTools(newEchoTool(&ran))).
			Stream(t.Context(), fantasy.AgentStreamCall{Prompt: "go"})
		require.NoError(t, err)
		return ran.Load(), requests.Load(), result.Response.Content.Text()
	}

	ran, reqs, _ := run(lm)
	require.Zero(t, ran, "fantasy alone drops the tool call of a stop-finished step")
	require.EqualValues(t, 1, reqs)

	ran, reqs, text := run(newToolCallFinishModel(lm))
	require.EqualValues(t, 1, ran)
	require.EqualValues(t, 2, reqs)
	require.Equal(t, "done", text)
}
