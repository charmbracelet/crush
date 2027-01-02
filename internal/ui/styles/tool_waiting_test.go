package styles

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// In every theme, a call waiting for permission takes the attention colour
// for both its dot and its status line, so it does not read as idle among
// the calls around it.
func TestToolWaitingUsesAttention(t *testing.T) {
	t.Parallel()

	for _, name := range BuiltinThemeNames() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := builtinThemes[name]()
			s := quickStyle(opts)
			if override, ok := builtinThemeOverrides[name]; ok {
				s = override(s)
			}
			attention := colorToHex(opts.attention)
			require.Equal(t, attention, colorToHex(s.Tool.IconWaiting.GetForeground()), "the dot")
			require.Equal(t, attention, colorToHex(s.Tool.StateWaiting.GetForeground()), "the status line")
			require.NotEqual(t, attention, colorToHex(s.Tool.IconPending.GetForeground()), "not the dot of a running call")
		})
	}
}
