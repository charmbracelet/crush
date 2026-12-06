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

func responsesCall() fantasy.Call {
	return fantasy.Call{Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")}}
}

func responsesMetadata(t *testing.T, metadata fantasy.ProviderMetadata) *ResponsesProviderMetadata {
	t.Helper()
	require.Contains(t, metadata, Name)
	value, ok := metadata[Name].(*ResponsesProviderMetadata)
	require.True(t, ok, "expected *ResponsesProviderMetadata, got %T", metadata[Name])
	return value
}

func reasoningMetadata(t *testing.T, metadata fantasy.ProviderMetadata) *ResponsesReasoningMetadata {
	t.Helper()
	require.Contains(t, metadata, Name)
	value, ok := metadata[Name].(*ResponsesReasoningMetadata)
	require.True(t, ok, "expected *ResponsesReasoningMetadata, got %T", metadata[Name])
	return value
}

func TestResponsesStreamNormal(t *testing.T) {
	t.Parallel()

	model := newResponsesTestModel(t, "gpt-4o", sseHandler(responsesNormalSSE))
	parts := collectStream(t, model, responsesCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "msg_1", parts[0].ID)
	assert.Equal(t, "Hello", parts[1].Delta)
	assert.Equal(t, " world", parts[2].Delta)

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.FinishReasonStop, finish.FinishReason)
	assert.Equal(t, int64(10), finish.Usage.InputTokens)
	assert.Equal(t, int64(4), finish.Usage.OutputTokens)
	assert.Equal(t, int64(16), finish.Usage.TotalTokens)
	assert.Equal(t, int64(2), finish.Usage.CacheReadTokens)
	assert.Equal(t, "resp_1", responsesMetadata(t, finish.ProviderMetadata).ResponseID)
}

func TestResponsesStreamReasoningEncrypted(t *testing.T) {
	t.Parallel()

	model := newResponsesTestModel(t, "gpt-5", sseHandler(responsesReasoningSSE))
	parts := collectStream(t, model, responsesCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeReasoningStart,
		fantasy.StreamPartTypeReasoningDelta,
		fantasy.StreamPartTypeReasoningDelta,
		fantasy.StreamPartTypeReasoningEnd,
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	start := reasoningMetadata(t, parts[0].ProviderMetadata)
	require.NotNil(t, start.EncryptedContent)
	assert.Equal(t, "enc-abc", *start.EncryptedContent)
	assert.Equal(t, "rs_1", start.ItemID)

	assert.Equal(t, "\n", parts[1].Delta)
	assert.Equal(t, "Think", parts[2].Delta)

	end := reasoningMetadata(t, parts[3].ProviderMetadata)
	require.NotNil(t, end.EncryptedContent)
	assert.Equal(t, "enc-abc", *end.EncryptedContent)
	assert.Equal(t, []string{"Think"}, end.Summary)

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.FinishReasonStop, finish.FinishReason)
	assert.Equal(t, int64(15), finish.Usage.InputTokens)
	assert.Equal(t, int64(6), finish.Usage.OutputTokens)
	assert.Equal(t, int64(26), finish.Usage.TotalTokens)
	assert.Equal(t, int64(2), finish.Usage.ReasoningTokens)
	assert.Equal(t, int64(5), finish.Usage.CacheReadTokens)
}

func TestResponsesStreamTool(t *testing.T) {
	t.Parallel()

	model := newResponsesTestModel(t, "gpt-4o", sseHandler(responsesToolSSE))
	parts := collectStream(t, model, responsesCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeToolInputStart,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputEnd,
		fantasy.StreamPartTypeToolCall,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "call_9", parts[0].ID)
	assert.Equal(t, "get_weather", parts[0].ToolCallName)
	assert.Equal(t, `{"city":`, parts[1].Delta)
	assert.Equal(t, `"Paris"}`, parts[2].Delta)

	toolCall := parts[4]
	assert.Equal(t, "call_9", toolCall.ID)
	assert.Equal(t, "get_weather", toolCall.ToolCallName)
	assert.JSONEq(t, `{"city":"Paris"}`, toolCall.ToolCallInput)

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.FinishReasonToolCalls, finish.FinishReason)
	assert.Equal(t, int64(9), finish.Usage.InputTokens)
	assert.Equal(t, int64(5), finish.Usage.OutputTokens)
	assert.Equal(t, int64(14), finish.Usage.TotalTokens)
}

func TestResponsesStreamTruncatedTool(t *testing.T) {
	t.Parallel()

	model := newResponsesTestModel(t, "gpt-4o", sseHandler(responsesTruncatedToolSSE))
	parts := collectStream(t, model, responsesCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeToolInputStart,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputEnd,
		fantasy.StreamPartTypeToolCall,
		fantasy.StreamPartTypeWarnings,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assertWarning(t, &parts[4])
	assert.Equal(t, fantasy.FinishReasonLength, parts[5].FinishReason)
}

func TestResponsesStreamErrorMidStream(t *testing.T) {
	t.Parallel()

	model := newResponsesTestModel(t, "gpt-4o", sseHandler(responsesErrorSSE))
	parts := collectStream(t, model, responsesCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeError,
	}, partTypes(parts))

	var providerErr *fantasy.Error
	require.ErrorAs(t, parts[2].Error, &providerErr)
	assert.Equal(t, "response error", providerErr.Title)
	assert.Equal(t, "boom (code: server_error)", providerErr.Message)
}

