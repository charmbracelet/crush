package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// cleanProject sets up a clean start the way --clean does and returns a
// project that has every kind of file Crush would otherwise read.
func cleanProject(t *testing.T) (workDir, scratch string) {
	t.Helper()
	scratch = t.TempDir()
	t.Setenv("CRUSH_CLEAN", "true")
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(scratch, "config"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(scratch, "data"))
	t.Setenv("CRUSH_SKILLS_DIR", filepath.Join(scratch, "skills"))

	workDir = t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(workDir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o755))
	}
	write("crush.json", `{"mcp": {"project": {"command": "project-mcp"}}}`)
	write(".crush/plugins/plugin.sh", "touch "+filepath.Join(workDir, "plugin-ran")+"\n")
	write("AGENTS.md", "# Project rules")
	write("main.go", "package main")
	write(".agents/skills/project-skill/SKILL.md", "---\nname: project-skill\ndescription: x\n---\n")
	return workDir, scratch
}

func TestCleanReadsNothingFromTheProject(t *testing.T) {
	workDir, scratch := cleanProject(t)

	require.Equal(t, []string{
		filepath.Join(scratch, "config", "crush.json"),
		filepath.Join(scratch, "config", "crushrc"),
		filepath.Join(scratch, "data", "crush.json"),
	}, lookupConfigs(workDir), "only the scratch globals are read")

	store, err := Load(t.Context(), workDir, filepath.Join(scratch, "project"), false)
	require.NoError(t, err)
	cfg := store.Config()

	require.Empty(t, cfg.MCP, "the project's crush.json is not read")
	require.NoFileExists(t, filepath.Join(workDir, "plugin-ran"), "the project's plugins do not run")
	require.Empty(t, cfg.Options.ContextPaths, "no context files are read")
	for _, p := range cfg.Options.GlobalContextPaths {
		require.True(t, isWithin(scratch, p), "global context %s comes from the scratch directory", p)
	}
	require.Equal(t, []string{filepath.Join(scratch, "skills")}, cfg.Options.SkillsPaths)
	require.NotNil(t, cfg.Options.AutoLSP)
	require.False(t, *cfg.Options.AutoLSP, "no LSP starts from the project's markers")

	needsInit, err := ProjectNeedsInitialization(store)
	require.NoError(t, err)
	require.False(t, needsInit, "a clean start does not offer to write into the project")
}

// What onboarding writes into the scratch global data still applies.
func TestCleanKeepsWhatItWrites(t *testing.T) {
	workDir, scratch := cleanProject(t)
	require.NoError(t, os.MkdirAll(filepath.Join(scratch, "data"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(scratch, "data", "crush.json"),
		[]byte(`{"options": {"auto_lsp": true}}`), 0o600))

	store, err := Load(t.Context(), workDir, filepath.Join(scratch, "project"), false)
	require.NoError(t, err)
	require.True(t, *store.Config().Options.AutoLSP)
}

func TestNotCleanReadsTheProject(t *testing.T) {
	workDir, _ := cleanProject(t)
	t.Setenv("CRUSH_CLEAN", "")

	paths := lookupConfigs(workDir)
	require.True(t, slices.ContainsFunc(paths, func(p string) bool {
		return filepath.Base(p) == "crush.json" && isWithin(workDir, p)
	}), "without --clean the project's crush.json is read")
	require.False(t, IsClean())
}

func isWithin(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// A clean start copies only the provider logins out of the real global
// data, and a token it refreshes is saved back there too.
func TestCleanKeepsProviderLogins(t *testing.T) {
	realData := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(realData, []byte(`{
		"options": {"default_mode": "yolo"},
		"mcp": {"real": {"command": "real-mcp"}},
		"providers": {
			"anthropic": {"api_key": "sk-real", "base_url": "https://keep.out"},
			"sub": {"api_key": "access-1", "oauth": {"access_token": "access-1", "refresh_token": "refresh-1"}}
		}
	}`), 0o600))
	workDir, scratch := cleanProject(t)
	t.Setenv("CRUSH_CLEAN_LOGINS", "")
	scratchData := filepath.Join(scratch, "data", "crush.json")

	require.NoError(t, CopyLogins(t.Context(), realData, scratchData))
	copied, err := os.ReadFile(scratchData)
	require.NoError(t, err)
	require.JSONEq(t, `{"providers": {
		"anthropic": {"api_key": "sk-real"},
		"sub": {"api_key": "access-1", "oauth": {"access_token": "access-1", "refresh_token": "refresh-1"}}
	}}`, string(copied), "only the logins are copied")

	store, err := Load(t.Context(), workDir, filepath.Join(scratch, "project"), false)
	require.NoError(t, err)
	p, ok := store.Config().Providers.Get("anthropic")
	require.True(t, ok)
	require.Equal(t, "sk-real", p.APIKey, "the clean start is signed in")

	// Another session refreshing in the real file is seen.
	disk, err := store.loadTokenFromDisk(ScopeGlobal, "sub")
	require.NoError(t, err)
	require.Equal(t, "refresh-1", disk.RefreshToken)

	refreshed := &oauth.Token{AccessToken: "access-2", RefreshToken: "refresh-2"}
	require.NoError(t, store.writeTokenFields(ScopeGlobal, "sub", refreshed))
	for _, path := range []string{realData, scratchData} {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "refresh-2", gjson.GetBytes(data, "providers.sub.oauth.refresh_token").String(), path)
	}
	data, err := os.ReadFile(realData)
	require.NoError(t, err)
	require.Equal(t, "yolo", gjson.GetBytes(data, "options.default_mode").String(), "the rest of the real file is kept")

	// A provider first signed in during the clean start stays out of it.
	require.NoError(t, store.writeTokenFields(ScopeGlobal, "fresh", refreshed))
	data, err = os.ReadFile(realData)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(data, "providers.fresh").Exists())
}

