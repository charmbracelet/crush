package config

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestProviderPathAddressesExactlyItsProvider(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"plan", "lm studio", "ollama:local", "lm/studio", "my.provider", `a\b`, "a*?|#@b"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			key := ProviderPath(id, "api_key")
			out, err := sjson.Set(`{}`, key, "k")
			require.NoError(t, err)
			require.Equal(t, "k", gjson.Get(out, "providers").Map()[id].Get("api_key").String(), out)
			require.Equal(t, "k", gjson.Get(out, key).String())

			out, err = sjson.Delete(out, key)
			require.NoError(t, err)
			require.False(t, gjson.Get(out, key).Exists())

			gotID, field, ok := ParseProviderPath(key)
			require.True(t, ok)
			require.Equal(t, id, gotID)
			require.Equal(t, "api_key", field)
		})
	}
}

func TestMCPPathAddressesExactlyItsServer(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"github", "my.server", "a*?|#@b"} {
		out, err := sjson.Set(`{}`, MCPPath(name, "disabled"), true)
		require.NoError(t, err)
		require.True(t, gjson.Get(out, "mcp").Map()[name].Get("disabled").Bool(), out)
		require.True(t, gjson.Get(out, MCPPath(name, "disabled")).Bool(), out)
	}
}

func TestParseProviderPath(t *testing.T) {
	t.Parallel()

	for key, want := range map[string]struct {
		id, field string
		ok        bool
	}{
		"providers.lm/studio.api_key":  {"lm/studio", "api_key", true},
		`providers.my\.provider.oauth`: {"my.provider", "oauth", true},
		"providers.*.api_key":          {},
		"providers.a|b.api_key":        {},
		"providers..api_key":           {},
		"providers.plan":               {},
		"providers.plan.":              {},
		`providers.plan\`:              {},
		"options.tui.mouse":            {},
	} {
		id, field, ok := ParseProviderPath(key)
		require.Equal(t, want.ok, ok, key)
		if ok {
			require.Equal(t, want.id, id, key)
			require.Equal(t, want.field, field, key)
		}
	}
}
