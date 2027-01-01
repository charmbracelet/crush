package config_test

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOptionsAutoSummarizeThresholdFromJSON(t *testing.T) {
	t.Parallel()

	var cfg config.Config
	require.NoError(t, json.Unmarshal([]byte(`{"options":{"auto_summarize_threshold":90}}`), &cfg))
	require.Equal(t, 90, cfg.Options.GetAutoSummarizeThreshold())
	require.NoError(t, cfg.ValidateAutoSummarizeThreshold())

	var unset *config.Options
	require.Zero(t, unset.GetAutoSummarizeThreshold())
	require.Zero(t, (&config.Options{}).GetAutoSummarizeThreshold())
}

func TestConfigValidateAutoSummarizeThreshold(t *testing.T) {
	t.Parallel()

	require.NoError(t, (&config.Config{Options: &config.Options{}}).ValidateAutoSummarizeThreshold())
	for _, p := range []int{1, 50, 99} {
		cfg := &config.Config{Options: &config.Options{AutoSummarizeThreshold: &p}}
		require.NoError(t, cfg.ValidateAutoSummarizeThreshold(), "%d%% should be valid", p)
	}
	for _, p := range []int{-1, 0, 100, 150} {
		cfg := &config.Config{Options: &config.Options{AutoSummarizeThreshold: &p}}
		require.ErrorContains(t, cfg.ValidateAutoSummarizeThreshold(), "between 1 and 99", "%d%% should be invalid", p)
	}
}

func TestShellConfigOptionAutoSummarizeThreshold(t *testing.T) {
	store := loadCrushSh(t, `option auto-summarize-threshold 85%`)
	require.Equal(t, 85, store.Config().Options.GetAutoSummarizeThreshold())
}

func TestShellConfigOptionAutoSummarizeThresholdRejectsInvalidValue(t *testing.T) {
	for _, v := range []string{"0", "100", "lots"} {
		_, err := loadCrushShErr(t, `option auto-summarize-threshold `+v)
		require.ErrorContains(t, err, "expects a percentage between 1 and 99", "value %q", v)
	}
}
