package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/stretchr/testify/require"
)

// shellResolver expands values through the real embedded shell with vars as
// the whole environment, as Crush does at search time.
func shellResolver(vars map[string]string) config.VariableResolver {
	return config.NewShellVariableResolver(env.NewFromMap(vars))
}

func TestWebSearchSelectedDefaultsToDuckDuckGo(t *testing.T) {
	t.Parallel()

	for _, provider := range []string{"", config.WebSearchDuckDuckGo} {
		name, _, ok := config.ToolWebSearch{Provider: provider}.Selected()
		require.False(t, ok)
		require.Equal(t, config.WebSearchDuckDuckGo, name)
	}
}

func TestWebSearchSelectedMergesOverPreset(t *testing.T) {
	t.Parallel()

	ws := config.ToolWebSearch{
		Provider: "kagi",
		Providers: map[string]config.WebSearchProvider{
			"kagi": {APIKey: "$MY_KAGI", Headers: map[string]string{"X-Extra": "1"}},
		},
	}
	name, p, ok := ws.Selected()
	require.True(t, ok)
	require.Equal(t, "kagi", name)
	require.Equal(t, "Kagi", p.Name)
	require.True(t, p.Paid)
	require.Equal(t, "$MY_KAGI", p.APIKey)
	require.Equal(t, "https://kagi.com/api/v1/search", p.URL)
	require.Equal(t, map[string]string{"Authorization": "Bearer {api_key}", "X-Extra": "1"}, p.Headers)

	// The preset itself is left untouched for the next caller.
	_, fresh, _ := config.ToolWebSearch{Provider: "kagi"}.Selected()
	require.Equal(t, map[string]string{"Authorization": "Bearer {api_key}"}, fresh.Headers)
	require.Equal(t, "$KAGI_API_KEY", fresh.APIKey)
}

func TestWebSearchPaidPresetStaysPaid(t *testing.T) {
	t.Parallel()

	ws := config.ToolWebSearch{Provider: "brave", Providers: map[string]config.WebSearchProvider{"brave": {Paid: false}}}
	_, p, _ := ws.Selected()
	require.True(t, p.Paid)
}

func TestWebSearchCustomProviderUsesItsKey(t *testing.T) {
	t.Parallel()

	ws := config.ToolWebSearch{
		Provider:  "searxng",
		Providers: map[string]config.WebSearchProvider{"searxng": {URL: "https://searx.example.com", Results: "[]"}},
	}
	_, p, ok := ws.Selected()
	require.True(t, ok)
	require.Equal(t, "searxng", p.Name)
	require.False(t, p.Paid)
}

func TestWebSearchResolved(t *testing.T) {
	t.Parallel()

	for _, name := range config.WebSearchPresetNames() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, p, _ := config.ToolWebSearch{Provider: name}.Selected()
			r := shellResolver(map[string]string{"KAGI_API_KEY": "kagi-secret", "BRAVE_SEARCH_API_KEY": "brave-secret"})
			resolved, err := p.Resolved(r)
			require.NoError(t, err)
			require.Equal(t, name+"-secret", resolved.APIKey)
			// Placeholders and query strings survive shell expansion.
			require.Equal(t, p.URL, resolved.URL)
			require.Equal(t, p.Headers, resolved.Headers)
		})
	}
}

func TestWebSearchResolvedNeedsKey(t *testing.T) {
	t.Parallel()

	_, p, _ := config.ToolWebSearch{Provider: "kagi"}.Selected()
	_, err := p.Resolved(shellResolver(nil))
	require.EqualError(t, err, "Kagi needs an API key; set KAGI_API_KEY or its api_key")

	// An override replaces the environment variable, so it is not named.
	_, p, _ = config.ToolWebSearch{
		Provider:  "kagi",
		Providers: map[string]config.WebSearchProvider{"kagi": {APIKey: "$MY_UNSET_KEY"}},
	}.Selected()
	_, err = p.Resolved(shellResolver(nil))
	require.EqualError(t, err, "Kagi needs an API key; its api_key is empty")

	custom := config.WebSearchProvider{Name: "x", URL: "https://x.example?key={api_key}"}
	_, err = custom.Resolved(shellResolver(nil))
	require.EqualError(t, err, "x needs an API key; set api_key for it")

	// A provider that never references the key runs without one.
	free := config.WebSearchProvider{Name: "y", URL: "http://localhost:8080/search?q={query}"}
	_, err = free.Resolved(shellResolver(nil))
	require.NoError(t, err)
}

