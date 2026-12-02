package shellconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAutoModeOnOff(t *testing.T) {
	t.Parallel()

	on := loadScript(t, `auto_mode on`)
	require.Equal(t, "auto", on["options"].(map[string]any)["default_mode"])

	// Turning it off clears the start mode instead of writing a value the
	// script never chose.
	off := loadScript(t, `auto_mode on
auto_mode off`)
	require.NotContains(t, off["options"].(map[string]any), "default_mode")
}

func TestAutoModeClassifier(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `auto_mode model local-llama/gemma4-e4b`)

	classifier := result["auto_mode"].(map[string]any)["classifier"].(map[string]any)
	require.Equal(t, "local-llama", classifier["provider"])
	require.Equal(t, "gemma4-e4b", classifier["model"])
}

func TestAutoModeClassifierNeedsProvider(t *testing.T) {
	t.Parallel()

	// A bare model name is a mistake, not a default provider: auto mode
	// would quietly run rules-only.
	require.Error(t, loadScriptErr(t, `auto_mode model gemma4-e4b`))
}

func TestAutoModeSettings(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `auto_mode max-tokens 2048
auto_mode timeout 30
auto_mode transcript-max-chars 8000
auto_mode max-consecutive-denials 5
auto_mode max-total-denials 40
auto_mode fail-open
auto_mode environment "prod deploys go through the release repo only"
auto_mode environment "the scratch bucket is disposable"
auto_mode prompt stage1 ./prompts/fast.tpl
auto_mode prompt stage2 ./prompts/slow.tpl`)

	section := result["auto_mode"].(map[string]any)
	require.Equal(t, float64(2048), section["max_tokens"])
	require.Equal(t, float64(30), section["timeout_seconds"])
	require.Equal(t, float64(8000), section["transcript_max_chars"])
	require.Equal(t, float64(5), section["max_consecutive_denials"])
	require.Equal(t, float64(40), section["max_total_denials"])
	require.Equal(t, true, section["fail_open"])
	require.Equal(t, []any{
		"prod deploys go through the release repo only",
		"the scratch bucket is disposable",
	}, section["environment"])
	require.Equal(t, "./prompts/fast.tpl", section["prompt_stage1_file"])
	require.Equal(t, "./prompts/slow.tpl", section["prompt_stage2_file"])
}

func TestAutoModeRejectsBadValues(t *testing.T) {
	t.Parallel()

	for _, script := range []string{
		`auto_mode max-tokens zero`,
		`auto_mode timeout 0`,
		`auto_mode prompt stage3 ./x.tpl`,
		`auto_mode nosuchsetting 1`,
	} {
		require.Error(t, loadScriptErr(t, script), script)
	}
}
