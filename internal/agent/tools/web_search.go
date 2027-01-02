package tools

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"text/template"
	"time"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/config"
)

//go:embed web_search.md.tpl
var webSearchDescriptionTmpl []byte

var webSearchDescriptionTpl = template.Must(
	template.New("webSearchDescription").
		Parse(string(webSearchDescriptionTmpl)),
)

type webSearchDescriptionData struct {
	Provider    string
	Paid        bool
	GhAvailable bool
}

// NewWebSearchTool creates the web search tool for subagents (no permissions
// needed). It searches with the provider cfg selects, DuckDuckGo unless the
// user picked another, expanding that provider's key and headers through
// resolver on the first search.
func NewWebSearchTool(client *http.Client, cfg config.ToolWebSearch, resolver config.VariableResolver) fantasy.AgentTool {
	if client == nil {
		client = DefaultHTTPClient(30 * time.Second)
	}

	desc := webSearchDescriptionData{Provider: "DuckDuckGo", GhAvailable: ghAvailable}
	search := func(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
		return searchDuckDuckGo(ctx, client, query, maxResults)
	}
	if name, p, ok := cfg.Selected(); ok {
		desc.Provider, desc.Paid = p.Name, p.Paid
		resolve := sync.OnceValues(func() (config.WebSearchProvider, error) {
			resolved, err := p.Resolved(resolver)
			if err != nil {
				slog.Warn("Web search provider is not usable", "provider", name, "error", err)
			}
			return resolved, err
		})
		search = func(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
			resolved, err := resolve()
			if err != nil {
				return nil, err
			}
			return searchProvider(ctx, client, resolved, query, maxResults)
		}
	}

	// A model sometimes repeats a query; answering it from memory keeps a
	// paid provider from billing the same search twice.
	var mu sync.Mutex
	seen := make(map[string]string)

	return fantasy.NewParallelAgentTool(
		WebSearchToolName,
		renderTemplate(webSearchDescriptionTpl, desc),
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

			key := fmt.Sprintf("%d\x00%s", maxResults, params.Query)
			mu.Lock()
			out, ok := seen[key]
			mu.Unlock()
			if ok {
				return fantasy.NewTextResponse(out), nil
			}

			maybeDelaySearch()
			results, err := search(ctx, params.Query, maxResults)
			slog.Debug("Web search completed", "provider", desc.Provider, "query", params.Query, "results", len(results), "err", err)
			if err != nil {
				return fantasy.NewTextErrorResponse("Failed to search: " + err.Error()), nil
			}

			out = formatSearchResults(results)
			mu.Lock()
			seen[key] = out
			mu.Unlock()
			return fantasy.NewTextResponse(out), nil
		},
	)
}
