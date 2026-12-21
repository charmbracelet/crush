package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func TestSearchAnySearchSendsVerticalParameters(t *testing.T) {
	var got anySearchSearchRequest
	var handlerErr error
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			handlerErr = fmt.Errorf("method = %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			handlerErr = fmt.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			handlerErr = err
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"results":[{"title":"Example","url":"https://example.com","snippet":"A result"}]}}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANYSEARCH_API_KEY", "test-key")
	t.Setenv("ANYSEARCH_API_URL", server.URL+"/v1/search")

	results, err := searchAnySearch(context.Background(), server.Client(), WebSearchParams{
		Query:      "Apple stock",
		MaxResults: 5,
		Tag:        "finance.quote",
		Zone:       "intl",
		Language:   "en",
		Params:     map[string]any{"type": "stock"},
	})
	require.NoError(t, err)
	require.NoError(t, handlerErr)
	require.Equal(t, "Apple stock", got.Query)
	require.Equal(t, 5, got.Max)
	require.Equal(t, "finance.quote", got.Tag)
	require.Equal(t, "intl", got.Zone)
	require.Equal(t, "en", got.Language)
	require.Equal(t, map[string]any{"type": "stock"}, got.Params)
	require.Equal(t, []SearchResult{{Title: "Example", Link: "https://example.com", Snippet: "A result", Position: 1}}, results)
}

func TestExtractAnySearchReturnsTitleAndContent(t *testing.T) {
	var got map[string]string
	var handlerErr error
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/extract" {
			handlerErr = fmt.Errorf("path = %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			handlerErr = err
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"title":"Example","content":"Extracted body"}}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANYSEARCH_API_KEY", "test-key")
	t.Setenv("ANYSEARCH_API_URL", server.URL)

	content, err := extractAnySearch(context.Background(), server.Client(), "https://example.com")
	require.NoError(t, err)
	require.NoError(t, handlerErr)
	require.Equal(t, map[string]string{"url": "https://example.com"}, got)
	require.Equal(t, "# Example\n\nExtracted body", content)
}

func TestExtractAnySearchRejectsNonPublicURLBeforeRequest(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANYSEARCH_API_KEY", "test-key")
	t.Setenv("ANYSEARCH_API_URL", server.URL)

	for _, target := range []string{"", "file:///tmp/secret", "ftp://example.com/file", "https://user:pass@example.com/page"} {
		_, err := extractAnySearch(context.Background(), server.Client(), target)
		require.EqualError(t, err, "AnySearch extraction requires an absolute public HTTP(S) URL")
	}
	require.False(t, called)
}

func TestAnySearchDoesNotFollowRedirects(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/search" {
			http.Redirect(w, r, "/other-origin", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"results":[]}}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANYSEARCH_API_KEY", "test-key")
	t.Setenv("ANYSEARCH_API_URL", server.URL)

	_, err := searchAnySearch(context.Background(), server.Client(), WebSearchParams{Query: "test", MaxResults: 1})
	require.EqualError(t, err, "AnySearch request failed with HTTP 307; request_id=unknown")
}

func TestAnySearchErrorIncludesRequestIDWithoutResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Request-ID", "req-123")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"message":"rate limit; secret should not be echoed"}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANYSEARCH_API_KEY", "test-key")
	t.Setenv("ANYSEARCH_API_URL", server.URL)

	_, err := searchAnySearch(context.Background(), server.Client(), WebSearchParams{Query: "test", MaxResults: 1})
	require.EqualError(t, err, "AnySearch request failed with HTTP 429; request_id=req-123")
}


func TestNewWebSearchToolCapsAnySearchMaxResults(t *testing.T) {
	var got anySearchSearchRequest
	var handlerErr error
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			handlerErr = err
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"results":[]}}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANYSEARCH_API_KEY", "test-key")
	t.Setenv("ANYSEARCH_API_URL", server.URL)

	input, err := json.Marshal(WebSearchParams{Query: "test", MaxResults: 20})
	require.NoError(t, err)
	response, err := NewWebSearchTool(server.Client()).Run(context.Background(), fantasy.ToolCall{
		ID:    "web-search-limit",
		Name:  WebSearchToolName,
		Input: string(input),
	})
	require.NoError(t, err)
	require.False(t, response.IsError, response.Content)
	require.NoError(t, handlerErr)
	require.Equal(t, maxAnySearchResults, got.Max)
}
