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
