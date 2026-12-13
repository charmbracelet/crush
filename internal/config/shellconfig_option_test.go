package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestShellConfigOptionSubagentModels(t *testing.T) {
	store := loadCrushSh(t, `option subagent-model discarded/model
option reset subagent-model
option subagent-model openrouter/org/nested
option subagent-model local/other`)
	require.Equal(t, []string{"openrouter/org/nested", "local/other"}, store.Config().Options.SubagentModels)

	store = loadCrushSh(t, `option subagent-model discarded/model
option reset subagent-model`)
	require.Empty(t, store.Config().Options.SubagentModels)

	for _, id := range []string{"missing-delimiter", "/missing-provider", "missing-model/", "provider /model"} {
		t.Run(id, func(t *testing.T) {
			_, err := loadCrushShErr(t, `option subagent-model '`+id+`'`)
			require.ErrorContains(t, err, "options.subagent_models")
			require.ErrorContains(t, err, "expected provider/model")
		})
	}
}

func TestJSONSubagentModelsOnReload(t *testing.T) {
	store := loadCrushSh(t, "")
	path := filepath.Join(store.WorkingDir(), "crush.json")
	write := func(ids ...string) {
		t.Helper()
		data, err := json.Marshal(config.Config{Options: &config.Options{SubagentModels: ids}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}

	write("openrouter/org/nested", "local/other")
	require.NoError(t, store.ReloadFromDisk(t.Context()))
	require.Equal(t, []string{"openrouter/org/nested", "local/other"}, store.Config().Options.SubagentModels)

	write("invalid")
	require.ErrorContains(t, store.ReloadFromDisk(t.Context()), "options.subagent_models")
	require.Equal(t, []string{"openrouter/org/nested", "local/other"}, store.Config().Options.SubagentModels)
}

func TestShellConfigOptionBooleans(t *testing.T) {
	store := loadCrushSh(t, `option debug true
option progress false
option auto-lsp false`)

	opts := store.Config().Options
	require.True(t, opts.Debug, "debug should be on")
	require.NotNil(t, opts.Progress)
	require.False(t, *opts.Progress, "progress should be off")
	require.NotNil(t, opts.AutoLSP)
	require.False(t, *opts.AutoLSP, "auto-lsp should be off")
}

// Config phrases this field negatively (disable_metrics) but the command
// exposes it positively. "metrics false" must land as disable_metrics = true.
func TestShellConfigOptionPositiveMetricsFalse(t *testing.T) {
	store := loadCrushSh(t, `option metrics false`)
	require.True(t, store.Config().Options.DisableMetrics, "metrics off => disable_metrics true")
}

// The bare positive form defaults to true, which inverts to disable = false.
func TestShellConfigOptionPositiveMetricsBare(t *testing.T) {
	store := loadCrushSh(t, `option metrics`)
	require.False(t, store.Config().Options.DisableMetrics, "metrics on => disable_metrics false")
}

func TestShellConfigOptionUI(t *testing.T) {
	store := loadCrushSh(t, `option ui compact true
option ui diff split
option ui transparent false
option ui mouse false
option ui nerd-fonts false
option ui key-glyphs false
option ui scrollbar always
option ui timestamps 24h
option ui completions-max-depth 4
option ui completions-max-items 200`)

	ui := store.Config().Options.TUI
	require.NotNil(t, ui)
	require.True(t, ui.CompactMode)
	require.Equal(t, "split", ui.DiffMode)
	require.NotNil(t, ui.Transparent)
	require.False(t, *ui.Transparent)
	require.NotNil(t, ui.Mouse)
	require.False(t, *ui.Mouse)
	require.NotNil(t, ui.NerdFonts)
	require.False(t, *ui.NerdFonts)
	require.NotNil(t, ui.KeyGlyphs)
	require.False(t, *ui.KeyGlyphs)
	require.Equal(t, "always", ui.Scrollbar)
	require.Equal(t, "24h", string(ui.Timestamps))
	require.NotNil(t, ui.Completions.MaxDepth)
	require.Equal(t, 4, *ui.Completions.MaxDepth)
	require.NotNil(t, ui.Completions.MaxItems)
	require.Equal(t, 200, *ui.Completions.MaxItems)
}

func TestShellConfigOptionUIRejectsInvalidValue(t *testing.T) {
	_, err := loadCrushShErr(t, `option ui diff side-by-side`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects unified or split")
}

func TestShellConfigOptionCompaction(t *testing.T) {
	store := loadCrushSh(t, `option compaction tail-tokens 40000
option compaction prune-tool-results false
option compaction observe-memory true`)

	compaction := store.Config().Options.Compaction
	require.NotNil(t, compaction)
	require.Equal(t, 40000, compaction.TailTokens)
	require.NotNil(t, compaction.PruneToolResults)
	require.False(t, *compaction.PruneToolResults)
	require.NotNil(t, compaction.ObserveMemory)
	require.True(t, *compaction.ObserveMemory)
}

func TestShellConfigOptionAttribution(t *testing.T) {
	store := loadCrushSh(t, `option attribution-trailer-style none
option attribution-generated-with false`)

	attribution := store.Config().Options.Attribution
	require.NotNil(t, attribution)
	require.Equal(t, "none", string(attribution.TrailerStyle))
	require.False(t, attribution.GeneratedWith)
}

func TestShellConfigOptionAttributionTrailerStylePreservesGeneratedWithDefault(t *testing.T) {
	store := loadCrushSh(t, `option attribution-trailer-style co-authored-by`)

	attribution := store.Config().Options.Attribution
	require.NotNil(t, attribution)
	require.Equal(t, "co-authored-by", string(attribution.TrailerStyle))
	require.True(t, attribution.GeneratedWith)
}

func TestShellConfigOptionAttributionGeneratedWithCaseInsensitive(t *testing.T) {
	store := loadCrushSh(t, `option attribution-generated-with YES`)

	require.NotNil(t, store.Config().Options.Attribution)
	require.True(t, store.Config().Options.Attribution.GeneratedWith)
}

func TestShellConfigOptionAttributionRejectsInvalidStyle(t *testing.T) {
	_, err := loadCrushShErr(t, `option attribution-trailer-style bogus`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects none, co-authored-by, or assisted-by")
}

func TestShellConfigOptionListAppends(t *testing.T) {
	store := loadCrushSh(t, `option disable-skill crush-config
option disable-skill jq`)

	require.Subset(t, store.Config().Options.DisabledSkills, []string{"crush-config", "jq"})
}

// reset wipes values added earlier (or via source) while keeping anything
// added after it — observable in the effective config.
func TestShellConfigOptionReset(t *testing.T) {
	store := loadCrushSh(t, `option skill-path ./inherited-a
option skill-path ./inherited-b
option reset skill-path
option skill-path ./mine`)

	paths := store.Config().Options.SkillsPaths
	require.Contains(t, paths, "./mine")
	require.NotContains(t, paths, "./inherited-a")
	require.NotContains(t, paths, "./inherited-b")
}

func TestShellConfigOptionGlobalSkillPathReplacesDefaults(t *testing.T) {
	t.Setenv("CRUSH_SKILLS_DIR", "")
	store := loadCrushSh(t, `option global-skill-path /only/mine`)

	paths := store.Config().Options.SkillsPaths
	require.Contains(t, paths, "/only/mine")
	for _, dir := range config.GlobalSkillsDirs(nil) {
		require.NotContains(t, paths, dir)
	}
}

func TestShellConfigOptionUnknownKeyFails(t *testing.T) {
	_, err := loadCrushShErr(t, `option bogus-key value`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestShellConfigOptionDisableToolRemoved(t *testing.T) {
	_, err := loadCrushShErr(t, `option disable-tool bash`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown key")
}

func TestShellConfigOptionResetRejectsNonList(t *testing.T) {
	_, err := loadCrushShErr(t, `option reset debug`)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not one")
}
