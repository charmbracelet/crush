package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/env"
)

// presetAt returns the named preset, resolved with a test key and pointed
// at serverURL instead of the real API host, keeping its path and query.
func presetAt(t *testing.T, name, serverURL string) config.WebSearchProvider {
	t.Helper()
	_, p, ok := config.ToolWebSearch{Provider: name}.Selected()
	require.True(t, ok)
	u, err := url.Parse(strings.SplitN(p.URL, "?", 2)[0])
	require.NoError(t, err)
	p.URL = strings.Replace(p.URL, u.Scheme+"://"+u.Host, serverURL, 1)
	p.APIKey = name + "-key"
	resolved, err := p.Resolved(config.IdentityResolver())
	require.NoError(t, err)
	return resolved
}

func TestSearchProviderKagi(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/search", r.URL.Path)
		require.Equal(t, "Bearer kagi-key", r.Header.Get("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, _ := io.ReadAll(r.Body)
		require.JSONEq(t, `{"query":"go \"generics\"","limit":2}`, string(body))
		_, _ = w.Write([]byte(`{"meta":{"ms":12},"data":{"search":[
			{"url":"https://go.dev/doc/tutorial/generics","title":"Tutorial: Getting started with generics","snippet":"Go&#39;s generics"},
			{"url":"https://go.dev/blog/intro-generics","title":"An Introduction To Generics","snippet":"Blog post"},
			{"url":"https://example.com/third","title":"Third","snippet":"Cut by the limit"}
		]}}`))
	}))
	t.Cleanup(srv.Close)

	results, err := searchProvider(t.Context(), srv.Client(), presetAt(t, "kagi", srv.URL), `go "generics"`, 2)
	require.NoError(t, err)
	require.Equal(t, []SearchResult{
		{Title: "Tutorial: Getting started with generics", Link: "https://go.dev/doc/tutorial/generics", Snippet: "Go's generics", Position: 1},
		{Title: "An Introduction To Generics", Link: "https://go.dev/blog/intro-generics", Snippet: "Blog post", Position: 2},
	}, results)
}

func TestSearchProviderBrave(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/res/v1/web/search", r.URL.Path)
		require.Equal(t, "rust & go", r.URL.Query().Get("q"))
		require.Equal(t, "5", r.URL.Query().Get("count"))
		require.Equal(t, "false", r.URL.Query().Get("text_decorations"))
		require.Equal(t, "brave-key", r.Header.Get("X-Subscription-Token"))
		require.Equal(t, "application/json", r.Header.Get("Accept"))
		_, _ = w.Write([]byte(`{"type":"search","web":{"results":[
			{"title":"Rust vs Go","url":"https://example.com/rust-go","description":"A comparison"},
			{"title":"No URL, skipped"}
		]}}`))
	}))
	t.Cleanup(srv.Close)

	results, err := searchProvider(t.Context(), srv.Client(), presetAt(t, "brave", srv.URL), "rust & go", 5)
	require.NoError(t, err)
	require.Equal(t, []SearchResult{{Title: "Rust vs Go", Link: "https://example.com/rust-go", Snippet: "A comparison", Position: 1}}, results)
}

