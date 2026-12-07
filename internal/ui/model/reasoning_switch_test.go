package model

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

// newReasoningSwitchUI builds a UI whose test provider declares two
// effort-capable models and one plain model.
func newReasoningSwitchUI(t *testing.T) (*UI, *testWorkspace) {
	t.Helper()

	u, ws := newPlanUI(t, "sess-1")

	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("test", config.ProviderConfig{
		ID: "test",
		Models: []catwalk.Model{
			{
				ID: "reasoner",
				Reasoning: catwalk.Reasoning{
					Thinking:           catwalk.ThinkingToggleable,
					EffortLevels:       catwalk.NewEffortLevels("low", "medium", "high"),
					DefaultEffortLevel: "medium",
				},
			},
			{
				ID: "other-reasoner",
				Reasoning: catwalk.Reasoning{
					Thinking:           catwalk.ThinkingToggleable,
					EffortLevels:       catwalk.NewEffortLevels("minimal", "low"),
					DefaultEffortLevel: "minimal",
				},
			},
			{ID: "plain"},
		},
	})

	ws.cfg = &config.Config{
		Providers: providers,
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Provider: "test", Model: "reasoner", ReasoningEffort: "medium"},
			config.SelectedModelTypeSmall: {Provider: "test", Model: "reasoner", ReasoningEffort: "medium"},
		},
		Agents:  map[string]config.Agent{config.AgentCoder: {ID: config.AgentCoder, Model: config.SelectedModelTypeLarge}},
		Options: &config.Options{},
	}

	u.state = uiChat
	u.userThemeSelected = true
	u.lastReasoningEffort = map[config.SelectedModelType]string{
		config.SelectedModelTypeLarge: "high",
		config.SelectedModelTypeSmall: "low",
	}

	return u, ws
}

func selectTestModel(u *UI, modelType config.SelectedModelType, model string) {
	u.handleSelectModel(dialog.ActionSelectModel{
		Provider:  catwalk.Provider{ID: "test", Name: "Test"},
		Model:     config.SelectedModel{Provider: "test", Model: model},
		ModelType: modelType,
	})
}

func TestHandleSelectModelPromptsForEffort(t *testing.T) {
	t.Parallel()

	u, ws := newReasoningSwitchUI(t)
	selectTestModel(u, config.SelectedModelTypeLarge, "reasoner")

	require.True(t, u.dialog.ContainsDialog(dialog.ReasoningID), "an effort-capable switch opens the picker")
	require.Equal(t, "high", ws.cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort,
		"the remembered effort is carried when the new model declares it")

	rd, ok := u.dialog.Dialog(dialog.ReasoningID).(*dialog.Reasoning)
	require.True(t, ok)
	require.Equal(t, config.SelectedModelTypeLarge, rd.ModelType())
}

func TestHandleSelectModelPromptsForSmallModelType(t *testing.T) {
	t.Parallel()

	u, ws := newReasoningSwitchUI(t)
	selectTestModel(u, config.SelectedModelTypeSmall, "other-reasoner")

	require.True(t, u.dialog.ContainsDialog(dialog.ReasoningID))
	require.Equal(t, "low", ws.cfg.Models[config.SelectedModelTypeSmall].ReasoningEffort,
		"the small model's remembered effort is carried")
	require.Equal(t, "medium", ws.cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort,
		"selecting the small model leaves the large model alone")

	rd, ok := u.dialog.Dialog(dialog.ReasoningID).(*dialog.Reasoning)
	require.True(t, ok)
	require.Equal(t, config.SelectedModelTypeSmall, rd.ModelType())
}

func TestHandleSelectModelFallsBackWhenEffortUnsupported(t *testing.T) {
	t.Parallel()

	u, ws := newReasoningSwitchUI(t)
	selectTestModel(u, config.SelectedModelTypeLarge, "other-reasoner")

	require.True(t, u.dialog.ContainsDialog(dialog.ReasoningID))
	require.Equal(t, "minimal", ws.cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort,
		"an unsupported remembered effort falls back to the new model's declared default")
}

func TestHandleSelectModelSkipsPromptForPlainModel(t *testing.T) {
	t.Parallel()

	u, ws := newReasoningSwitchUI(t)
	selectTestModel(u, config.SelectedModelTypeLarge, "plain")

	require.False(t, u.dialog.ContainsDialog(dialog.ReasoningID), "a model without levels must not prompt")
	require.Empty(t, ws.cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort,
		"a stale effort is cleared when switching to a model without levels")
}

func TestHandleSelectModelSkipsPromptDuringOnboarding(t *testing.T) {
	t.Parallel()

	u, ws := newReasoningSwitchUI(t)
	u.state = uiOnboarding
	selectTestModel(u, config.SelectedModelTypeLarge, "reasoner")

	require.False(t, u.dialog.ContainsDialog(dialog.ReasoningID), "onboarding must not be interrupted")
	require.Equal(t, "high", ws.cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort,
		"the effective effort is still applied")
}

func TestHandleSelectModelKeepsEffortAfterDismiss(t *testing.T) {
	t.Parallel()

	u, ws := newReasoningSwitchUI(t)
	selectTestModel(u, config.SelectedModelTypeLarge, "reasoner")
	require.True(t, u.dialog.ContainsDialog(dialog.ReasoningID))

	u.dialog.CloseDialog(dialog.ReasoningID)
	require.Equal(t, "high", ws.cfg.Models[config.SelectedModelTypeLarge].ReasoningEffort,
		"dismissing the picker keeps the applied effort")
}
