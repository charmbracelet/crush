//go:build liteprovider

package openaicompat

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func TestGenerateFoldDisjointReasoningUsage(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/chat/completions", r.URL.Path)
		_, _ = io.WriteString(w, `{
			"id":"resp","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,
				"completion_tokens_details":{"reasoning_tokens":8}}
		}`)
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	resp, err := model.Generate(context.Background(), fantasy.Call{Prompt: testPrompt("hi")})
	require.NoError(t, err)

	require.Equal(t, int64(10), resp.Usage.InputTokens)
	require.Equal(t, int64(13), resp.Usage.OutputTokens)
	require.Equal(t, int64(23), resp.Usage.TotalTokens)
	require.Equal(t, int64(8), resp.Usage.ReasoningTokens)
}

func TestStreamIgnoresZeroTotalUsageChunk(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/chat/completions", r.URL.Path)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"resp\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"resp\",\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":3,\"total_tokens\":13}}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"resp\",\"choices\":[],\"usage\":{\"prompt_tokens\":0,\"completion_tokens\":0,\"total_tokens\":0}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)

	stream, err := model.Stream(context.Background(), fantasy.Call{Prompt: testPrompt("hi")})
	require.NoError(t, err)

	var finish *fantasy.StreamPart
	for part := range stream {
		if part.Type == fantasy.StreamPartTypeFinish {
			p := part
			finish = &p
		}
	}
	require.NotNil(t, finish)
	require.Equal(t, int64(10), finish.Usage.InputTokens)
	require.Equal(t, int64(3), finish.Usage.OutputTokens)
	require.Equal(t, int64(13), finish.Usage.TotalTokens)
}
