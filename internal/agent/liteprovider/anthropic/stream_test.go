//go:build liteprovider

package anthropic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestLanguageModel(t *testing.T, handler http.HandlerFunc) fantasy.LanguageModel {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	provider, err := New(WithAPIKey("test-key"), WithBaseURL(server.URL))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "claude-test")
	require.NoError(t, err)
	return model
}

func sseHandler(t *testing.T, fixture string) http.HandlerFunc {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	require.NoError(t, err)

	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/v1/messages", r.URL.Path)
		assert.Equal(t, "test-key", r.Header.Get("x-api-key"))
		assert.Equal(t, anthropicVersion, r.Header.Get("anthropic-version"))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

func collectStream(t *testing.T, model fantasy.LanguageModel) []fantasy.StreamPart {
	t.Helper()

	stream, err := model.Stream(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("hi")},
	})
	require.NoError(t, err)

	var parts []fantasy.StreamPart
	for part := range stream {
		parts = append(parts, part)
	}
	return parts
}

func partTypes(parts []fantasy.StreamPart) []fantasy.StreamPartType {
	types := make([]fantasy.StreamPartType, len(parts))
	for i, part := range parts {
		types[i] = part.Type
	}
	return types
}

func TestStreamNormal(t *testing.T) {
	t.Parallel()

	parts := collectStream(t, newTestLanguageModel(t, sseHandler(t, "normal.sse")))

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "Hello", parts[2].Delta)
	assert.Equal(t, " world", parts[3].Delta)
	finish := parts[len(parts)-1]
	assert.Equal(t, "msg_normal", finish.ID)
	assert.Equal(t, fantasy.FinishReasonStop, finish.FinishReason)
	assert.Equal(t, int64(10), finish.Usage.InputTokens)
	assert.Equal(t, int64(5), finish.Usage.OutputTokens)
	assert.Equal(t, int64(15), finish.Usage.TotalTokens)
}

func TestStreamToolUse(t *testing.T) {
	t.Parallel()

	parts := collectStream(t, newTestLanguageModel(t, sseHandler(t, "tool_use.sse")))

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeToolInputStart,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputDelta,
		fantasy.StreamPartTypeToolInputEnd,
		fantasy.StreamPartTypeToolCall,
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "toolu_1", parts[1].ID)
	assert.Equal(t, "get_weather", parts[1].ToolCallName)
	assert.Equal(t, `{"city":`, parts[2].ToolCallInput)
	assert.Equal(t, `"Paris"}`, parts[3].ToolCallInput)

	toolCall := parts[5]
	assert.Equal(t, "toolu_1", toolCall.ID)
	assert.Equal(t, "get_weather", toolCall.ToolCallName)
	assert.JSONEq(t, `{"city":"Paris"}`, toolCall.ToolCallInput)

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.FinishReasonToolCalls, finish.FinishReason)
	assert.Equal(t, int64(12), finish.Usage.InputTokens)
	assert.Equal(t, int64(8), finish.Usage.OutputTokens)
}

func TestStreamThinkingSignature(t *testing.T) {
	t.Parallel()

	parts := collectStream(t, newTestLanguageModel(t, sseHandler(t, "thinking_signature.sse")))

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeReasoningStart,
		fantasy.StreamPartTypeReasoningDelta,
		fantasy.StreamPartTypeReasoningDelta,
		fantasy.StreamPartTypeReasoningEnd,
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	assert.Equal(t, "Let me think", parts[2].Delta)
	signatureDelta := parts[3]
	require.Contains(t, signatureDelta.ProviderMetadata, Name)
	assert.Equal(t, "sig-abc", signatureDelta.ProviderMetadata[Name].(*ReasoningOptionMetadata).Signature)

	reasoningEnd := parts[4]
	require.Contains(t, reasoningEnd.ProviderMetadata, Name)
	assert.Equal(t, "sig-abc", reasoningEnd.ProviderMetadata[Name].(*ReasoningOptionMetadata).Signature)

	// Reasoning deltas must precede all content deltas.
	assert.Equal(t, fantasy.StreamPartTypeReasoningDelta, parts[2].Type)
	assert.Equal(t, fantasy.StreamPartTypeTextDelta, parts[6].Type)

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.FinishReasonStop, finish.FinishReason)
	assert.Equal(t, int64(20), finish.Usage.InputTokens)
	assert.Equal(t, int64(9), finish.Usage.OutputTokens)
}

func TestStreamRedactedThinking(t *testing.T) {
	t.Parallel()

	parts := collectStream(t, newTestLanguageModel(t, sseHandler(t, "redacted.sse")))

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeReasoningStart,
		fantasy.StreamPartTypeReasoningEnd,
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeTextEnd,
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeFinish,
	}, partTypes(parts))

	for _, index := range []int{1, 2} {
		require.Contains(t, parts[index].ProviderMetadata, Name)
		metadata, ok := parts[index].ProviderMetadata[Name].(*ReasoningOptionMetadata)
		require.True(t, ok)
		assert.Equal(t, "redacted-blob", metadata.RedactedData)
	}

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.FinishReasonStop, finish.FinishReason)
}

func TestStreamCacheUsage(t *testing.T) {
	t.Parallel()

	parts := collectStream(t, newTestLanguageModel(t, sseHandler(t, "cache_usage.sse")))

	finish := parts[len(parts)-1]
	assert.Equal(t, fantasy.StreamPartTypeFinish, finish.Type)
	assert.Equal(t, int64(100), finish.Usage.InputTokens)
	assert.Equal(t, int64(7), finish.Usage.OutputTokens)
	assert.Equal(t, int64(40), finish.Usage.CacheCreationTokens)
	assert.Equal(t, int64(60), finish.Usage.CacheReadTokens)
	assert.Equal(t, int64(207), finish.Usage.TotalTokens)
}

func TestStreamErrorMidStream(t *testing.T) {
	t.Parallel()

	parts := collectStream(t, newTestLanguageModel(t, sseHandler(t, "error_midstream.sse")))

	assert.Equal(t, []fantasy.StreamPartType{
		fantasy.StreamPartTypeKeepalive,
		fantasy.StreamPartTypeTextStart,
		fantasy.StreamPartTypeTextDelta,
		fantasy.StreamPartTypeError,
	}, partTypes(parts))

	var providerErr *fantasy.ProviderError
	require.ErrorAs(t, parts[3].Error, &providerErr)
	assert.Equal(t, "overloaded_error", providerErr.ErrorType)
	assert.Equal(t, "Overloaded", providerErr.Message)
	assert.True(t, providerErr.IsRetryable())
	assert.False(t, errors.Is(parts[3].Error, context.Canceled))
}
