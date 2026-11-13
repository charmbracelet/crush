package completions

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func mouseCompletions(paths ...string) *Completions {
	c := New(lipgloss.NewStyle(), lipgloss.NewStyle().Bold(true), lipgloss.NewStyle())
	files := make([]FileCompletionValue, len(paths))
	for i, path := range paths {
		files[i] = FileCompletionValue{Path: path}
	}
	c.SetItems(files, nil)
	return c
}

func TestMouseRowsMatchRenderedOutput(t *testing.T) {
	t.Parallel()
	for _, paths := range [][]string{
		{"alpha", "beta", "gamma"},
		{"alpha\nALPHA", "beta", "gamma\nGAMMA"},
	} {
		t.Run(strings.Join(paths, ","), func(t *testing.T) {
			t.Parallel()
			c := mouseCompletions(paths...)
			c.SetSize(30, 4)
			rows := strings.Split(ansi.Strip(c.Render()), "\n")
			for y, row := range rows {
				c.Render()
				msg, handled := c.HandleClick(tea.MouseLeft, 1, y)
				require.True(t, handled)
				selection, ok := msg.(SelectionMsg[FileCompletionValue])
				require.True(t, ok)
				require.Contains(t, strings.Split(selection.Value.Path, "\n"), strings.TrimSpace(row))
				require.False(t, selection.KeepOpen)
				require.False(t, c.IsOpen())
				c.open = true
			}
		})
	}
}

func TestWheelOnlyScrollsViewport(t *testing.T) {
	t.Parallel()
	paths := make([]string, 20)
	for i := range paths {
		paths[i] = fmt.Sprintf("file-%02d", i)
	}
	c := mouseCompletions(paths...)
	before := ansi.Strip(c.Render())
	c.HandleWheel(-3)
	after := ansi.Strip(c.Render())
	require.NotEqual(t, before, after)
	require.Contains(t, after, "file-12")
	c.HandleWheel(3)
	require.Equal(t, before, ansi.Strip(c.Render()))
	msg, handled := c.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, handled)
	selection, ok := msg.(SelectionMsg[FileCompletionValue])
	require.True(t, ok)
	require.Equal(t, "file-00", selection.Value.Path, "the wheel never moves the selection")
}

func TestMouseResizeClippingAndRestoration(t *testing.T) {
	t.Parallel()
	c := mouseCompletions("alpha", "beta", "gamma")
	width, height := c.Size()
	c.SetSize(4, 1)
	clipped := ansi.Strip(c.Render())
	require.LessOrEqual(t, ansi.StringWidth(clipped), 4)
	require.NotContains(t, clipped, "\n")
	c.SetSize(100, 10)
	actualWidth, actualHeight := c.Size()
	require.Equal(t, width, actualWidth)
	require.Equal(t, height, actualHeight)
	require.Equal(t, "gamma", strings.TrimSpace(strings.Split(ansi.Strip(c.Render()), "\n")[0]))
}