// TestWebSearchResolvedErrorsHideSecrets keeps a key or header that fails to
// expand out of the error, which is logged and shown to the model. An
// unbalanced backtick is a parse error, and the resolver's own message quotes
// the value it was given.
func TestWebSearchResolvedErrorsHideSecrets(t *testing.T) {
	t.Parallel()

	const secret = "sk-live-secret`oops"
	for name, p := range map[string]config.WebSearchProvider{
		"api_key": {Name: "x", URL: "https://x.example", APIKey: secret, Headers: map[string]string{"Authorization": "Bearer {api_key}"}},
		"header":  {Name: "x", URL: "https://x.example", Headers: map[string]string{"Authorization": "Bearer " + secret}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := p.Resolved(shellResolver(nil))
			require.ErrorContains(t, err, "could not be expanded")
			require.NotContains(t, err.Error(), "sk-live-secret")
		})
	}
}

func TestWebSearchResolvedRejectsNonHTTPURL(t *testing.T) {
	t.Parallel()

	p := config.WebSearchProvider{Name: "x", URL: "file:///etc/passwd"}
	_, err := p.Resolved(shellResolver(nil))
	require.ErrorContains(t, err, "must start with https:// or http://")
}

func TestValidateWebSearch(t *testing.T) {
	t.Parallel()

	valid := map[string]config.ToolWebSearch{
		"default":      {},
		"duckduckgo":   {Provider: "duckduckgo"},
		"preset":       {Provider: "brave"},
		"preset key":   {Provider: "kagi", Providers: map[string]config.WebSearchProvider{"kagi": {APIKey: "k"}}},
		"every preset": {Providers: presetEntries()},
		"custom": {Provider: "searxng", Providers: map[string]config.WebSearchProvider{
			"searxng": {URL: "https://searx.example.com/search?q={query}&format=json", Results: "[.results[] | {title, url, snippet: .content}]"},
		}},
	}
	for name, ws := range valid {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.NoError(t, (&config.Config{Tools: config.Tools{WebSearch: ws}}).ValidateWebSearch())
		})
	}

	invalid := map[string]struct {
		ws   config.ToolWebSearch
		want string
	}{
		"unknown":       {config.ToolWebSearch{Provider: "googel"}, `unknown web search provider "googel", expected duckduckgo, brave, kagi`},
		"no url":        {config.ToolWebSearch{Providers: map[string]config.WebSearchProvider{"x": {Results: "[]"}}}, "x needs a url"},
		"no results":    {config.ToolWebSearch{Providers: map[string]config.WebSearchProvider{"x": {URL: "https://x"}}}, "x needs a results jq program"},
		"bad results":   {config.ToolWebSearch{Providers: map[string]config.WebSearchProvider{"x": {URL: "https://x", Results: "[.a"}}}, "x results"},
		"bad body":      {config.ToolWebSearch{Providers: map[string]config.WebSearchProvider{"x": {URL: "https://x", Results: "[]", Body: "{"}}}, "x body"},
		"redefine free": {config.ToolWebSearch{Providers: map[string]config.WebSearchProvider{"duckduckgo": {URL: "https://x", Results: "[]"}}}, "duckduckgo is built in"},
	}
	for name, tc := range invalid {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := (&config.Config{Tools: config.Tools{WebSearch: tc.ws}}).ValidateWebSearch()
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// presetEntries returns an empty override for every preset, so validation
// compiles each preset's jq programs.
func presetEntries() map[string]config.WebSearchProvider {
	entries := map[string]config.WebSearchProvider{}
	for _, name := range config.WebSearchPresetNames() {
		entries[name] = config.WebSearchProvider{}
	}
	return entries
}

func TestCrushrcSelectsWebSearchProvider(t *testing.T) {
	isolateConfig(t)
	workDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crushrc"), []byte(`websearch use kagi
websearch add kagi --api-key "from-crushrc"`), 0o644))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	_, p, ok := store.Config().Tools.WebSearch.Selected()
	require.True(t, ok)
	resolved, err := p.Resolved(store.Resolver())
	require.NoError(t, err)
	require.Equal(t, "from-crushrc", resolved.APIKey)
}

func TestUnknownWebSearchProviderFailsLoad(t *testing.T) {
	isolateConfig(t)
	workDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crushrc"), []byte(`websearch use googel`), 0o644))

	_, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.ErrorContains(t, err, "invalid web search configuration")
}
