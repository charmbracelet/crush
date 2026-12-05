package dialog

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPickerShortTerminalShowsOneRow verifies a picker with a single row
// left for its list spends it on a list row. Previously the list's bottom
// margin was charged against that row, so the whole list was dropped and
// the row left unused.
func TestPickerShortTerminalShowsOneRow(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", false, false, false, false, false, nil, nil)
	require.NoError(t, err)
	lines := drawFits(t, c, 60, 8)
	text := strings.Join(lines, "\n")
	require.Contains(t, text, "New Session", "a list row is shown:\n%s", text)
	require.Contains(t, lines[7], "╰", "the dialog uses every row:\n%s", text)
	require.Contains(t, text, "esc", "the help stays:\n%s", text)
}
