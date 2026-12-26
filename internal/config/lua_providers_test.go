package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

const echoPlugin = `crush.provider("echo", {
	name = "Echo",
	models = { { id = "echo-1", name = "Echo 1", reasoning = true }, { id = "echo-2" } },
	run = function() return "hi" end,
})`

// loadWithPlugin loads the config of a project with a crush.json and a Lua
// plugin, without any provider Crush knows by itself.
func loadWithPlugin(t *testing.T, crushJSON, plugin string) (store *config.ConfigStore, workDir string) {
	t.Helper()
	isolateConfig(t)
	t.Setenv("CRUSH_DISABLE_DEFAULT_PROVIDERS", "1")
	workDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crush.json"), []byte(crushJSON), 0o644))
	writePluginScript(t, workDir, "test.lua", plugin)
	store, err := config.Load(t.Context(), workDir, "", false)
	require.NoError(t, err)
	t.Cleanup(store.Plugins().Close)
	return store, workDir
}

const demoProvider = `"providers": {"demo": {"type": "completions", "base_url": "http://127.0.0.1:1/v1", "api_key": "x", "models": [{"id": "demo"}]}}`

func TestLuaProviderIsLikeAConfiguredOne(t *testing.T) {
	store, _ := loadWithPlugin(t, `{`+demoProvider+`, "models": {"large": {"provider": "echo", "model": "echo-1", "reasoning_effort": "high"}}}`, echoPlugin)

	check := func() {
		t.Helper()
		cfg := store.Config()
		pc, ok := cfg.Providers.Get("echo")
		require.True(t, ok)
		require.Equal(t, "Echo", pc.Name)
		require.Equal(t, config.TypeLua, pc.Type)
		require.True(t, cfg.IsModelAvailable("echo", "echo-2"))
		require.Equal(t, "echo-1", cfg.Models[config.SelectedModelTypeLarge].Model)
		require.Equal(t, "high", cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort)
		require.Equal(t, "echo", cfg.Models[config.SelectedModelTypeSmall].Provider, "without a small model the large one is used")
		require.True(t, cfg.HasUsableSelection())
		require.NotEmpty(t, cfg.Agents)
	}
	check()
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	check()
	require.False(t, store.LuaProvidersChanged())
}

func TestLuaProviderAloneIsEnough(t *testing.T) {
	store, _ := loadWithPlugin(t, `{}`, echoPlugin)
	require.True(t, store.Config().IsConfigured())
	require.True(t, store.Config().HasUsableSelection())
	require.Equal(t, "echo-1", store.Config().Models[config.SelectedModelTypeLarge].Model)
}

// The model a user picked stays their pick while its plugin is away.
func TestSelectionOfAMissingLuaProviderFallsBack(t *testing.T) {
	store, workDir := loadWithPlugin(t, `{`+demoProvider+`}`, echoPlugin)
	require.NoError(t, store.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: "echo", Model: "echo-2"}))
	large := func(store *config.ConfigStore) string {
		model := store.Config().Models[config.SelectedModelTypeLarge]
		return model.Provider + "/" + model.Model
	}
	plugin := filepath.Join(workDir, ".crush", "plugins", "test.lua")

	// A new start without the plugin.
	require.NoError(t, os.Rename(plugin, plugin+".off"))
	again, err := config.Load(t.Context(), workDir, "", false)
	require.NoError(t, err)
	require.Equal(t, "demo/demo", large(again))
	require.True(t, again.Config().HasUsableSelection())

	// The running one, which loses the plugin and gets it back.
	require.Equal(t, "echo/echo-2", large(store))
	require.NoError(t, os.Rename(plugin+".off", plugin))
	store.Plugins().Reload(t.Context())
	require.False(t, store.LuaProvidersChanged())
	require.Equal(t, "echo/echo-2", large(store), "a reload does not get in the way")
	require.NoError(t, os.Rename(plugin, plugin+".off"))
	store.Plugins().Reload(t.Context())
	require.True(t, store.LuaProvidersChanged())
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, "demo/demo", large(store))
	require.NoError(t, os.Rename(plugin+".off", plugin))
	store.Plugins().Reload(t.Context())
	require.True(t, store.LuaProvidersChanged())
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, "echo/echo-2", large(store))
	require.False(t, store.LuaProvidersChanged())

	// And a new start with it.
	again, err = config.Load(t.Context(), workDir, "", false)
	require.NoError(t, err)
	require.Equal(t, "echo/echo-2", large(again))
}

func TestConfigOfALuaProvider(t *testing.T) {
	for name, tt := range map[string]struct {
		config string
		want   func(t *testing.T, cfg *config.Config)
	}{
		"applies to it": {
			config: `{"name": "My Echo", "flat_rate": true, "system_prompt_prefix": "Hi."}`,
			want: func(t *testing.T, cfg *config.Config) {
				pc, _ := cfg.Providers.Get("echo")
				require.Equal(t, config.TypeLua, pc.Type)
				require.Equal(t, "My Echo", pc.Name)
				require.True(t, pc.FlatRate)
				require.Equal(t, "Hi.", pc.SystemPromptPrefix)
			},
		},
		"can turn it off": {
			config: `{"disable": true}`,
			want: func(t *testing.T, cfg *config.Config) {
				require.False(t, cfg.IsModelAvailable("echo", "echo-1"))
			},
		},
		"is another provider with the same ID": {
			config: `{"type": "completions", "base_url": "http://127.0.0.1:1/v1", "api_key": "x", "models": [{"id": "mine"}]}`,
			want: func(t *testing.T, cfg *config.Config) {
				require.True(t, cfg.IsModelAvailable("echo", "mine"))
				require.False(t, cfg.IsModelAvailable("echo", "echo-1"))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, _ := loadWithPlugin(t, `{"providers": {"demo": {"type": "completions", "base_url": "http://127.0.0.1:1/v1", "api_key": "x", "models": [{"id": "demo"}]}, "echo": `+tt.config+`}}`, echoPlugin)
			tt.want(t, store.Config())
			require.False(t, store.LuaProvidersChanged())
		})
	}
}

func TestLuaProvidersChangeWhilePluginsRun(t *testing.T) {
	store, _ := loadWithPlugin(t, `{`+demoProvider+`}`, `
		local function add(id) return crush.provider("late", { models = { { id = id } }, run = function() end }) end
		local handle
		crush.on("late.add", function(ev) handle = add(ev.id) end)
		crush.on("late.remove", function() handle.remove() end)`)
	plugins := store.Plugins()
	require.False(t, store.LuaProvidersChanged())

	plugins.Emit(t.Context(), "late.add", "", map[string]any{"id": "a"})
	require.True(t, store.LuaProvidersChanged())
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.True(t, store.Config().IsModelAvailable("late", "a"))
	plugins.Emit(t.Context(), "late.add", "", map[string]any{"id": "a"})
	require.False(t, store.LuaProvidersChanged(), "the same models again are no news")
	plugins.Emit(t.Context(), "late.add", "", map[string]any{"id": "b"})
	require.True(t, store.LuaProvidersChanged())
}
