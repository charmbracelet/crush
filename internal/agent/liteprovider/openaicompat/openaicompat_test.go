//go:build liteprovider

package openaicompat

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
)

func gzipReader(r io.Reader) (io.ReadCloser, error) {
	return gzip.NewReader(r)
}

func testPrompt(text string) fantasy.Prompt {
	return fantasy.Prompt{{
		Role:    fantasy.MessageRoleUser,
		Content: []fantasy.MessagePart{fantasy.TextPart{Text: text}},
	}}
}

func TestGenerateExtractsReasoningAndUsage(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/chat/completions", r.URL.Path)
		_, _ = io.WriteString(w, `{
			"id":"resp","choices":[{"index":0,"message":{"role":"assistant","content":"hello","reasoning_content":"thinking"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,
				"prompt_tokens_details":{"cached_tokens":2},
				"completion_tokens_details":{"reasoning_tokens":3}}
		}`)
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	resp, err := model.Generate(context.Background(), fantasy.Call{Prompt: testPrompt("hi")})
	require.NoError(t, err)

	require.Equal(t, "hello", resp.Content.Text())
	require.Len(t, resp.Content, 2)
	reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](resp.Content[0])
	require.True(t, ok)
	require.Equal(t, "thinking", reasoning.Text)
	require.Equal(t, int64(8), resp.Usage.InputTokens)
	require.Equal(t, int64(5), resp.Usage.OutputTokens)
	require.Equal(t, int64(3), resp.Usage.ReasoningTokens)
	require.Equal(t, int64(2), resp.Usage.CacheReadTokens)
	require.Equal(t, fantasy.FinishReasonStop, resp.FinishReason)
}

func TestPrepareCallExtraBodyReachesRequest(t *testing.T) {
	t.Parallel()

	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &body))
		_, _ = io.WriteString(w, `{"id":"resp","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	provider, err := New(
		WithBaseURL(server.URL),
		WithPrepareCallFunc(func(_ fantasy.LanguageModel, params map[string]any, _ fantasy.Call) ([]fantasy.CallWarning, error) {
			params["session_id"] = "session-1"
			return nil, nil
		}),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	_, err = model.Generate(context.Background(), fantasy.Call{Prompt: testPrompt("hi")})
	require.NoError(t, err)
	require.Equal(t, "session-1", body["session_id"])
}

func TestProviderOptionsExtraBody(t *testing.T) {
	t.Parallel()

	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &body))
		_, _ = io.WriteString(w, `{"id":"resp","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	provider, err := New(WithBaseURL(server.URL))
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	call := fantasy.Call{
		Prompt: testPrompt("hi"),
		ProviderOptions: NewProviderOptions(&ProviderOptions{
			ExtraBody: map[string]any{"thinking": map[string]any{"type": "enabled"}},
		}),
	}
	_, err = model.Generate(context.Background(), call)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"type": "enabled"}, body["thinking"])
}

func TestHeaderFuncCopiesMetadata(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Prism-Model-Id", "routed-model")
		_, _ = io.WriteString(w, `{"id":"resp","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	var got string
	provider, err := New(
		WithBaseURL(server.URL),
		WithLanguageModelHeaderFunc(func(header http.Header, metadata *openai.ProviderMetadata) {
			value := header.Get("X-Prism-Model-Id")
			if value == "" {
				return
			}
			metadata.ExtraFields = map[string]json.RawMessage{"x-prism-model-id": json.RawMessage(`"` + value + `"`)}
			got = value
		}),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	_, err = model.Generate(context.Background(), fantasy.Call{Prompt: testPrompt("hi")})
	require.NoError(t, err)
	require.Equal(t, "routed-model", got)
}

func TestGzipRequestCompression(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "gzip", r.Header.Get("Content-Encoding"))
		reader, err := gzipReader(r.Body)
		require.NoError(t, err)
		defer reader.Close()
		raw, err := io.ReadAll(reader)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		require.Equal(t, "test-model", body["model"])
		_, _ = io.WriteString(w, `{"id":"resp","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	provider, err := New(
		WithBaseURL(server.URL),
		WithRequestCompression(EncodingGzip),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "test-model")
	require.NoError(t, err)
	_, err = model.Generate(context.Background(), fantasy.Call{Prompt: testPrompt(strings.Repeat("compress me ", 200))})
	require.NoError(t, err)
}
