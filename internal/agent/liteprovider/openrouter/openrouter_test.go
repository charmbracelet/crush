//go:build liteprovider

package openrouter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openaicompat"
)

func TestSessionIDAndUsageMetadata(t *testing.T) {
	t.Parallel()

	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &body))
		_, _ = io.WriteString(w, `{
			"id":"resp","provider":"Anthropic",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.25,
				"prompt_tokens_details":{"cached_tokens":2},
				"completion_tokens_details":{"reasoning_tokens":1},
				"cost_details":{"upstream_inference_cost":0.2}}
		}`)
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL), WithAPIKey("key"))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	call := fantasy.Call{
		Prompt: fantasy.Prompt{{
			Role:    fantasy.MessageRoleUser,
			Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}},
		}},
		ProviderOptions: NewProviderOptions(&ProviderOptions{
			ExtraBody: map[string]any{"session_id": "session-1"},
		}),
	}
	resp, err := model.Generate(context.Background(), call)
	require.NoError(t, err)

	require.Equal(t, "session-1", body["session_id"])
	require.Equal(t, map[string]any{"include": true}, body["usage"])

	metadata, ok := resp.ProviderMetadata[Name].(*ProviderMetadata)
	require.True(t, ok)
	require.Equal(t, "Anthropic", metadata.Provider)
	require.InDelta(t, 0.25, metadata.Usage.Cost, 0.0001)
	require.InDelta(t, 0.2, metadata.Usage.CostDetails.UpstreamInferenceCost, 0.0001)
}

func TestProviderOptionsWrapper(t *testing.T) {
	t.Parallel()

	opts := NewProviderOptions(&ProviderOptions{
		Reasoning: &ReasoningOptions{Effort: ReasoningEffortOption(ReasoningEffortHigh)},
	})
	encoded, err := json.Marshal(opts)
	require.NoError(t, err)

	var wrapped map[string]map[string]any
	require.NoError(t, json.Unmarshal(encoded, &wrapped))
	require.Equal(t, TypeProviderOptions, wrapped[Name]["type"])
}

func generateUsage(t *testing.T, usageJSON string) fantasy.Usage {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{
			"id":"resp",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":`+usageJSON+`
		}`)
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL), WithAPIKey("key"))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)

	resp, err := model.Generate(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{{
			Role:    fantasy.MessageRoleUser,
			Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}},
		}},
	})
	require.NoError(t, err)
	return resp.Usage
}

func TestUsageFuncFoldDisjointReasoning(t *testing.T) {
	t.Parallel()

	usage := generateUsage(t, `{
		"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,
		"prompt_tokens_details":{"cached_tokens":0},
		"completion_tokens_details":{"reasoning_tokens":8}
	}`)

	require.Equal(t, int64(10), usage.InputTokens)
	require.Equal(t, int64(13), usage.OutputTokens)
	require.Equal(t, int64(23), usage.TotalTokens)
	require.Equal(t, int64(8), usage.ReasoningTokens)
	require.Equal(t, int64(0), usage.CacheReadTokens)
}

func TestUsageFuncCachedTokens(t *testing.T) {
	t.Parallel()

	usage := generateUsage(t, `{
		"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,
		"prompt_tokens_details":{"cached_tokens":2},
		"completion_tokens_details":{"reasoning_tokens":0}
	}`)

	require.Equal(t, int64(8), usage.InputTokens)
	require.Equal(t, int64(5), usage.OutputTokens)
	require.Equal(t, int64(15), usage.TotalTokens)
	require.Equal(t, int64(0), usage.ReasoningTokens)
	require.Equal(t, int64(2), usage.CacheReadTokens)
}

func TestStreamUsageFuncZeroTotal(t *testing.T) {
	t.Parallel()

	for name, chunk := range map[string]openaicompat.Chunk{
		"zero total": {Usage: &openaicompat.Usage{
			PromptTokens:     10,
			CompletionTokens: 3,
			TotalTokens:      0,
		}},
		"nil usage": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			usage, metadata := streamUsageFunc(chunk, nil, nil)
			require.Equal(t, fantasy.Usage{}, usage)
			require.Nil(t, metadata)
		})
	}
}
