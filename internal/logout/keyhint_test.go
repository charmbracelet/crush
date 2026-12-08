package logout

import (
	"testing"

	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// The logout TUIs are started by their own command, so they have to pick up
// the tui.key_glyphs option the same way the main TUI does. Their default
// bindings spell no modifier, so the test lends each a cancel chord.
func TestLogoutTUIHintsFollowKeyGlyphsOption(t *testing.T) {
	t.Cleanup(func() { keyhint.Configure(nil) })

	tests := []struct {
		name   string
		glyphs bool
		cancel string
	}{
		{name: "on", glyphs: true, cancel: "⌃c cancel"},
		{name: "off", glyphs: false, cancel: "ctrl+c cancel"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			glyphs := tt.glyphs
			keyhint.Configure(&config.Config{Options: &config.Options{TUI: &config.TUIOptions{KeyGlyphs: &glyphs}}})

			cancel := key.NewBinding(key.WithKeys("ctrl+c", "esc"), key.WithHelp("ctrl+c", "cancel"))

			choose := newChooseModel("Log out of which platform?", []string{"hyper", "copilot"})
			choose.keymap.Cancel = cancel
			require.Contains(t, ansi.Strip(choose.content()), tt.cancel)

			confirm := newConfirmModel("Log out of hyper?")
			confirm.keymap.Cancel = cancel
			require.Contains(t, ansi.Strip(confirm.content()), tt.cancel)
		})
	}
}
