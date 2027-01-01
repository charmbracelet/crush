package tools

import (
	"context"
	_ "embed"
	"log/slog"
	"net/http"
	"text/template"
	"time"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
)

//go:embed web_search.md.tpl
var webSearchDescriptionTmpl []byte

var webSearchDescriptionTpl = template.Must(
	template.New("webSearchDescription").
		Parse(string(webSearchDescriptionTmpl)),
)

// NewWebSearchTool creates a web search tool for subagents (no permissions needed).
func NewWebSearchTool(client *http.Client) fantasyagent.Tool {
	if client == nil {
		client = DefaultHTTPClient(30 * time.Second)
	}

	return NewParallelTool(
		WebSearchToolName,
		renderToolDescription(webSearchDescriptionTpl),
		func(ctx context.Context, params WebSearchParams, call fantasy.ToolCall) (fantasyagent.Result, error) {
			if params.Query == "" {
				return ErrorResult("query is required")
			}

			maxResults := params.MaxResults
			if maxResults <= 0 {
				maxResults = 10
			}
			if maxResults > 20 {
				maxResults = 20
			}

			maybeDelaySearch()
			results, err := searchDuckDuckGo(ctx, client, params.Query, maxResults)
			slog.Debug("Web search completed", "query", params.Query, "results", len(results), "err", err)
			if err != nil {
				return ErrorResult("Failed to search: " + err.Error())
			}

			return TextResult(formatSearchResults(results)), nil
		},
	)
}