func TestResponsesStreamNoTerminalEvent(t *testing.T) {
	t.Parallel()

	model := newResponsesTestModel(t, "gpt-4o", sseHandler(responsesNoTerminalSSE))
	parts := collectStream(t, model, responsesCall())

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeError,
	}, partTypes(parts))

	var providerErr *fantasy.ProviderError
	require.ErrorAs(t, parts[1].Error, &providerErr)
	assert.True(t, providerErr.IsRetryable())
}

func TestResponsesGenerateParsesResponse(t *testing.T) {
	t.Parallel()

	body := `{
		"id": "resp_gen",
		"status": "completed",
		"output": [
			{
				"type": "reasoning",
				"id": "rs_1",
				"encrypted_content": "enc-1",
				"summary": [{"type": "summary_text", "text": "Think"}]
			},
			{
				"type": "message",
				"id": "msg_1",
				"role": "assistant",
				"content": [{"type": "output_text", "text": "Answer"}]
			},
			{
				"type": "function_call",
				"id": "fc_1",
				"call_id": "call_1",
				"name": "get_weather",
				"arguments": "{\"city\":\"Paris\"}"
			}
		],
		"usage": {
			"input_tokens": 20,
			"output_tokens": 8,
			"total_tokens": 28,
			"input_tokens_details": {"cached_tokens": 3},
			"output_tokens_details": {"reasoning_tokens": 2}
		}
	}`
	model := newResponsesTestModel(t, "gpt-4o", jsonHandler(body))

	response, err := model.Generate(context.Background(), responsesCall())
	require.NoError(t, err)

	require.Len(t, response.Content, 3)

	reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](response.Content[0])
	require.True(t, ok)
	assert.Equal(t, "Think", reasoning.Text)
	reasoningMeta := reasoningMetadata(t, reasoning.ProviderMetadata)
	require.NotNil(t, reasoningMeta.EncryptedContent)
	assert.Equal(t, "enc-1", *reasoningMeta.EncryptedContent)
	assert.Equal(t, []string{"Think"}, reasoningMeta.Summary)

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
	assert.Equal(t, "resp_gen", responsesMetadata(t, response.ProviderMetadata).ResponseID)
}

func TestResponsesRequestBuild(t *testing.T) {
	t.Parallel()

	captured := make(chan map[string]any, 1)
	handler := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		captured <- body
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_req","status":"completed","output":[{"type":"message","id":"m","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{}}`))
	}
	model := newResponsesTestModel(t, "gpt-5", handler, WithExtraBody(map[string]any{"custom_field": "custom"}))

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
		ProviderOptions: NewResponsesProviderOptions(&ResponsesProviderOptions{
			Include:          []IncludeType{IncludeReasoningEncryptedContent},
			ReasoningEffort:  ReasoningEffortOption(ReasoningEffortMedium),
			ReasoningSummary: ptr("auto"),
			StrictJSONSchema: ptr(true),
		}),
	}

	_, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	body := <-captured
	assert.Equal(t, "gpt-5", body["model"])
	assert.Equal(t, "custom", body["custom_field"])
	assert.Equal(t, false, body["store"])

	include := asSlice(t, body["include"])
	assert.Equal(t, []any{"reasoning.encrypted_content"}, include)

	reasoning := asMap(t, body["reasoning"])
	assert.Equal(t, "medium", reasoning["effort"])
	assert.Equal(t, "auto", reasoning["summary"])

	input := asSlice(t, body["input"])
	require.NotEmpty(t, input)
	system := asMap(t, input[0])
	assert.Equal(t, "developer", system["role"])
	assert.Equal(t, "be nice", system["content"])

	tools := asSlice(t, body["tools"])
	require.Len(t, tools, 1)
	tool := asMap(t, tools[0])
	assert.Equal(t, "function", tool["type"])
	assert.Equal(t, "fn", tool["name"])
	assert.Equal(t, true, tool["strict"])
	assert.Equal(t, "auto", body["tool_choice"])
}

func TestResponsesRequestSystemMode(t *testing.T) {
	t.Parallel()

	captured := make(chan map[string]any, 1)
	handler := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		captured <- body
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_req","status":"completed","output":[],"usage":{}}`))
	}
	model := newResponsesTestModel(t, "gpt-4o", handler)

	call := fantasy.Call{Prompt: fantasy.Prompt{
		fantasy.NewSystemMessage("be nice"),
		fantasy.NewUserMessage("hello"),
	}}
	_, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	body := <-captured
	assert.Equal(t, false, body["store"])
	input := asSlice(t, body["input"])
	require.NotEmpty(t, input)
	system := asMap(t, input[0])
	assert.Equal(t, "system", system["role"])
	assert.Equal(t, "be nice", system["content"])
}

func TestResponsesRequestStoreTrue(t *testing.T) {
	t.Parallel()

	captured := make(chan map[string]any, 1)
	handler := func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		captured <- body
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_req","status":"completed","output":[],"usage":{}}`))
	}
	model := newResponsesTestModel(t, "gpt-4o", handler)

	call := fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")},
		ProviderOptions: NewResponsesProviderOptions(&ResponsesProviderOptions{
			Store: ptr(true),
		}),
	}
	_, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	body := <-captured
	assert.Equal(t, true, body["store"])
}
