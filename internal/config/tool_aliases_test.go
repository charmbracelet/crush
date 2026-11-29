package config_test

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/stretchr/testify/require"
)

func newAliasConfig(aliases map[string]string) *config.Config {
	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("custom", config.ProviderConfig{ID: "custom", ToolAliases: aliases})
	return &config.Config{Providers: providers}
}

func TestSanitizeProviderToolAliasesKeepsRawPairs(t *testing.T) {
	t.Parallel()

	cfg := newAliasConfig(map[string]string{"read": "view"})
	cfg.SanitizeProviderToolAliases()
	provider, ok := cfg.Providers.Get("custom")
	require.True(t, ok)
	require.Equal(t, map[string]string{"read": "view"}, provider.ToolAliases,
		"direction is resolved when the actual tool list is known")
}

func TestSanitizeProviderToolAliasesDropsInvalidEntries(t *testing.T) {
	t.Parallel()

	cfg := newAliasConfig(map[string]string{
		"good":   "view",
		"view":   "grep",  // both names are built-in tools: ambiguous
		"bad!":   "write", // invalid alias name
		"same":   "same",
		"lsp_ls": "ls", // valid alias
	})
	cfg.SanitizeProviderToolAliases()
	provider, _ := cfg.Providers.Get("custom")
	require.Equal(t, map[string]string{
		"good":   "view",
		"lsp_ls": "ls",
	}, provider.ToolAliases)
}

func TestSanitizeProviderParamAliases(t *testing.T) {
	t.Parallel()

	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("custom", config.ProviderConfig{
		ID:          "custom",
		ToolAliases: map[string]string{"read": "view"},
		ToolParamAliases: map[string]map[string]string{
			"read":   {"file_path": "path", "bad!": "line"},
			"other":  {"x": "y"}, // no such alias
			"nested": nil,
		},
	})
	cfg := &config.Config{Providers: providers}
	cfg.SanitizeProviderToolAliases()
	provider, _ := cfg.Providers.Get("custom")
	require.Equal(t, map[string]map[string]string{"read": {"file_path": "path"}}, provider.ToolParamAliases)
}

func TestShellConfigProviderToolAliases(t *testing.T) {
	store := loadCrushSh(t, `provider add custom \
  --type openai-compat --base-url "http://localhost:1/v1" --api-key k \
  --tool-alias read view --tool-alias lookup grep \
  --tool-param-alias read file_path path --tool-param-alias read offset line
model add custom/m1 --name M1`)

	provider, ok := store.Config().Providers.Get("custom")
	require.True(t, ok)
	require.Equal(t, map[string]string{"read": "view", "lookup": "grep"}, provider.ToolAliases)
	require.Equal(t, map[string]map[string]string{
		"read": {"file_path": "path", "offset": "line"},
	}, provider.ToolParamAliases)
}

func TestShellConfigProviderToolAliasConflict(t *testing.T) {
	_, err := loadCrushShErr(t, `provider add custom --tool-alias read view --tool-alias read grep`)
	require.ErrorContains(t, err, "conflicting tool aliases")

	_, err = loadCrushShErr(t, `provider add custom --tool-alias read view --tool-param-alias read file_path path --tool-param-alias read file_path name`)
	require.ErrorContains(t, err, "conflicting parameter aliases")
}
