//go:build liteprovider

package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func chatCall() fantasy.Call {
	return fantasy.Call{Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")}}
}

func TestChatStreamNormal(t *testing.T) {
	t.Parallel()

	model := newChatTestModel(t, sseHandler(chatNormalSSE))
	parts := collectStream(t, model, chatCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "Hello", parts[1].Delta)
	assert.Equal(t, " world", parts[2].Delta)

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.FinishReasonStop, finish.FinishReason)
	assert.Equal(t, int64(10), finish.Usage.InputTokens)
	assert.Equal(t, int64(3), finish.Usage.OutputTokens)
	assert.Equal(t, int64(13), finish.Usage.TotalTokens)
}

func TestChatStreamReasoning(t *testing.T) {
	t.Parallel()

	model := newChatTestModel(t, sseHandler(chatReasoningSSE))
	parts := collectStream(t, model, chatCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeReasoningStart,
		fantasy.StreamPartTypeReasoningDelta,
		fantasy.StreamPartTypeReasoningEnd,
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "Let me think", parts[1].Delta)
	assert.Equal(t, "Answer", parts[4].Delta)
	assert.Equal(t, fantasy.FinishReasonStop, parts[len(parts)-1].FinishReason)
}

func TestChatStreamToolMissingFinish(t *testing.T) {
	t.Parallel()

	model := newChatTestModel(t, sseHandler(chatToolMissingFinishSSE))
	parts := collectStream(t, model, chatCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeToolInputStart,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputEnd,
		fantasy.StreamPartTypeToolCall,
		fantasy.StreamPartTypeWarnings,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "call_1", parts[0].ID)
	assert.Equal(t, "get_weather", parts[0].ToolCallName)
	assert.Equal(t, `{"city":`, parts[1].Delta)
	assert.Equal(t, `"Paris"}`, parts[2].Delta)

	toolCall := parts[4]
	assert.Equal(t, "call_1", toolCall.ID)
	assert.Equal(t, "get_weather", toolCall.ToolCallName)
	assert.JSONEq(t, `{"city":"Paris"}`, toolCall.ToolCallInput)

	assertWarning(t, &parts[5])
	assert.Equal(t, fantasy.FinishReasonToolCalls, parts[6].FinishReason)
}

func TestChatStreamTruncatedTool(t *testing.T) {
	t.Parallel()

	model := newChatTestModel(t, sseHandler(chatTruncatedToolSSE))
	parts := collectStream(t, model, chatCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeToolInputStart,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputEnd,
		fantasy.StreamPartTypeWarnings,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Nil(t, findPart(parts, fantasy.StreamPartTypeToolCall), "truncated tool calls must not be dispatched")
	warning := parts[3]
	assertWarning(t, &warning)
	assert.Equal(t, "length", warning.Warnings[0].RawFinishReason)
	assert.Equal(t, fantasy.FinishReasonLength, parts[4].FinishReason)
}

func TestChatStreamErrorMidStream(t *testing.T) {
	t.Parallel()

	model := newChatTestModel(t, sseHandler(chatErrorSSE))
	parts := collectStream(t, model, chatCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeError,
	}, partTypes(parts))

	var providerErr *fantasy.ProviderError
	require.ErrorAs(t, parts[2].Error, &providerErr)
	assert.Equal(t, "server_error", providerErr.ErrorType)
	assert.Equal(t, "boom", providerErr.Message)
	assert.True(t, providerErr.TransientError)
}

func TestChatStreamCachedUsage(t *testing.T) {
	t.Parallel()

	model := newChatTestModel(t, sseHandler(chatCachedUsageSSE))
	parts := collectStream(t, model, chatCall())

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.StreamPartTypeFinish, finish.Type)
	assert.Equal(t, int64(60), finish.Usage.InputTokens)
	assert.Equal(t, int64(10), finish.Usage.OutputTokens)
	assert.Equal(t, int64(110), finish.Usage.TotalTokens)
	assert.Equal(t, int64(4), finish.Usage.ReasoningTokens)
	assert.Equal(t, int64(40), finish.Usage.CacheReadTokens)
}

func TestChatStreamZeroUsageResets(t *testing.T) {
	t.Parallel()

	model := newChatTestModel(t, sseHandler(chatZeroUsageAfterRealSSE))
	parts := collectStream(t, model, chatCall())

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.StreamPartTypeFinish, finish.Type)
	// The SDK's usage func runs on every chunk, so a trailing zero-usage
	// chunk resets the totals. Match it for cross-build parity.
	assert.Zero(t, finish.Usage)
}

