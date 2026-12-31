package dialog

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/stretchr/testify/require"
)

// TestPickersShowEmptyState verifies pickers show a padded message instead
// of a blank list area when there is nothing to list or nothing matches.
func TestPickersShowEmptyState(t *testing.T) {
	t.Parallel()

	t.Run("no sessions", func(t *testing.T) {
		t.Parallel()
		d := newSessionMouseDialog(t, nil, "")
		lines := drawFits(t, d, 100, 30)
		require.Contains(t, strings.Join(lines, "\n"), "│ No sessions yet.")
	})

	t.Run("sessions no match", func(t *testing.T) {
		t.Parallel()
		d := newSessionMouseDialog(t, []session.Session{{ID: "a", Title: "alpha"}}, "a")
		for _, r := range "zzzz" {
			d.HandleMsg(keyMsg(r))
		}
		lines := drawFits(t, d, 100, 30)
		require.Contains(t, strings.Join(lines, "\n"), "│ No matches.")
	})

	t.Run("channels none", func(t *testing.T) {
		t.Parallel()
		d := newTestChannels(t, nil)
		lines := drawFits(t, d, 100, 30)
		require.Contains(t, strings.Join(lines, "\n"), "│ No channels.")
	})

	t.Run("themes no match", func(t *testing.T) {
		t.Parallel()
		d := NewTheme(newPickerTestCommon())
		for _, r := range "zzzzqqq" {
			d.HandleMsg(keyMsg(r))
		}
		lines := drawFits(t, d, 100, 30)
		require.Contains(t, strings.Join(lines, "\n"), "│ No matches.")
	})
}

// TestRenderContextChromeHeight verifies ChromeHeight leaves exactly the
// room a body of any height needs to fill the rendered dialog.
func TestRenderContextChromeHeight(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	for _, gap := range []int{0, 1} {
		for _, withPart := range []bool{false, true} {
			rc := NewRenderContext(com.Styles, 40)
			rc.Title = "Title"
			rc.Gap = gap
			rc.Help = "help"
			if withPart {
				rc.AddPart("input")
			}
			chrome := rc.ChromeHeight()
			rc.AddPart("a\nb\nc")
			require.Equal(t, chrome+3, lipgloss.Height(rc.Render()), "gap=%d part=%v", gap, withPart)
		}
	}
}

// TestRenderPickerListNoRoom verifies a picker list with no room for rows
// renders nothing, that a single row left is spent on a list row rather
// than on the list's bottom margin, and that the empty state spans the
// list width.
func TestRenderPickerListNoRoom(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	l := list.NewFilterableList()
	view, _, h := renderPickerList(com.Styles, l, 40, 0, true, "Nothing.", nil)
	require.Empty(t, view)
	require.Zero(t, h)

	view, _, h = renderPickerList(com.Styles, l, 40, 1, true, "Nothing.", nil)
	require.Equal(t, 1, h)
	require.Equal(t, 1, lipgloss.Height(view))
	require.Contains(t, view, "Nothing.")

	view, w, h := renderPickerList(com.Styles, l, 40, 5, true, "Nothing.", nil)
	require.Equal(t, 40, w)
	require.Equal(t, 4, h)
	require.Contains(t, view, "Nothing.")
}
