package styles

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMurasakiIsTheDefaultTheme pins the empty-config fallback: an
// unset or unknown theme resolves to Murasaki Ink, not Charmtone.
func TestMurasakiIsTheDefaultTheme(t *testing.T) {
	setTestThemeDirs(t, []string{t.TempDir()})

	fallback, err := LoadTheme("")
	require.NoError(t, err)
	explicit, err := LoadTheme("murasaki-ink")
	require.NoError(t, err)

	require.Equal(t, rgbHex(explicit.FirstScreen.Surface.GetBackground()), rgbHex(fallback.FirstScreen.Surface.GetBackground()))
	require.Equal(t, "#1e1c1a", rgbHex(fallback.FirstScreen.Surface.GetBackground()), "warm charcoal surface")
	require.Equal(t, "#a898ee", rgbHex(fallback.FirstScreen.Dot.GetForeground()), "the ensō wears the violet seal")

	fromConfig := ThemeFromConfig("")
	require.Equal(t, rgbHex(explicit.FirstScreen.Dot.GetForeground()), rgbHex(fromConfig.FirstScreen.Dot.GetForeground()))
}

// TestMurasakiInkLightIsWashiPaper checks the light sibling paints
// paper, wears sumi ink, and keeps the selection a muted fill.
func TestMurasakiInkLightIsWashiPaper(t *testing.T) {
	setTestThemeDirs(t, []string{t.TempDir()})

	s, err := LoadTheme("murasaki-ink-light")
	require.NoError(t, err)

	require.Equal(t, "#f3efe6", rgbHex(s.Dialog.View.GetBackground()), "washi paper ground")
	require.Equal(t, "#2a2622", rgbHex(s.Messages.UserBlurred.GetForeground()), "sumi ink")
	require.Equal(t, "#d5ccbb", rgbHex(s.Messages.UserBlurred.GetBorderLeftForeground()), "the user rail is a hairline when blurred")
	require.Equal(t, "#6a4bc0", rgbHex(s.FirstScreen.Dot.GetForeground()), "the seal is deepened for paper")
	require.Equal(t, "#e3daf9", rgbHex(s.Dialog.SelectedItem.GetBackground()), "selection is a muted fill, not a band")
}

// TestHelpBarMatchesHomeTwoTone pins the shared footer grammar: a
// lighter key in ink-2 and a dimmer verb in ink-3, on every theme.
func TestHelpBarMatchesHomeTwoTone(t *testing.T) {
	setTestThemeDirs(t, []string{t.TempDir()})

	for _, name := range []string{"murasaki-ink", "murasaki-ink-light"} {
		s, err := LoadTheme(name)
		require.NoError(t, err)
		require.Equal(t, rgbHex(s.Help.ShortKey.GetForeground()), rgbHex(s.FirstScreen.HintKey.GetForeground()), "%s: key tone", name)
		require.Equal(t, rgbHex(s.Help.ShortDesc.GetForeground()), rgbHex(s.FirstScreen.HintText.GetForeground()), "%s: verb tone", name)
	}
}
