package shellconfig

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func loadScript(t *testing.T, script string) map[string]any {
	t.Helper()
	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(script))
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))
	return result
}

func TestModelAdd(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add openai --api-key k
model add openai/gpt-5.6-sol --name "GPT 5.6 Sol" --context-window 200000 --can-reason true`)

	providers := result["providers"].(map[string]any)
	openai := providers["openai"].(map[string]any)
	models := openai["models"].([]any)
	require.Len(t, models, 1)
	m := models[0].(map[string]any)
	require.Equal(t, "gpt-5.6-sol", m["id"])
	require.Equal(t, "GPT 5.6 Sol", m["name"])
	require.Equal(t, float64(200000), m["context_window"])
	require.Equal(t, "toggleable", m["reasoning"].(map[string]any)["thinking"])
}

func TestModelAddReasoningLevels(t *testing.T) {
	t.Parallel()

	// A family that sells one model per tier collapses into a single entry
	// with the tiers behind the reasoning selector.
	result := loadScript(t, `provider add gemini-sub --api-key k
model add gemini-sub/flash --name "Flash" --thinking toggleable \
  --reasoning-level low --reasoning-level medium --reasoning-level high \
  --reasoning-effort medium`)

	model := result["providers"].(map[string]any)["gemini-sub"].(map[string]any)["models"].([]any)[0].(map[string]any)
	reasoning := model["reasoning"].(map[string]any)
	levels := reasoning["effort_levels"].([]any)
	require.Len(t, levels, 3)
	require.Equal(t, map[string]any{"value": "low", "display": "Low"}, levels[0])
	require.Equal(t, map[string]any{"value": "high", "display": "High"}, levels[2])
	require.Equal(t, "medium", reasoning["default_effort_level"])
}

// TestModelAddReplacesDuplicateID verifies that re-adding a model id updates
// the existing entry in place rather than appending a duplicate, matching the
// update-in-place behavior of `provider add` and `lsp add`.
func TestModelAddReplacesDuplicateID(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add openai --api-key k
model add openai/gpt-x --name "first"
model add openai/gpt-x --name "second"`)

	models := result["providers"].(map[string]any)["openai"].(map[string]any)["models"].([]any)
	require.Len(t, models, 1, "re-adding a model id must not create a duplicate")
	require.Equal(t, "second", models[0].(map[string]any)["name"])
}

func TestModelAddPricingFlags(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add anthropic --api-key k
model add anthropic/claude-x --price-input 3 --price-output 15 --price-cache-create 3.75 --price-cache-hit 0.3`)

	model := result["providers"].(map[string]any)["anthropic"].(map[string]any)["models"].([]any)[0].(map[string]any)
	pricing := model["pricing"].(map[string]any)
	require.Equal(t, 3.0, pricing["input"])
	require.Equal(t, 15.0, pricing["output"])
	require.Equal(t, 3.75, pricing["cache_create"])
	require.Equal(t, 0.3, pricing["cache_hit"])
}

func TestModelAddDropsLegacyPricingFlags(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	jsonBytes, err := LoadShellConfig(t.Context(), path, []byte(`provider add openai --api-key k
model add openai/gpt-x --cost-per-1m-in 1`))
	require.NoError(t, err, "unknown legacy flags drop the line instead of failing")

	var result map[string]any
	require.NoError(t, json.Unmarshal(jsonBytes, &result))
	openai := result["providers"].(map[string]any)["openai"].(map[string]any)
	require.Empty(t, openai["models"], "the dropped model add must leave no entry")
}

func TestModelSelectRejectsInvalidTopP(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte(`model large openai/gpt-x --top-p 1.5`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "between 0 and 1")
}

func TestModelSelectRejectsNonObjectProviderOptions(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte(`model large openai/gpt-x --provider-options '[]'`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "expects a JSON object")
}

func TestModelAddUnknownProvider(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte(`model add openai/gpt-5.6-sol --name "x"`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "does not exist")
}

func TestModelAddNoSlash(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte(`provider add openai --api-key k
model add gpt-5.6-sol --name "x"`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "<provider>/<id>")
}

func TestModelAddSlashInID(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add openrouter --api-key k
model add openrouter/anthropic/claude --name "Claude via OR"`)

	providers := result["providers"].(map[string]any)
	models := providers["openrouter"].(map[string]any)["models"].([]any)
	require.Equal(t, "anthropic/claude", models[0].(map[string]any)["id"])
}

func TestModelUnset(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add openai --api-key k
model add openai/a --name "A"
model add openai/b --name "B"
model remove openai/a`)

	models := result["providers"].(map[string]any)["openai"].(map[string]any)["models"].([]any)
	require.Len(t, models, 1)
	require.Equal(t, "b", models[0].(map[string]any)["id"])
}

func TestModelLargeSmall(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `model large openai/gpt-4o --think
model small anthropic/claude-3-5-haiku`)

	models := result["models"].(map[string]any)
	large := models["large"].(map[string]any)
	require.Equal(t, "openai", large["provider"])
	require.Equal(t, "gpt-4o", large["model"])
	require.Equal(t, true, large["think"])

	small := models["small"].(map[string]any)
	require.Equal(t, "anthropic", small["provider"])
	require.Equal(t, "claude-3-5-haiku", small["model"])
}

// TestModelLargePrint verifies that `model large` with no argument prints the
// current selection, capturable via command substitution.
func TestModelLargePrint(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `model large openai/gpt-4o
option data-directory "$(model large)"`)

	require.Equal(t, "openai/gpt-4o", result["options"].(map[string]any)["data_directory"])
}

func TestProviderUnset(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add openai --api-key k
provider add anthropic --api-key k
provider remove openai`)

	providers := result["providers"].(map[string]any)
	require.NotContains(t, providers, "openai")
	require.Contains(t, providers, "anthropic")
}

func TestProviderAWSAuthRefresh(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add bedrock --aws-auth-refresh "aws sso login --profile work"`)

	bedrock := result["providers"].(map[string]any)["bedrock"].(map[string]any)
	require.Equal(t, "aws sso login --profile work", bedrock["aws_auth_refresh"])
}

// TestRemoveRmAlias verifies that "rm" works as an alias for "remove" on both
// provider and model.
func TestRemoveRmAlias(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `provider add openai --api-key k
provider add anthropic --api-key k
model add openai/a --name "A"
model add openai/b --name "B"
model rm openai/a
provider rm anthropic`)

	providers := result["providers"].(map[string]any)
	require.NotContains(t, providers, "anthropic")
	models := providers["openai"].(map[string]any)["models"].([]any)
	require.Len(t, models, 1)
	require.Equal(t, "b", models[0].(map[string]any)["id"])
}
