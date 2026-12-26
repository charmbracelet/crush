package tools

import (
	"context"
	_ "embed"
	"log/slog"
	"net/http"
	"text/template"
	"time"

	"charm.land/fantasy"
)

//go:embed web_search.md.tpl
var webSearchDescriptionTmpl []byte

var webSearchDescriptionTpl = template.Must(
	template.New("webSearchDescription").
		Parse(string(webSearchDescriptionTmpl)),
)

// NewWebSearchTool creates a web search tool for subagents (no permissions needed).
func NewWebSearchTool(client *http.Client) fantasy.AgentTool {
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

			useAnySearch := anySearchAPIKey() != ""
			if useAnySearch && maxResults > maxAnySearchResults {
				// AnySearch documents a hard max_results limit of 10. Keep
				// Crush's existing 20-result contract for the anonymous
				// DuckDuckGo fallback, but never send an invalid request to
				// AnySearch.
				maxResults = maxAnySearchResults
			}
			params.MaxResults = maxResults
			var results []SearchResult
			var err error
			if useAnySearch {
				results, err = searchAnySearch(ctx, client, params)
			} else {
				maybeDelaySearch()
				results, err = searchDuckDuckGo(ctx, client, params.Query, maxResults)
			}
			slog.Debug("Web search completed", "query", params.Query, "results", len(results), "err", err)
			if err != nil {
				return fantasy.NewTextErrorResponse("Failed to search: " + err.Error()), nil
			}

			return fantasy.NewTextResponse(formatSearchResults(results)), nil
		},
	)
}
