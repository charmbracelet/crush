//go:build darwin

package dialog

import (
	"testing"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestMacOSHintLabels pins the glyphs on the real darwin path: no option is
// set, so this is the platform default every other test relies on.
func TestMacOSHintLabels(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	item := NewCommandItem(&sty, "test", "Test", "ctrl+p", nil)
	require.Equal(t, "⌃p", item.InfoText())
	require.Equal(t, "ctrl+p", item.Shortcut())
	require.Contains(t, ansi.Strip(item.Render(120)), "⌃p")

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
	got := ansi.Strip(shortHelpLine(&h, bindings, 120))
	require.Contains(t, got, "⌃p commands")
	require.Contains(t, got, "⌃⇧v paste text")
	require.Contains(t, got, "⌥enter submit")
	require.Contains(t, got, "⇧tab mode")
}
