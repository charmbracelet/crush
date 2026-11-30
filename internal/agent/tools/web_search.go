package tools

import (
	"context"
	_ "embed"
	"html/template"
	"log/slog"
	"net/http"
	"time"

	"charm.land/fantasy"
)

//go:embed web_search.md.tpl
var webSearchDescriptionTmpl []byte

var webSearchDescriptionTpl = template.Must(
	template.New("webSearchDescription").
		Parse(string(webSearchDescriptionTmpl)),
)

// WebSearcher runs a web search on a backend other than DuckDuckGo. An
// error makes the tool fall back to DuckDuckGo.
type WebSearcher func(ctx context.Context, query string) ([]SearchResult, error)

// NewWebSearchTool creates a web search tool for subagents (no permissions
// needed). It tries searcher first when one is given and falls back to
// DuckDuckGo when that fails.
func NewWebSearchTool(client *http.Client, searcher WebSearcher) fantasy.AgentTool {
	if client == nil {
		client = DefaultHTTPClient(30 * time.Second)
	}

	return fantasy.NewParallelAgentTool(
		WebSearchToolName,
		renderToolDescription(webSearchDescriptionTpl),
		func(ctx context.Context, params WebSearchParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Query == "" {
				return fantasy.NewTextErrorResponse("query is required"), nil
			}

			maxResults := params.MaxResults
			if maxResults <= 0 {
				maxResults = 10
			}
			if maxResults > 20 {
				maxResults = 20
			}

			if searcher != nil {
				results, err := searcher(ctx, params.Query)
				if err == nil {
					return fantasy.NewTextResponse(formatSearchResults(numbered(results, maxResults))), nil
				}
				slog.Debug("Web search backend failed, falling back to DuckDuckGo", "query", params.Query, "err", err)
			}

			maybeDelaySearch()
			results, err := searchDuckDuckGo(ctx, client, params.Query, maxResults)
			slog.Debug("Web search completed", "query", params.Query, "results", len(results), "err", err)
			if err != nil {
				return fantasy.NewTextErrorResponse("Failed to search: " + err.Error()), nil
			}

			return fantasy.NewTextResponse(formatSearchResults(results)), nil
		},
	)
}

// numbered caps results at maxResults and numbers them from one.
func numbered(results []SearchResult, maxResults int) []SearchResult {
	results = results[:min(len(results), maxResults)]
	for i := range results {
		results[i].Position = i + 1
	}
	return results
}