func TestChatGenerateParsesResponse(t *testing.T) {
	t.Parallel()

	body := `{
		"id": "cmpl-gen",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "Answer",
				"reasoning_content": "Think",
				"tool_calls": [{
					"id": "call_1",
					"type": "function",
					"function": {"name": "get_weather", "arguments": "{\"city\":\"Paris\"}"}
				}]
			},
			"finish_reason": "tool_calls"
		}],
		"usage": {
			"prompt_tokens": 20,
			"completion_tokens": 8,
			"total_tokens": 28,
			"prompt_tokens_details": {"cached_tokens": 3},
			"completion_tokens_details": {"reasoning_tokens": 2}
		}
	}`
	model := newChatTestModel(t, jsonHandler(body))

	response, err := model.Generate(context.Background(), chatCall())
	require.NoError(t, err)

	require.Len(t, response.Content, 3)
	reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](response.Content[0])
	require.True(t, ok)
	assert.Equal(t, "Think", reasoning.Text)

	text, ok := fantasy.AsContentType[fantasy.TextContent](response.Content[1])
	require.True(t, ok)
	assert.Equal(t, "Answer", text.Text)

	toolCall, ok := fantasy.AsContentType[fantasy.ToolCallContent](response.Content[2])
	require.True(t, ok)
	assert.Equal(t, "call_1", toolCall.ToolCallID)
	assert.Equal(t, "get_weather", toolCall.ToolName)
	assert.JSONEq(t, `{"city":"Paris"}`, toolCall.Input)

	assert.Equal(t, fantasy.FinishReasonToolCalls, response.FinishReason)
	assert.Equal(t, int64(17), response.Usage.InputTokens)
	assert.Equal(t, int64(8), response.Usage.OutputTokens)
	assert.Equal(t, int64(28), response.Usage.TotalTokens)
	assert.Equal(t, int64(2), response.Usage.ReasoningTokens)
	assert.Equal(t, int64(3), response.Usage.CacheReadTokens)
}

func TestChatGenerateRequestBuild(t *testing.T) {
	t.Parallel()

	captured := make(chan map[string]any, 1)
	handler := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		captured <- body
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{}}`))
	}
	model := newChatTestModel(t, handler, WithExtraBody(map[string]any{"custom_field": "custom"}))

	call := fantasy.Call{
		Prompt: fantasy.Prompt{
			fantasy.NewSystemMessage("be nice"),
			fantasy.NewUserMessage("hello"),
		},
		Tools: []fantasy.Tool{
			fantasy.FunctionTool{
				Name:        "fn",
				Description: "does things",
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"a": map[string]any{"type": "number"}},
				},
			},
		},
		ToolChoice: ptr(fantasy.ToolChoiceAuto),
	}

	_, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	body := <-captured
	assert.Equal(t, "test-chat", body["model"])
	assert.Equal(t, "custom", body["custom_field"])
	assert.Nil(t, body["stream"])
	assert.Equal(t, "auto", body["tool_choice"])

	tools := asSlice(t, body["tools"])
	require.Len(t, tools, 1)
	tool := asMap(t, tools[0])
	assert.Equal(t, "function", tool["type"])
	function := asMap(t, tool["function"])
	assert.Equal(t, "fn", function["name"])
	assert.Equal(t, "does things", function["description"])

	messages := asSlice(t, body["messages"])
	require.Len(t, messages, 2)
	system := asMap(t, messages[0])
	assert.Equal(t, "system", system["role"])
	assert.Equal(t, "be nice", system["content"])
	user := asMap(t, messages[1])
	assert.Equal(t, "user", user["role"])
	assert.Equal(t, "hello", user["content"])
}

func TestChatStreamRequestBuild(t *testing.T) {
	t.Parallel()

	captured := make(chan map[string]any, 1)
	handler := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		captured <- body
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}
	model := newChatTestModel(t, handler)

	collectStream(t, model, chatCall())

	body := <-captured
	assert.Equal(t, true, body["stream"])
	streamOptions := asMap(t, body["stream_options"])
	assert.Equal(t, true, streamOptions["include_usage"])
}

func TestChatRequestImageParts(t *testing.T) {
	t.Parallel()

	captured := make(chan map[string]any, 1)
	handler := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		captured <- body
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{}}`))
	}
	model := newChatTestModel(t, handler)

	call := fantasy.Call{Prompt: fantasy.Prompt{
		fantasy.NewUserMessage("look", fantasy.FilePart{
			MediaType: "image/png",
			Data:      []byte("abc"),
		}),
	}}
	_, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	body := <-captured
	messages := asSlice(t, body["messages"])
	require.Len(t, messages, 1)
	content := asSlice(t, asMap(t, messages[0])["content"])
	require.Len(t, content, 2)
	assert.Equal(t, "text", asMap(t, content[0])["type"])
	assert.Equal(t, "look", asMap(t, content[0])["text"])
	image := asMap(t, content[1])
	assert.Equal(t, "image_url", image["type"])
	imageURL := asMap(t, image["image_url"])
	assert.Equal(t, "data:image/png;base64,YWJj", imageURL["url"])
}
