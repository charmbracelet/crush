package list

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
)

// pictureItem is a test item with one picture on its last rows.
type pictureItem struct {
	*Versioned
	height, rows int
}

func (p *pictureItem) Render(int) string {
	return strings.TrimSuffix(strings.Repeat("x\n", p.height), "\n")
}

func (p *pictureItem) Images(int) []tea.Image {
	return []tea.Image{{X: 2, Y: p.height - p.rows, Width: 4, Height: p.rows}}
}

func TestList_Images(t *testing.T) {
	t.Parallel()

	first := &pictureItem{Versioned: NewVersioned(), height: 5, rows: 3}
	plain := newTrackedItem("plain", "a\nb")
	second := &pictureItem{Versioned: NewVersioned(), height: 4, rows: 2}

	l := NewList(first, plain, second)
	l.SetGap(1)
	l.SetSize(20, 8)
	l.ScrollBy(2)
	l.Render()

	origin := image.Pt(3, 10)
	imgs := l.Images(origin)
	require.Len(t, imgs, 2)

	view := image.Rect(3, 10, 23, 18)
	// The first item starts two rows above the viewport.
	require.Equal(t, 5, imgs[0].X)
	require.Equal(t, 10+(-2)+2, imgs[0].Y)
	require.Equal(t, view, *imgs[0].Clip)
	// The second item starts after the first, the plain item, and two
	// gaps: row -2+5+1+2+1 = 7, the viewport's last row, so its picture
	// two rows further down is placed but clipped away.
	require.Equal(t, 10+7+2, imgs[1].Y)
	require.Equal(t, view, *imgs[1].Clip)

	// Items that start below the viewport are left out.
	l.SetSize(20, 7)
	l.Render()
	require.Len(t, l.Images(origin), 1)
}

func TestList_ImagesReverse(t *testing.T) {
	t.Parallel()

	l := NewList(&pictureItem{Versioned: NewVersioned(), height: 3, rows: 1})
	l.SetSize(10, 5)
	l.SetReverse(true)
	l.Render()
	require.Empty(t, l.Images(image.Point{}))
}

func TestList_ImagesAfterEmptySetItems(t *testing.T) {
	t.Parallel()

	item := &pictureItem{Versioned: NewVersioned(), height: 3, rows: 1}
	l := NewList(item)
	l.SetSize(20, 5)
	l.SetItems()
	l.AppendItems(item)
	l.Render()
	require.Len(t, l.Images(image.Point{}), 1)
}

func TestList_ImagesAfterScrollToIndexOnEmptyList(t *testing.T) {
	t.Parallel()

	item := &pictureItem{Versioned: NewVersioned(), height: 3, rows: 1}
	l := NewList()
	l.SetSize(20, 5)
	l.ScrollToIndex(3)
	offsetIdx, offsetLine := l.ScrollPosition()
	require.Equal(t, 0, offsetIdx)
	require.Equal(t, 0, offsetLine)

	l.AppendItems(item)
	l.Render()
	require.Len(t, l.Images(image.Point{}), 1)
}

func TestList_NearbyItemIndices(t *testing.T) {
	t.Parallel()

	items := make([]Item, 20)
	for i := range items {
		items[i] = &pictureItem{Versioned: NewVersioned(), height: 5, rows: 3}
	}
	l := NewList(items...)
	l.SetSize(20, 10)

	// Items out of view that were not rendered end the range.
	start, end := l.NearbyItemIndices(10)
	require.Equal(t, 0, start)
	require.Equal(t, 1, end)
	require.Len(t, l.cache, 2, "only visible items are rendered")

	l.Prewarm(0, func() bool { return false })
	l.ScrollToIndex(8)
	start, end = l.NearbyItemIndices(10)
	require.Equal(t, 6, start)
	require.Equal(t, 11, end)

	// Rows of a visible item that are out of view count towards the margin.
	tall := &pictureItem{Versioned: NewVersioned(), height: 60, rows: 3}
	l = NewList(items[0], tall, items[1])
	l.SetSize(20, 10)
	l.Prewarm(0, func() bool { return false })
	l.ScrollBy(5 + 25)
	start, end = l.NearbyItemIndices(10)
	require.Equal(t, [2]int{1, 1}, [2]int{start, end})
	start, end = l.NearbyItemIndices(26)
	require.Equal(t, [2]int{0, 2}, [2]int{start, end})

	start, end = NewList().NearbyItemIndices(10)
	require.Zero(t, start)
	require.Zero(t, end)
}

func TestList_SettleMatchesRender(t *testing.T) {
	t.Parallel()

	tall := &pictureItem{Versioned: NewVersioned(), height: 50, rows: 3}
	l := NewList(&pictureItem{Versioned: NewVersioned(), height: 5, rows: 3}, tall)
	l.SetSize(20, 10)
	l.ScrollToBottom()

	tall.height = 2
	tall.Bump()
	l.Settle()
	idx, line := l.ScrollPosition()
	require.Equal(t, 0, idx)
	require.Zero(t, line)
	l.Render()
	drawnIdx, drawnLine := l.ScrollPosition()
	require.Equal(t, [2]int{idx, line}, [2]int{drawnIdx, drawnLine})
}

// releasingItem counts how often it lets go of its render.
type releasingItem struct {
	*pictureItem
	released int
}

func (r *releasingItem) ReleaseRender() { r.released++ }

func TestList_ReleaseFar(t *testing.T) {
	t.Parallel()

	items := make([]Item, 30)
	for i := range items {
		items[i] = &releasingItem{pictureItem: &pictureItem{Versioned: NewVersioned(), height: 3 + i%4, rows: 1}}
	}
	l := NewList(items...)
	l.SetSize(20, 10)
	l.Prewarm(0, func() bool { return false })
	total := l.TotalHeight()
	l.ScrollToIndex(12)
	want := l.Render()

	l.ReleaseFar(10, 16)
	require.Len(t, l.rendered, 7)
	for i, item := range items {
		inside := i >= 10 && i <= 16
		require.Equal(t, inside, l.cache[item].lines != nil, "item %d", i)
		require.Equal(t, inside, item.(*releasingItem).released == 0, "item %d", i)
	}
	require.Equal(t, total, l.TotalHeight(), "heights stay")
	require.Len(t, l.rendered, 7, "knowing the height renders nothing")
	require.Equal(t, want, l.Render())

	// Released items draw again as before.
	l.ScrollToIndex(20)
	require.NotEmpty(t, l.Render())
	require.NotNil(t, l.cache[items[20]].lines)

	removed := items[20] // The list shifts the slice it was given.
	l.RemoveItem(20)
	require.False(t, holds(l, removed), "a removed item is not held")
}

// holds reports whether l still refers to item in what it caches.
func holds(l *List, item Item) bool {
	_, cached := l.cache[item]
	_, rendered := l.rendered[item]
	return cached || rendered
}