func TestSearchProviderNoWebResults(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"type":"search"}`))
	}))
	t.Cleanup(srv.Close)

	results, err := searchProvider(t.Context(), srv.Client(), presetAt(t, "brave", srv.URL), "nothing", 5)
	require.NoError(t, err)
	require.Empty(t, results)
}

func TestSearchProviderStatusErrors(t *testing.T) {
	t.Parallel()

	for status, want := range map[int]string{
		http.StatusUnauthorized:        "Kagi rejected the API key (HTTP 401). Do not retry",
		http.StatusPaymentRequired:     "Kagi has no search credit left (HTTP 402). Do not retry",
		http.StatusTooManyRequests:     "Kagi is rate-limiting searches or the quota is used up (HTTP 429). Do not retry",
		http.StatusInternalServerError: `Kagi search failed with HTTP 500: {"error": "bad key [redacted]"}`,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("{\"error\":\n \"bad key kagi-key\"}"))
			}))
			t.Cleanup(srv.Close)

			_, err := searchProvider(t.Context(), srv.Client(), presetAt(t, "kagi", srv.URL), "q", 3)
			require.ErrorContains(t, err, want)
			require.NotContains(t, err.Error(), "kagi-key")
		})
	}
}

// TestSearchProviderHidesKeyInAddress covers requests that fail before an
// answer: Go's errors for those quote the whole address.
func TestSearchProviderHidesKeyInAddress(t *testing.T) {
	t.Parallel()

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, tt := range map[string]struct{ url, key string }{
		"cannot connect":     {closed.URL + "/?q={query}&key={api_key}", "secret/key+1"},
		"key not in api_key": {closed.URL + "/?q={query}&key=secret", ""},
		"invalid address":    {"http://exa mple/?q={query}&key={api_key}", "secret"},
		"key in the port":    {"http://localhost:{api_key}/?q={query}", "secret"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := searchProvider(t.Context(), http.DefaultClient, config.WebSearchProvider{Name: "custom", URL: tt.url, APIKey: tt.key, Results: "."}, "q", 3)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret")
		})
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := searchProvider(ctx, http.DefaultClient, config.WebSearchProvider{URL: closed.URL + "?key={api_key}", APIKey: "secret"}, "q", 3)
	require.ErrorIs(t, err, context.Canceled)
}

// TestSearchProviderDoesNotFollowRedirects keeps the API key with the
// provider: Go forwards custom headers like X-Subscription-Token to the
// redirect target.
func TestSearchProviderDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()

	var leaked atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Store(true) }))
	t.Cleanup(elsewhere.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	_, err := searchProvider(t.Context(), srv.Client(), presetAt(t, "brave", srv.URL), "q", 3)
	require.ErrorContains(t, err, "redirects are not followed")
	require.False(t, leaked.Load())
}

func TestSearchProviderCustom(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "llamas", r.URL.Query().Get("q"))
		require.Equal(t, "json", r.URL.Query().Get("format"))
		require.Equal(t, "custom-key", r.URL.Query().Get("key"))
		_, _ = w.Write([]byte(`{"results":[{"title":"Llama","url":"https://example.com/llama","content":"Fluffy"}]}`))
	}))
	t.Cleanup(srv.Close)

	p := config.WebSearchProvider{
		Name:    "searxng",
		URL:     srv.URL + "/search?q={query}&format=json&key={api_key}",
		APIKey:  "custom-key",
		Results: "[.results[] | {title, url, snippet: .content}]",
	}
	results, err := searchProvider(t.Context(), srv.Client(), p, "llamas", 10)
	require.NoError(t, err)
	require.Equal(t, []SearchResult{{Title: "Llama", Link: "https://example.com/llama", Snippet: "Fluffy", Position: 1}}, results)

	p.Results = ".results[0]"
	_, err = searchProvider(t.Context(), srv.Client(), p, "llamas", 10)
	require.ErrorContains(t, err, "results program must produce an array")
}

func runWebSearch(t *testing.T, tool fantasy.AgentTool, query string) fantasy.ToolResponse {
	t.Helper()
	input, err := json.Marshal(WebSearchParams{Query: query, MaxResults: 3})
	require.NoError(t, err)
	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: WebSearchToolName, Input: string(input)})
	require.NoError(t, err)
	return resp
}

func TestWebSearchToolPaidProvider(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"web":{"results":[{"title":"T","url":"https://example.com","description":"D"}]}}`))
	}))
	t.Cleanup(srv.Close)

	cfg := config.ToolWebSearch{
		Provider:  "brave",
		Providers: map[string]config.WebSearchProvider{"brave": {URL: srv.URL + "?q={query}", APIKey: "k"}},
	}
	tool := NewWebSearchTool(srv.Client(), cfg, config.IdentityResolver())
	require.Contains(t, tool.Info().Description, "Search the web via Brave;")
	require.Contains(t, tool.Info().Description, "Each search is billed to the user")

	first := runWebSearch(t, tool, "same query")
	require.False(t, first.IsError, first.Content)
	require.Contains(t, first.Content, "https://example.com")

	// A repeated query is answered without a second billed request.
	second := runWebSearch(t, tool, "same query")
	require.Equal(t, first.Content, second.Content)
	require.Equal(t, int32(1), hits.Load())
}

func TestWebSearchToolMissingKeySendsNothing(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)

	cfg := config.ToolWebSearch{
		Provider:  "kagi",
		Providers: map[string]config.WebSearchProvider{"kagi": {URL: srv.URL, APIKey: "$UNSET_KAGI_KEY"}},
	}
	resolver := config.NewShellVariableResolver(env.NewFromMap(nil))
	tool := NewWebSearchTool(srv.Client(), cfg, resolver)
	resp := runWebSearch(t, tool, "anything")
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "Kagi needs an API key; its api_key is empty")
	require.NotContains(t, resp.Content, "UNSET_KAGI_KEY")
	require.Zero(t, hits.Load())
}

func TestWebSearchToolDefaultDescription(t *testing.T) {
	t.Parallel()

	desc := NewWebSearchTool(nil, config.ToolWebSearch{}, nil).Info().Description
	require.True(t, strings.HasPrefix(desc, "Search the web via DuckDuckGo; returns titles, URLs, and snippets."))
	require.NotContains(t, desc, "billed")
}
