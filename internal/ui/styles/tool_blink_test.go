package styles

import (
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/require"
)

// In every theme the hollow dot of a running call takes the colour and the
// width of the filled one, so a header does not shift when it blinks.
func TestToolPendingBlinkMatchesPending(t *testing.T) {
	t.Parallel()

	for _, name := range BuiltinThemeNames() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, err := LoadTheme(name)
			require.NoError(t, err)
			require.Equal(t, s.Tool.IconPending.GetForeground(), s.Tool.IconPendingBlink.GetForeground())
			require.Equal(t, lipgloss.Width(s.Tool.IconPending.Render()), lipgloss.Width(s.Tool.IconPendingBlink.Render()))
		})
	}
}
