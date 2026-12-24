package login

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// The sign-in TUI is started by its own command, so it has to pick up the
// tui.key_glyphs option the same way the main TUI does.
func TestAuthTUIHintsFollowKeyGlyphsOption(t *testing.T) {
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

			m := newAuthModel(PlatformHyper, func() flow { return fakeCodeEntryFlow{} })

			require.Contains(t, ansi.Strip(m.content()), tt.cancel)
		})
	}
}
