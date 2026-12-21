package shellconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWebSearchUseAndAdd(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `websearch use searxng
websearch add searxng --url 'https://searx.example.com/search?q={query}&format=json' \
  --header X-Token 'tok$en' --results '[.results[] | {title, url, snippet: .content}]'
websearch add kagi --api-key 'k$y' --paid true`)

	ws := result["tools"].(map[string]any)["web_search"].(map[string]any)
	require.Equal(t, "searxng", ws["provider"])

	providers := ws["providers"].(map[string]any)
	searxng := providers["searxng"].(map[string]any)
	require.Equal(t, "https://searx.example.com/search?q={query}&format=json", searxng["url"])
	require.Equal(t, "[.results[] | {title, url, snippet: .content}]", searxng["results"])
	// Values bash already expanded are escaped so the loader's expansion
	// leaves them alone.
	require.Equal(t, `tok\$en`, searxng["headers"].(map[string]any)["X-Token"])

	kagi := providers["kagi"].(map[string]any)
	require.Equal(t, `k\$y`, kagi["api_key"])
	require.Equal(t, true, kagi["paid"])
}

func TestWebSearchRemove(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `websearch add a --url https://a.example --results '[]'
websearch add b --url https://b.example --results '[]'
websearch rm a`)

	providers := result["tools"].(map[string]any)["web_search"].(map[string]any)["providers"].(map[string]any)
	require.NotContains(t, providers, "a")
	require.Contains(t, providers, "b")
}

func TestWebSearchErrors(t *testing.T) {
	t.Parallel()

	for _, script := range []string{
		`websearch`,
		`websearch kagi`,
		`websearch use`,
		`websearch use kagi brave`,
		`websearch add kagi --nope x`,
	} {
		require.Error(t, loadScriptErr(t, script), script)
	}
}
