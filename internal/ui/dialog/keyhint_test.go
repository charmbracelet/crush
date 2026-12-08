package dialog

import (
	"testing"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestCommandItemInfoTextUsesPlatformLabel(t *testing.T) {
	item := NewCommandItem(nil, "test", "Test", "ctrl+p", nil)

	require.Equal(t, "ctrl+p", item.Shortcut(),
		"key matching must keep the raw shortcut")
	require.Equal(t, keyhint.Label("ctrl+p"), item.InfoText())
}

func TestCommandItemRenderUsesPlatformLabel(t *testing.T) {
	sty := styles.CharmtonePantera()
	item := NewCommandItem(&sty, "test", "Test", "ctrl+p", nil)

	got := ansi.Strip(item.Render(120))
	require.Contains(t, got, keyhint.Label("ctrl+p"))
}

func TestShortHelpLineUsesPlatformLabel(t *testing.T) {
	h := help.New()
	bindings := []key.Binding{
		key.NewBinding(
			key.WithKeys("ctrl+p"),
			key.WithHelp("ctrl+p", "commands"),
		),
	}

	got := ansi.Strip(shortHelpLine(&h, bindings, 80))
	require.Contains(t, got, keyhint.Label("ctrl+p"))
}

func TestQuitHintUsesPlatformLabel(t *testing.T) {
	q := newTestQuit()
	scr := drawQuit(t, q)

	require.Contains(t, ansi.Strip(scr.Render()), keyhint.Label("press ctrl+c twice."))
}

// The tui.key_glyphs option overrides the platform default, so every hint
// surface in the package has to follow it. The test sets the option in both
// directions so the glyph path runs on whatever platform executes it.
func TestHintLabelsFollowKeyGlyphsOption(t *testing.T) {
	t.Cleanup(func() { keyhint.Configure(nil) })

	tests := []struct {
		name      string
		glyphs    bool
		chords    []string
		quitHint  string
		otherForm string
	}{
		{
			name:      "on",
			glyphs:    true,
			chords:    []string{"⌃⇧v", "⌥enter", "⇧tab"},
			quitHint:  "press ⌃c twice.",
			otherForm: "ctrl+shift+v",
		},
		{
			name:      "off",
			glyphs:    false,
			chords:    []string{"ctrl+shift+v", "alt+enter", "shift+tab"},
			quitHint:  "press ctrl+c twice.",
			otherForm: "⌃⇧v",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			glyphs := tt.glyphs
			keyhint.Configure(&config.Config{Options: &config.Options{TUI: &config.TUIOptions{KeyGlyphs: &glyphs}}})

			sty := styles.CharmtonePantera()
			item := NewCommandItem(&sty, "test", "Test", "ctrl+shift+v", nil)
			require.Equal(t, "ctrl+shift+v", item.Shortcut(), "the raw shortcut never changes")
			require.Equal(t, tt.chords[0], item.InfoText())
			rendered := ansi.Strip(item.Render(120))
			require.Contains(t, rendered, tt.chords[0])
			require.NotContains(t, rendered, tt.otherForm)

			h := help.New()
			bindings := []key.Binding{
				key.NewBinding(key.WithKeys("ctrl+shift+v"), key.WithHelp("ctrl+shift+v", "paste text")),
				key.NewBinding(key.WithKeys("alt+enter"), key.WithHelp("alt+enter", "submit")),
				key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "mode")),
			}
			line := ansi.Strip(shortHelpLine(&h, bindings, 120))
			for i, desc := range []string{"paste text", "submit", "mode"} {
				require.Contains(t, line, tt.chords[i]+" "+desc)
			}

			require.Contains(t, ansi.Strip(drawQuit(t, newTestQuit()).Render()), tt.quitHint)
		})
	}
}
