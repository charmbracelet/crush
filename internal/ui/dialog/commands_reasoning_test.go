package dialog

import (
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

type reasoningPaletteWorkspace struct {
	workspace.Workspace
	cfg *config.Config
}

func (w *reasoningPaletteWorkspace) Config() *config.Config { return w.cfg }

// newReasoningPaletteCommon builds a common whose coder model exposes
// provider-declared reasoning effort levels.
func newReasoningPaletteCommon() *common.Common {
	sty := styles.CharmtonePantera()
	providers := csync.NewMap[string, config.ProviderConfig]()
	providers.Set("openai", config.ProviderConfig{
		ID: "openai",
		Models: []catwalk.Model{{
			ID: "gpt-reasoning",
			Reasoning: catwalk.Reasoning{
				Thinking:           catwalk.ThinkingToggleable,
				EffortLevels:       catwalk.NewEffortLevels("low", "medium", "high"),
				DefaultEffortLevel: "medium",
			},
		}},
	})
	cfg := &config.Config{
		Providers: providers,
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Provider: "openai", Model: "gpt-reasoning"},
		},
		Agents: map[string]config.Agent{
			config.AgentCoder: {ID: config.AgentCoder, Model: config.SelectedModelTypeLarge},
		},
		Options: &config.Options{TUI: &config.TUIOptions{}},
	}
	return &common.Common{
		Styles:    &sty,
		Workspace: &reasoningPaletteWorkspace{cfg: cfg},
	}
}

// TestCommandsEffortsAliasSelectsReasoningPicker verifies /efforts filters
// straight to the reasoning effort command and that the row states the
// provider's current effort level.
func TestCommandsEffortsAliasSelectsReasoningPicker(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newReasoningPaletteCommon(), "", permission.PermissionModeNormal, true, false, false, nil, nil)
	require.NoError(t, err)

	item := findCommand(c, "select_reasoning_effort")
	require.NotNil(t, item)
	require.Equal(t, "Medium", item.InfoText(), "the row shows the current effort")

	c.list.SetFilter("efforts")
	items := c.list.FilteredItems()
	require.NotEmpty(t, items)
	first, ok := items[0].(*CommandItem)
	require.True(t, ok)
	require.Equal(t, "select_reasoning_effort", first.ID())
}
