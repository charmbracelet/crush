package tools

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

const ddgOneResult = `<html><body><table>
<tr><td><a class="result-link" href="https://ddg.example/hit">DDG Hit</a></td></tr>
<tr><td class="result-snippet">From DuckDuckGo.</td></tr>
</table></body></html>`

func runWebSearch(t *testing.T, searcher WebSearcher, input string) string {
	t.Helper()
	resp, err := NewWebSearchTool(http.DefaultClient, searcher).Run(context.Background(), fantasy.ToolCall{
		ID:    "call",
		Name:  WebSearchToolName,
		Input: input,
	})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	return resp.Content
}

// TestWebSearchUsesSearcher checks a working backend answers instead of
// DuckDuckGo, capped and numbered like DuckDuckGo results.
func TestWebSearchUsesSearcher(t *testing.T) {
	serveSearchStub(t, http.StatusOK, ddgOneResult)
	searcher := func(_ context.Context, query string) ([]SearchResult, error) {
		require.Equal(t, "charm", query)
		return []SearchResult{
			{Title: "One", Link: "https://one.example", Snippet: "first"},
			{Title: "Two", Link: "https://two.example", Snippet: "second"},
			{Title: "Three", Link: "https://three.example", Snippet: "third"},
		}, nil
	}

	out := runWebSearch(t, searcher, `{"query":"charm","max_results":2}`)
	require.Contains(t, out, "Found 2 search results")
	require.Contains(t, out, "1. One")
	require.Contains(t, out, "2. Two")
	require.NotContains(t, out, "Three")
	require.NotContains(t, out, "DDG Hit")
}

// TestWebSearchFallsBackToDuckDuckGo checks a failing backend, such as a
// Hyper deployment without search, still gets the agent results.
func TestWebSearchFallsBackToDuckDuckGo(t *testing.T) {
	serveSearchStub(t, http.StatusOK, ddgOneResult)
	searcher := func(context.Context, string) ([]SearchResult, error) {
		return nil, errors.New("hyper search failed with status 404")
	}

	out := runWebSearch(t, searcher, `{"query":"charm"}`)
	require.Contains(t, out, "DDG Hit")
}
