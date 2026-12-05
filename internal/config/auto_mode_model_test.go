package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The classifier is a slot in the model picker but not an agent model, so
// picking one writes auto_mode.classifier and that slot's recents, and
// leaves the models map alone.
func TestUpdatePreferredModel_AutoModeSlotWritesClassifier(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfg := &Config{}
	cfg.setDefaults(dir, "")
	store := testStoreWithPath(cfg, dir)

	sel := SelectedModel{Provider: "openai", Model: "gpt-5.1-codex-mini"}
	require.NoError(t, store.UpdatePreferredModel(ScopeGlobal, SelectedModelTypeAutoMode, sel))

	got := store.Config()
	require.NotNil(t, got.AutoMode)
	require.NotNil(t, got.AutoMode.Classifier)
	require.Equal(t, sel.Provider, got.AutoMode.Classifier.Provider)
	require.Equal(t, sel.Model, got.AutoMode.Classifier.Model)
	require.NotContains(t, got.Models, SelectedModelTypeAutoMode,
		"the classifier grades requests, it does not serve the turn")
	require.Len(t, got.RecentModels[SelectedModelTypeAutoMode], 1)

	out := readConfigJSON(t, store.globalDataPath)
	autoMode, ok := out["auto_mode"].(map[string]any)
	require.True(t, ok, "auto_mode is missing from the written config")
	classifier, ok := autoMode["classifier"].(map[string]any)
	require.True(t, ok, "auto_mode.classifier is missing from the written config")
	require.Equal(t, "openai", classifier["provider"])
	require.Equal(t, "gpt-5.1-codex-mini", classifier["model"])

	recents, ok := readRecentModels(t, store.globalDataPath)[string(SelectedModelTypeAutoMode)].([]any)
	require.True(t, ok)
	require.Len(t, recents, 1)
}

// A large or small pick must not disturb the classifier, which is resolved
// separately on every evaluation.
func TestUpdatePreferredModel_AgentSlotsLeaveClassifierAlone(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfg := &Config{AutoMode: &AutoModeConfig{
		Classifier: &AutoModeClassifier{Provider: "anthropic", Model: "claude-haiku"},
	}}
	cfg.setDefaults(dir, "")
	store := testStoreWithPath(cfg, dir)

	require.NoError(t, store.UpdatePreferredModel(ScopeGlobal, SelectedModelTypeLarge,
		SelectedModel{Provider: "openai", Model: "gpt-5.1-codex"}))
	require.NoError(t, store.UpdatePreferredModel(ScopeGlobal, SelectedModelTypeSmall,
		SelectedModel{Provider: "google", Model: "gemini-flash"}))

	got := store.Config()
	require.Equal(t, "anthropic", got.AutoMode.Classifier.Provider)
	require.Equal(t, "claude-haiku", got.AutoMode.Classifier.Model)
	require.NotContains(t, got.Models, SelectedModelTypeAutoMode)
	require.Empty(t, got.RecentModels[SelectedModelTypeAutoMode])
}

// A typed mutator writes through the clone, so a classifier change must not
// be visible to readers of the published config until the swap.
func TestCloneForWriteIsolatesAutoModeClassifier(t *testing.T) {
	t.Parallel()

	orig := &Config{AutoMode: &AutoModeConfig{
		Classifier: &AutoModeClassifier{Provider: "openai", Model: "old-model"},
	}}

	clone := orig.cloneForWrite()
	clone.AutoMode.Classifier.Provider = "anthropic"
	clone.AutoMode.Classifier.Model = "new-model"

	require.Equal(t, "openai", orig.AutoMode.Classifier.Provider, "provider leaked")
	require.Equal(t, "old-model", orig.AutoMode.Classifier.Model, "model leaked")
	require.Equal(t, "anthropic", clone.AutoMode.Classifier.Provider)
}

func TestCloneForWriteHandlesMissingAutoMode(t *testing.T) {
	t.Parallel()

	orig := &Config{}
	clone := orig.cloneForWrite()
	require.Nil(t, clone.AutoMode)

	// A mutator that allocates the section on the clone leaves the
	// published config alone.
	clone.AutoMode = &AutoModeConfig{}
	require.Nil(t, orig.AutoMode)
}
