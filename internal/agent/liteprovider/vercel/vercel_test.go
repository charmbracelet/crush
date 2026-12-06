//go:build liteprovider

package vercel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/anthropic"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/openaicompat"
)

func TestReasoningAndCacheControl(t *testing.T) {
	t.Parallel()

	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &body))
		_, _ = io.WriteString(w, `{"id":"resp","provider":"vertex","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)

	enabled := true
	call := fantasy.Call{
		Prompt: fantasy.Prompt{
			{
				Role:    fantasy.MessageRoleSystem,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "system"}},
				ProviderOptions: anthropic.NewProviderCacheControlOptions(&anthropic.ProviderCacheControlOptions{
					CacheControl: anthropic.CacheControl{Type: "ephemeral"},
				}),
			},
			{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}},
			},
		},
		ProviderOptions: NewProviderOptions(&ProviderOptions{
			Reasoning: &ReasoningOptions{Enabled: &enabled, MaxTokens: int64Ptr(1000)},
		}),
	}
	resp, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	messages, ok := body["messages"].([]any)
	require.True(t, ok)
	require.Len(t, messages, 2)
	system, ok := messages[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, map[string]any{"type": "ephemeral"}, system["cache_control"])

	reasoning, ok := body["reasoning"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, reasoning["enabled"])
	require.InDelta(t, 1000, reasoning["max_tokens"], 0.1)

	metadata, ok := resp.ProviderMetadata[Name].(*ProviderMetadata)
	require.True(t, ok)
	require.Equal(t, "vertex", metadata.Provider)
}

func TestUsageDisjointReasoningFold(t *testing.T) {
	t.Parallel()

	resp := generateWithUsage(t, `{"id":"resp","provider":"openai","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":8}}}`)

	require.Equal(t, int64(10), resp.Usage.InputTokens)
	require.Equal(t, int64(13), resp.Usage.OutputTokens)
	require.Equal(t, int64(23), resp.Usage.TotalTokens)
	require.Equal(t, int64(8), resp.Usage.ReasoningTokens)
}

func TestUsageVertexFoldsReasoning(t *testing.T) {
	t.Parallel()

	resp := generateWithUsage(t, `{"id":"resp","provider":"vertex","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":2}}}`)

	require.Equal(t, int64(10), resp.Usage.InputTokens)
	require.Equal(t, int64(7), resp.Usage.OutputTokens)
	require.Equal(t, int64(17), resp.Usage.TotalTokens)
	require.Equal(t, int64(2), resp.Usage.ReasoningTokens)
}

func TestStreamUsageZeroTotalIgnoredMetadata(t *testing.T) {
	t.Parallel()

	metadata := fantasy.ProviderMetadata{
		Name: &ProviderMetadata{Provider: "vertex"},
	}
	chunk := openaicompat.Chunk{
		Usage: &openaicompat.Usage{
			PromptTokens:     10,
			CompletionTokens: 5,
			TotalTokens:      0,
		},
	}

	usage, got := streamUsageFunc(chunk, nil, metadata)
	require.Equal(t, fantasy.Usage{}, usage)
	require.Nil(t, got)
}

func generateWithUsage(t *testing.T, response string) *fantasy.Response {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)

	provider, err := New(WithBaseURL(server.URL))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	resp, err := model.Generate(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{
			{
				Role:    fantasy.MessageRoleUser,
				Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}},
			},
		},
	})
	require.NoError(t, err)
	return resp
}

func int64Ptr(v int64) *int64 { return &v }
