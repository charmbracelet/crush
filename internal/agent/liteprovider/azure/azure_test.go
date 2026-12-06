//go:build liteprovider

package azure

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func TestParseAzureURL(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"https://my-resource.openai.azure.com":                     "https://my-resource.openai.azure.com/openai/v1",
		"https://my-resource.openai.azure.com/":                    "https://my-resource.openai.azure.com/openai/v1",
		"https://my-resource.cognitiveservices.azure.com/":         "https://my-resource.openai.azure.com/openai/v1",
		"https://my-resource.services.ai.azure.com/api/projects/p": "https://my-resource.openai.azure.com/openai/v1",
		"my-resource.openai.azure.com":                             "https://my-resource.openai.azure.com/openai/v1",
		"https://example.com/v1":                                   "https://example.com/v1",
		"example.com/v1":                                           "https://example.com/v1",
	}
	for input, expected := range cases {
		require.Equal(t, expected, parseAzureURL(input), input)
	}
}

func TestRequestHeadersAndAPIVersion(t *testing.T) {
	t.Parallel()

	var (
		gotHeaders http.Header
		gotQuery   string
		gotPath    string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		gotQuery = r.URL.RawQuery
		gotPath = r.URL.Path
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		_, _ = io.WriteString(w, `{"id":"resp","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	provider, err := New(
		WithBaseURL(server.URL),
		WithAPIKey("secret"),
		WithAPIVersion("2024-10-21"),
	)
	require.NoError(t, err)
	model, err := provider.LanguageModel(context.Background(), "gpt-4o")
	require.NoError(t, err)
	_, err = model.Generate(context.Background(), fantasy.Call{
		Prompt: fantasy.Prompt{{
			Role:    fantasy.MessageRoleUser,
			Content: []fantasy.MessagePart{fantasy.TextPart{Text: "hi"}},
		}},
	})
	require.NoError(t, err)

	require.Equal(t, "/chat/completions", gotPath)
	require.Equal(t, "secret", gotHeaders.Get("Api-Key"))
	require.Empty(t, gotHeaders.Get("Authorization"))
	require.Contains(t, gotQuery, "api-version=2024-10-21")
}

func TestResponsesHeuristic(t *testing.T) {
	t.Parallel()
	require.True(t, IsResponsesModel("gpt-5"))
	require.False(t, IsResponsesModel("claude-3-opus"))
}