func TestCopyLoginsWithoutSavedLogins(t *testing.T) {
	t.Setenv("CRUSH_CLEAN_LOGINS", "")
	to := filepath.Join(t.TempDir(), "data", "crush.json")
	require.NoError(t, CopyLogins(t.Context(), filepath.Join(t.TempDir(), "missing.json"), to))
	require.NoFileExists(t, to)
}

// A provider a global plugin defines comes along with its login, and the
// model selected on it, but nothing else the plugin sets.
func TestCleanKeepsPluginProviderLogins(t *testing.T) {
	realConfig := t.TempDir()
	t.Setenv("CRUSH_GLOBAL_CONFIG", realConfig)
	t.Setenv("CRUSH_CLEAN_LOGINS", "")
	pluginDir := filepath.Join(realConfig, "plugins", "someone__providers")
	require.NoError(t, os.MkdirAll(pluginDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pluginDir, "sub.sh"), []byte(`
provider add sub --type openai-compat --base-url "https://sub.example/v1"
model add sub/big --name "Big" --context-window 200000
provider add other --type openai-compat --base-url "https://other.example/v1"
mcp add stray --type http --url "https://stray.example"
`), 0o644))
	realData := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(realData, []byte(`{
		"models": {"large": {"model": "big", "provider": "sub"}, "small": {"model": "x", "provider": "unknown"}},
		"providers": {"sub": {"api_key": "access-1", "oauth": {"access_token": "access-1", "refresh_token": "refresh-1"}}}
	}`), 0o600))

	to := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, CopyLogins(t.Context(), realData, to))
	copied, err := os.ReadFile(to)
	require.NoError(t, err)

	require.Equal(t, "https://sub.example/v1", gjson.GetBytes(copied, "providers.sub.base_url").String(), "the plugin's provider comes along")
	require.Equal(t, "big", gjson.GetBytes(copied, "providers.sub.models.0.id").String())
	require.Equal(t, "refresh-1", gjson.GetBytes(copied, "providers.sub.oauth.refresh_token").String(), "with its login")
	require.Equal(t, "big", gjson.GetBytes(copied, "models.large.model").String(), "and the model selected on it")
	require.False(t, gjson.GetBytes(copied, "models.small").Exists())
	require.False(t, gjson.GetBytes(copied, "providers.other").Exists(), "a provider without a login stays out")
	require.False(t, gjson.GetBytes(copied, "mcp").Exists(), "the rest of the plugin stays out")
}

// Logins only to providers Crush knows run no plugins at all.
func TestCleanRunsNoPluginsForBuiltinLogins(t *testing.T) {
	realConfig := t.TempDir()
	t.Setenv("CRUSH_GLOBAL_CONFIG", realConfig)
	t.Setenv("CRUSH_CLEAN_LOGINS", "")
	marker := filepath.Join(t.TempDir(), "plugin-ran")
	pluginDir := filepath.Join(realConfig, "plugins")
	require.NoError(t, os.MkdirAll(pluginDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pluginDir, "p.sh"), []byte("touch "+marker+"\n"), 0o644))
	realData := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(realData, []byte(`{"providers": {"anthropic": {"api_key": "k"}, "hyper": {"api_key": "h"}}}`), 0o600))

	require.NoError(t, CopyLogins(t.Context(), realData, filepath.Join(t.TempDir(), "crush.json")))
	require.NoFileExists(t, marker)
}

// A refreshed token that cannot be saved back still serves this session.
func TestCleanSaveBackFailureKeepsTheLogin(t *testing.T) {
	workDir, scratch := cleanProject(t)
	realData := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(realData, []byte(`{"providers": {"sub": {"oauth": {"access_token": "a", "refresh_token": "r"}}}}`), 0o600))
	require.NoError(t, CopyLogins(t.Context(), realData, filepath.Join(scratch, "data", "crush.json")))
	store, err := Load(t.Context(), workDir, filepath.Join(scratch, "project"), false)
	require.NoError(t, err)

	require.NoError(t, os.Remove(realData))
	refreshed := &oauth.Token{AccessToken: "a2", RefreshToken: "r2"}
	require.NoError(t, store.writeTokenFields(ScopeGlobal, "sub", refreshed))
	data, err := os.ReadFile(filepath.Join(scratch, "data", "crush.json"))
	require.NoError(t, err)
	require.Equal(t, "r2", gjson.GetBytes(data, "providers.sub.oauth.refresh_token").String())
}
