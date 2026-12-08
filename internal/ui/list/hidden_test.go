package list

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// lineItem renders a fixed block of text.
type lineItem struct {
	*Versioned
	text string
}

func newLineItem(text string) *lineItem {
	return &lineItem{Versioned: NewVersioned(), text: text}
}

func (i *lineItem) Render(int) string { return i.text }

func hiddenSet(items ...Item) map[Item]struct{} {
	set := make(map[Item]struct{}, len(items))
	for _, it := range items {
		set[it] = struct{}{}
	}
	return set
}

func TestList_HiddenItemsTakeNoRowsOrGap(t *testing.T) {
	t.Parallel()

	a, b, c, d := newLineItem("a"), newLineItem("b1\nb2"), newLineItem("c"), newLineItem("d")
	l := NewList(a, b, c, d)
	l.SetGap(1)
	l.SetSize(10, 20)
	require.Equal(t, "a\n\nb1\nb2\n\nc\n\nd", strings.TrimRight(l.Render(), "\n"))
	require.Equal(t, 8, l.TotalHeight())

	require.True(t, l.SetHidden(hiddenSet(b, c)))
	require.False(t, l.SetHidden(hiddenSet(c, b)), "same set reports no change")
	require.Equal(t, "a\n\nd", strings.TrimRight(l.Render(), "\n"))
	require.Equal(t, 3, l.TotalHeight())
	require.False(t, l.Overflows(3))
	require.True(t, l.Overflows(2))

	idx, y := l.ItemIndexAtPosition(0, 2)
	require.Equal(t, 3, idx)
	require.Equal(t, 0, y)

	// Unhiding restores the item with its cached render.
	require.True(t, l.SetHidden(nil))
	require.Equal(t, "a\n\nb1\nb2\n\nc\n\nd", strings.TrimRight(l.Render(), "\n"))
}

func TestList_HiddenItemsChangeItemsVersion(t *testing.T) {
	t.Parallel()

	a, b := newLineItem("a"), newLineItem("b")
	l := NewList(a, b)
	before := l.ItemsVersion()
	l.SetHidden(hiddenSet(b))
	require.NotEqual(t, before, l.ItemsVersion())
}

func TestList_HiddenItemsScroll(t *testing.T) {
	t.Parallel()

	items := []Item{}
	for _, s := range []string{"1", "2", "3", "4", "5", "6"} {
		items = append(items, newLineItem(s))
	}
	l := NewList(items...)
	l.SetGap(1)
	l.SetSize(10, 3)
	l.SetHidden(hiddenSet(items[1], items[2], items[3]))
	l.ScrollToBottom()
	require.Equal(t, "5\n\n6", l.Render())
	l.ScrollBy(-2)
	require.Equal(t, "1\n\n5", l.Render())
	require.False(t, l.AtBottom())
	l.ScrollBy(2)
	require.True(t, l.AtBottom())
}

func TestList_ReplaceItemsKeepsViewAndSelection(t *testing.T) {
	t.Parallel()

	a, b, c := newLineItem("a1\na2"), newLineItem("b"), newLineItem("c")
	l := NewList(a, b, c)
	l.SetSize(10, 2)
	l.ScrollToIndex(0)
	l.ScrollBy(1)
	l.SetSelected(2)

	x := newLineItem("x")
	l.ReplaceItems(x, a, c)
	offsetIdx, offsetLine := l.ScrollPosition()
	require.Equal(t, 1, offsetIdx)
	require.Equal(t, 1, offsetLine)
	require.Equal(t, 2, l.Selected())

	// The item the view starts on goes away: the view moves to the top
	// of the next one that is left, and a removed selection clears.
	l.ReplaceItems(x, c)
	offsetIdx, offsetLine = l.ScrollPosition()
	require.Equal(t, 1, offsetIdx)
	require.Equal(t, 0, offsetLine)
	require.Equal(t, 1, l.Selected())
	l.ReplaceItems(x)
	require.Equal(t, -1, l.Selected())
}
