package list

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// hideableItem has the given number of lines, and none while hidden.
type hideableItem struct {
	*Versioned
	id     string
	lines  int
	hidden bool
}

func (i *hideableItem) Hidden() bool { return i.hidden }

func (i *hideableItem) Render(int) string {
	if i.hidden {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat(i.id+"\n", i.lines), "\n")
}

// A list with hidden items must be the same in every way as one without them.
func TestHiddenItemsTakeNoRoom(t *testing.T) {
	t.Parallel()
	const width, height = 10, 7
	rng := rand.New(rand.NewPCG(1, 2))
	for round := range 300 {
		var all, shown []Item
		// The last one stays: below it, a hidden item leaves the gap.
		n := 1 + rng.IntN(12)
		for i := range n {
			item := &hideableItem{
				Versioned: NewVersioned(), id: fmt.Sprint(i),
				lines: 1 + rng.IntN(5), hidden: rng.IntN(3) == 0 && i < n-1,
			}
			all = append(all, item)
			if !item.hidden {
				shown = append(shown, item)
			}
		}
		got, want := NewList(all...), NewList(shown...)
		for _, l := range []*List{got, want} {
			l.SetSize(width, height)
			l.SetGap(1)
		}
		check := func(step string) {
			t.Helper()
			require.Equal(t, strings.TrimRight(want.Render(), "\n"), strings.TrimRight(got.Render(), "\n"), "round %d, %s", round, step)
			require.Equal(t, want.TotalHeight(), got.TotalHeight(), "round %d, %s", round, step)
			require.Equal(t, want.AtBottom(), got.AtBottom(), "round %d, %s", round, step)
			require.Equal(t, want.Overflows(height), got.Overflows(height), "round %d, %s", round, step)
			require.Equal(t, want.Offset(), got.Offset(), "round %d, %s", round, step)
			for y := range height {
				wantIdx, wantY := want.ItemIndexAtPosition(0, y)
				gotIdx, gotY := got.ItemIndexAtPosition(0, y)
				require.Equal(t, want.ItemAt(wantIdx), got.ItemAt(gotIdx), "round %d, %s, row %d", round, step, y)
				require.Equal(t, wantY, gotY, "round %d, %s, row %d", round, step, y)
			}
		}
		check("top")
		for range 10 {
			by := rng.IntN(9) - 4
			got.ScrollBy(by)
			want.ScrollBy(by)
			check(fmt.Sprintf("scrolled by %d", by))
		}
		got.ScrollToBottom()
		want.ScrollToBottom()
		check("bottom")
	}
}

// An item can hide and come back while the user is reading.
func TestHidingAnItem(t *testing.T) {
	t.Parallel()
	var items []Item
	for i := range 4 {
		items = append(items, &hideableItem{Versioned: NewVersioned(), id: string(rune('a' + i)), lines: 2})
	}
	l := NewList(items...)
	l.SetSize(10, 5)
	l.SetGap(1)
	require.Equal(t, "a\na\n\nb\nb", l.Render())
	b := items[1].(*hideableItem)
	b.hidden = true
	b.Bump()
	require.Equal(t, "a\na\n\nc\nc", l.Render())
	require.Equal(t, 8, l.TotalHeight())
	b.hidden = false
	b.Bump()
	require.Equal(t, "a\na\n\nb\nb", l.Render())
	require.Equal(t, 11, l.TotalHeight())
}

func TestInsertItemsStaysWithTheItemsInView(t *testing.T) {
	t.Parallel()
	item := func(id string) Item { return &hideableItem{Versioned: NewVersioned(), id: id, lines: 2} }
	l := NewList(item("a"), item("b"), item("c"))
	l.SetSize(10, 5)
	l.SetGap(1)
	l.ScrollToIndex(1)
	l.SetSelected(1)
	const inView = "b\nb\n\nc\nc"
	require.Equal(t, inView, l.Render())

	l.InsertItems(1, item("x"), item("y"))
	require.Equal(t, inView, l.Render())
	require.Equal(t, 3, l.Selected())
	require.Equal(t, 14, l.TotalHeight())

	l.InsertItems(l.Len(), item("z"))
	require.Equal(t, inView, l.Render())
	require.Equal(t, 17, l.TotalHeight())
	l.InsertItems(4, item("n"))
	require.Equal(t, "b\nb\n\nn\nn", l.Render())
}
