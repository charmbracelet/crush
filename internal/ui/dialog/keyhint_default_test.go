package dialog

import (
	"testing"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestDefaultHintLabels pins the spelled-out chords on every platform: no
// option is set, so this is the default every other test relies on.
func TestDefaultHintLabels(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	item := NewCommandItem(&sty, "test", "Test", "ctrl+p", nil)
	require.Equal(t, "ctrl+p", item.InfoText())
	require.Contains(t, ansi.Strip(item.Render(120)), "ctrl+p")

	h := help.New()
	bindings := []key.Binding{
		key.NewBinding(
			key.WithKeys("ctrl+p"),
			key.WithHelp("ctrl+p", "commands"),
		),
		key.NewBinding(
			key.WithKeys("ctrl+shift+v"),
			key.WithHelp("ctrl+shift+v", "paste text"),
		),
		key.NewBinding(
			key.WithKeys("alt+enter"),
			key.WithHelp("alt+enter", "submit"),
		),
		key.NewBinding(
			key.WithKeys("shift+tab"),
			key.WithHelp("shift+tab", "mode"),
		),
	}
	got := ansi.Strip(keyhint.ShortHelpLine(&h, bindings, 120))
	require.Contains(t, got, "ctrl+p commands")
	require.Contains(t, got, "ctrl+shift+v paste text")
	require.Contains(t, got, "alt+enter submit")
	require.Contains(t, got, "shift+tab mode")
}
