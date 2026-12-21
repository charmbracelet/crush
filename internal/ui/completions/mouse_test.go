package completions

import (
	"fmt"
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// newPopup returns an open popup listing n files, drawn once so that its
// scroll is settled as on screen.
func newPopup(t *testing.T, n int) *Completions {
	t.Helper()
	files := make([]FileCompletionValue, n)
	for i := range files {
		files[i] = FileCompletionValue{Path: fmt.Sprintf("file%02d.go", i)}
	}
	c := New(lipgloss.NewStyle(), lipgloss.NewStyle(), lipgloss.NewStyle())
	c.SetItems(files, nil)
	c.Render()
	return c
}

func TestPointerPicksTheItemUnderIt(t *testing.T) {
	t.Parallel()

	c := newPopup(t, 30)
	_, h := c.Size()
	require.Equal(t, maxHeight, h)
	require.True(t, c.Hover(0, 0), "moving onto an item lights it")
	require.Equal(t, image.Rect(0, 0, c.width, 1), c.HoverRect())
	require.Equal(t, 0, c.list.Selected(), "and leaves the selection to the keys")
	require.False(t, c.Hover(1, 0), "moving along the item changes nothing")
	require.True(t, c.Hover(c.width, 0), "on the scrollbar, no item lights")
	require.Empty(t, c.HoverRect())

	c.Press(2, 1)
	msg, _ := c.Release(tea.MouseLeft, 2, 1)
	require.Equal(t, SelectionMsg[FileCompletionValue]{Value: FileCompletionValue{Path: "file08.go"}}, msg)
	require.False(t, c.IsOpen(), "a click picks the item as enter does")
}

func TestScrollbarLightsAndDrags(t *testing.T) {
	t.Parallel()

	s := styles.CharmtonePantera()
	c := newPopup(t, 30)
	w, h := c.Size()
	require.Equal(t, c.width+1, w, "the scrollbar takes a column beside the items")
	bar := w - 1
	require.Equal(t, 20, c.top(), "the first item shows, at the bottom")
	require.NotContains(t, c.Scrollbar(&s), styles.ScrollbarLit)

	// The thumb is at the bottom, beside the first items.
	require.True(t, c.Hover(bar-1, h-1))
	require.NotEmpty(t, c.HoverRect(), "beside a thumb the pointer is not on, the item lights")
	require.True(t, c.Hover(bar, h-1))
	require.False(t, c.Hover(bar-1, h-1), "the lit thumb's grip keeps it lit and lights no item")
	require.Empty(t, c.HoverRect())
	c.Press(bar-1, h-1)
	require.True(t, c.Drag(h-1), "a press on the grip grabs the thumb")
	_, held := c.Release(tea.MouseLeft, bar-1, h-1)
	require.True(t, held)
	require.Equal(t, 20, c.top(), "grabbing the thumb does not move it")
	require.True(t, c.Hover(-1, -1), "leaving the bar puts it out")

	require.True(t, c.Hover(bar, 0))
	require.Contains(t, c.Scrollbar(&s), styles.ScrollbarLit, "the thumb lights while the pointer is on the bar")
	require.Equal(t, 0, c.list.Selected(), "the scrollbar selects nothing")

	c.Press(bar, 0)
	require.Equal(t, 0, c.top(), "a press on the track brings the thumb there")
	require.Equal(t, 29, c.itemAt(0, 0))
	require.True(t, c.Drag(h-1))
	require.Equal(t, 20, c.top(), "dragging the thumb to the end shows the end")
	_, held = c.Release(tea.MouseLeft, bar, h-1)
	require.True(t, held)
	require.False(t, c.Drag(0), "the release ends the drag")

	c.Close()
	require.False(t, c.Hover(-1, -1), "closing puts the bar out")
}

func TestKeysPutOutTheHover(t *testing.T) {
	t.Parallel()

	c := newPopup(t, 30)
	require.True(t, c.Hover(0, 0))
	c.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Empty(t, c.HoverRect(), "a key puts out the row the pointer lit")
	require.True(t, c.Hover(1, 0), "until the pointer moves again")
}

func TestWheelOnlyScrolls(t *testing.T) {
	t.Parallel()

	c := newPopup(t, 30)
	c.Scroll(-3)
	require.Equal(t, 17, c.top())
	require.Equal(t, 0, c.list.Selected(), "the selection stays, even out of view")
	c.Scroll(100)
	require.Equal(t, 20, c.top())
	require.Equal(t, 0, c.list.Selected())
}

func TestShortListHasNoScrollbar(t *testing.T) {
	t.Parallel()

	s := styles.CharmtonePantera()
	c := newPopup(t, 5)
	w, h := c.Size()
	require.Equal(t, c.width, w)
	require.Equal(t, 5, h)
	require.Empty(t, c.Scrollbar(&s))
	require.Equal(t, 4, c.itemAt(0, 0))
	c.Scroll(3)
	require.Equal(t, 4, c.itemAt(0, 0))
	require.Equal(t, -1, c.itemAt(w, 0), "nothing is beside the items")
}
