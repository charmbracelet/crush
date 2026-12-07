package dialog

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

type reasoningTestWorkspace struct {
	workspace.Workspace
	cfg *config.Config
}

func (w *reasoningTestWorkspace) Config() *config.Config { return w.cfg }

func reasoningTestCommon(t *testing.T, models map[config.SelectedModelType]config.SelectedModel) *common.Common {
	t.Helper()

	sty := styles.CharmtonePantera()
	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("openai", config.ProviderConfig{
		ID: "openai",
		Models: []catwalk.Model{
			{
				ID: "large-model",
				Reasoning: catwalk.Reasoning{
					Thinking:           catwalk.ThinkingToggleable,
					EffortLevels:       catwalk.NewEffortLevels("low", "medium", "high"),
					DefaultEffortLevel: "medium",
				},
			},
			{
				ID: "small-model",
				Reasoning: catwalk.Reasoning{
					Thinking:           catwalk.ThinkingToggleable,
					EffortLevels:       catwalk.NewEffortLevels("minimal", "low"),
					DefaultEffortLevel: "minimal",
				},
			},
			{ID: "plain-model"},
		},
	})
	cfg := &config.Config{
		Providers: providers,
		Models:    models,
	}
	return &common.Common{
		Styles:    &sty,
		Workspace: &reasoningTestWorkspace{cfg: cfg},
	}
}

func TestResolveEffort(t *testing.T) {
	t.Parallel()

	levels := catwalk.NewEffortLevels("low", "medium", "high")

	tests := []struct {
		name       string
		levels     []catwalk.EffortLevel
		candidates []string
		want       string
	}{
		{name: "no levels", levels: nil, candidates: []string{"high"}, want: ""},
		{name: "first candidate wins", levels: levels, candidates: []string{"high", "low"}, want: "high"},
		{name: "skips empty", levels: levels, candidates: []string{"", "medium"}, want: "medium"},
		{name: "skips unsupported", levels: levels, candidates: []string{"made-up", "low"}, want: "low"},
		{name: "all unsupported falls back to first declared", levels: levels, candidates: []string{"made-up", "also-made-up"}, want: "low"},
		{name: "no candidates falls back to first declared", levels: levels, want: "low"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, resolveEffort(tt.levels, tt.candidates...))
		})
	}
}

func TestNewReasoningTargetsModelType(t *testing.T) {
	t.Parallel()

	com := reasoningTestCommon(t, map[config.SelectedModelType]config.SelectedModel{
		config.SelectedModelTypeLarge: {Provider: "openai", Model: "large-model", ReasoningEffort: "high"},
		config.SelectedModelTypeSmall: {Provider: "openai", Model: "small-model", ReasoningEffort: "low"},
	})

	r, err := NewReasoning(com, config.SelectedModelTypeSmall, "")
	require.NoError(t, err)

	items := r.list.Items()
	require.Len(t, items, 2, "small model declares two levels")

	var efforts []string
	for _, item := range items {
		ri, ok := item.(*ReasoningItem)
		require.True(t, ok)
		efforts = append(efforts, ri.effort)
		if ri.effort == "low" {
			require.True(t, ri.isCurrent, "configured effort should be marked")
		}
	}
	require.Equal(t, []string{"minimal", "low"}, efforts)
}

func TestNewReasoningPrefersDeclaredLevelOnly(t *testing.T) {
	t.Parallel()

	com := reasoningTestCommon(t, map[config.SelectedModelType]config.SelectedModel{
		config.SelectedModelTypeLarge: {Provider: "openai", Model: "large-model"},
	})

	r, err := NewReasoning(com, config.SelectedModelTypeLarge, "made-up")
	require.NoError(t, err)

	items := r.list.Items()
	require.Len(t, items, 3)

	// The bogus preferred value is ignored; the declared default is marked.
	for _, item := range items {
		ri, ok := item.(*ReasoningItem)
		require.True(t, ok)
		if ri.effort == "medium" {
			require.True(t, ri.isCurrent)
		} else {
			require.False(t, ri.isCurrent)
		}
	}

	r, err = NewReasoning(com, config.SelectedModelTypeLarge, "high")
	require.NoError(t, err)
	for _, item := range r.list.Items() {
		ri, ok := item.(*ReasoningItem)
		require.True(t, ok)
		require.Equal(t, ri.effort == "high", ri.isCurrent)
	}
}

func TestModelItemSelectedModelUsesDeclaredEffort(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	prov := catwalk.Provider{ID: "openai"}

	withDefault := catwalk.Model{
		ID: "with-default",
		Reasoning: catwalk.Reasoning{
			Thinking:           catwalk.ThinkingToggleable,
			EffortLevels:       catwalk.NewEffortLevels("low", "high"),
			DefaultEffortLevel: "high",
		},
	}
	require.Equal(t, "high", NewModelItem(&sty, prov, withDefault, ModelTypeLarge, false).SelectedModel().ReasoningEffort)

	bogusDefault := catwalk.Model{
		ID: "bogus-default",
		Reasoning: catwalk.Reasoning{
			Thinking:           catwalk.ThinkingToggleable,
			EffortLevels:       catwalk.NewEffortLevels("low", "high"),
			DefaultEffortLevel: "made-up",
		},
	}
	require.Equal(t, "low", NewModelItem(&sty, prov, bogusDefault, ModelTypeLarge, false).SelectedModel().ReasoningEffort, "unsupported default must fall back to a declared level")

	noLevels := catwalk.Model{
		ID:        "no-levels",
		Reasoning: catwalk.Reasoning{Thinking: catwalk.ThinkingToggleable},
	}
	require.Empty(t, NewModelItem(&sty, prov, noLevels, ModelTypeLarge, false).SelectedModel().ReasoningEffort, "no levels means no effort")
}
