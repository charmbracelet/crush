package list

import (
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
)

// trackedItem is a test helper that counts Render calls. The body of
// Render is the item's content concatenated with the call counter so
// that "served from cache" vs "freshly rendered" is observable from
// the rendered string itself.
type trackedItem struct {
	*Versioned
	id         string
	body       string
	renderHits int
}

func newTrackedItem(id, body string) *trackedItem {
	return &trackedItem{
		Versioned: NewVersioned(),
		id:        id,
		body:      body,
	}
}

func (t *trackedItem) Render(width int) string {
	t.renderHits++
	return t.body + ":w=" + strconv.Itoa(width)
}

// TestList_RenderMemo_PointerKey covers the F6 invariant that the
// list-level cache is keyed by item pointer, not slice index, so
// PrependItems and AppendItems do not shift cached entries to the
// wrong item.
func TestList_RenderMemo_PointerKey(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")
	c := newTrackedItem("c", "charlie")

	l := NewList(a, b, c)
	l.SetSize(40, 10)

	// First render populates the cache for every item.
	first := l.Render()
	require.Equal(t, 1, a.renderHits)
	require.Equal(t, 1, b.renderHits)
	require.Equal(t, 1, c.renderHits)

	// Prepending a new item must not shift the existing entries to
	// the wrong key. The existing items render exactly once more
	// only if their cache was lost, which would be a bug. Scroll to
	// the top so the prepended item is visible and gets rendered.
	z := newTrackedItem("z", "zulu")
	l.PrependItems(z)
	l.ScrollToTop()
	_ = l.Render()
	require.Equal(t, 1, z.renderHits, "prepended item rendered once")
	require.Equal(t, 1, a.renderHits, "stable item must keep its cached entry across PrependItems")
	require.Equal(t, 1, b.renderHits, "stable item must keep its cached entry across PrependItems")
	require.Equal(t, 1, c.renderHits, "stable item must keep its cached entry across PrependItems")

	// AppendItems is symmetric.
	d := newTrackedItem("d", "delta")
	l.AppendItems(d)
	_ = l.Render()
	require.Equal(t, 1, d.renderHits, "appended item rendered once")
	require.Equal(t, 1, a.renderHits)
	require.Equal(t, 1, b.renderHits)
	require.Equal(t, 1, c.renderHits)

	// The output is non-trivial.
	require.Contains(t, first, "alpha")
}

// TestList_SetSize_WidthChangeInvalidates covers the F6 invariant
// that a width change drops every cached entry but a height-only
// change leaves the cache intact.
func TestList_SetSize_WidthChangeInvalidates(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")

	l := NewList(a, b)
	l.SetSize(40, 10)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits)
	require.Equal(t, 1, b.renderHits)

	// Height-only change: no invalidation.
	l.SetSize(40, 20)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits, "height-only change must keep cache entries")
	require.Equal(t, 1, b.renderHits, "height-only change must keep cache entries")

	// Width change: every entry invalidates.
	l.SetSize(80, 20)
	_ = l.Render()
	require.Equal(t, 2, a.renderHits, "width change must invalidate cache entries")
	require.Equal(t, 2, b.renderHits, "width change must invalidate cache entries")
}

// TestList_RemoveItem_DropsEntry covers the F6 invariant that
// RemoveItem drops the cache entry for the removed item but leaves
// the surviving entries in place.
func TestList_RemoveItem_DropsEntry(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")
	c := newTrackedItem("c", "charlie")

	l := NewList(a, b, c)
	l.SetSize(40, 10)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits)
	require.Equal(t, 1, b.renderHits)
	require.Equal(t, 1, c.renderHits)

	l.RemoveItem(1) // remove b
	_ = l.Render()
	// a and c still cached.
	require.Equal(t, 1, a.renderHits, "stable item must keep cached entry across RemoveItem")
	require.Equal(t, 1, c.renderHits, "stable item must keep cached entry across RemoveItem")
	// The removed item's entry is dropped — verify by re-adding b
	// and confirming it renders as if fresh.
	l.AppendItems(b)
	_ = l.Render()
	require.Equal(t, 2, b.renderHits, "re-added item must re-render")
}

// TestList_Cache_NotReRendered pins that a cached item is never
// re-rendered until a width change or version bump.
func TestList_Cache_NotReRendered(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")

	l := NewList(a, b)
	l.SetSize(40, 10)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits, "items render exactly once on first draw")
	require.Equal(t, 1, b.renderHits, "items render exactly once on first draw")

	// Many subsequent renders must not re-render cached items.
	for range 5 {
		_ = l.Render()
	}
	require.Equal(t, 1, a.renderHits, "cached items must not re-render across redraws")
	require.Equal(t, 1, b.renderHits, "cached items must not re-render across redraws")
}

// TestList_Cache_VersionBumpInvalidates pins that a version bump
// re-renders the item, so no stale output is served.
func TestList_Cache_VersionBumpInvalidates(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	l := NewList(a)
	l.SetSize(40, 10)

	_ = l.Render()
	_ = l.Render()
	require.Equal(t, 1, a.renderHits)

	a.Bump()
	_ = l.Render()
	require.Equal(t, 2, a.renderHits, "version bump must invalidate the entry")

	// Re-renders without bumping go back to cache hits.
	_ = l.Render()
	_ = l.Render()
	require.Equal(t, 2, a.renderHits, "post-bump render is cached again")
}

// TestList_Cache_ResizeInvalidates pins that a width change
// invalidates cached entries.
func TestList_Cache_ResizeInvalidates(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	l := NewList(a)
	l.SetSize(40, 10)

	_ = l.Render()
	require.Equal(t, 1, a.renderHits)

	l.SetSize(80, 10)
	_ = l.Render()
	require.Equal(t, 2, a.renderHits, "width change must invalidate the entry")
}

// TestList_Cache_SelectionDrag pins that beginning and ending a
// selection drag each re-render the items inside its range once.
func TestList_Cache_SelectionDrag(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")
	c := newTrackedItem("c", "charlie")

	l := NewList(a, b, c)
	l.SetSize(40, 10)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits)
	require.Equal(t, 1, b.renderHits)
	require.Equal(t, 1, c.renderHits)

	// Begin a selection drag spanning items 0..1. Items inside the
	// range re-render exactly once.
	l.BeginSelectionDrag(0, 1)
	_ = l.Render()
	require.Equal(t, 2, a.renderHits, "drag-spanned item must re-render once on entering the drag")
	require.Equal(t, 2, b.renderHits, "drag-spanned item must re-render once on entering the drag")
	require.Equal(t, 1, c.renderHits, "out-of-range item stays cached")

	// While the drag is active, renders without state changes are
	// cache hits.
	_ = l.Render()
	require.Equal(t, 2, a.renderHits, "version-stable item hits the cache")
	require.Equal(t, 2, b.renderHits, "version-stable item hits the cache")

	// End the drag. Items inside the range re-render once.
	l.EndSelectionDrag()
	_ = l.Render()
	require.Equal(t, 3, a.renderHits, "ending the drag re-renders the entry")
	require.Equal(t, 3, b.renderHits, "ending the drag re-renders the entry")

	// Subsequent renders are cache hits again.
	for range 3 {
		_ = l.Render()
	}
	require.Equal(t, 3, a.renderHits, "cached after drag end")
	require.Equal(t, 3, b.renderHits, "cached after drag end")
}

// TestList_RenderOutputStableAcrossDraws is the F6 byte-equality
// invariant: rendering the same list multiple times must produce the
// same bytes.
func TestList_RenderOutputStableAcrossDraws(t *testing.T) {
	t.Parallel()

	items := make([]Item, 0, 5)
	for i := range 5 {
		items = append(items, newTrackedItem(strconv.Itoa(i), "item-"+strconv.Itoa(i)))
	}
	l := NewList(items...)
	l.SetSize(40, 20)

	first := l.Render()
	for range 4 {
		require.Equal(t, first, l.Render(), "render output must be byte-stable across draws")
	}
	// And the output is non-trivial.
	require.True(t, strings.Contains(first, "item-0"))
}

// TestList_SetItems_PointerOverlapRetainsCache covers F6 §4.5
// invalidation semantics for SetItems. When the new slice shares
// some pointers with the previous slice (a typical "swap a few
// items, keep the rest" scenario), the cache entries for the
// surviving items must be retained — re-rendering them would defeat
// the memo. Entries for the items that were removed must be
// dropped so they can't serve stale output if the same pointer is
// re-introduced later.
func TestList_SetItems_PointerOverlapRetainsCache(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")
	c := newTrackedItem("c", "charlie")
	d := newTrackedItem("d", "delta")

	l := NewList(a, b, c)
	l.SetSize(40, 10)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits)
	require.Equal(t, 1, b.renderHits)
	require.Equal(t, 1, c.renderHits)

	// Replace the slice with one that shares a and c (b is dropped,
	// d is added). a and c must keep their cache entries; d renders
	// once on the next draw.
	l.SetItems(a, c, d)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits, "stable item must keep cached entry across SetItems")
	require.Equal(t, 1, c.renderHits, "stable item must keep cached entry across SetItems")
	require.Equal(t, 1, d.renderHits, "new item renders once")

	// Re-introducing b after it was dropped must rebuild its
	// entry (its previous cache entry was invalidated by SetItems).
	l.SetItems(a, b, c)
	_ = l.Render()
	require.Equal(t, 2, b.renderHits, "re-introduced item must re-render — its old entry was dropped")
	// a and c remained throughout both swaps.
	require.Equal(t, 1, a.renderHits, "stable item retained across multiple SetItems")
	require.Equal(t, 1, c.renderHits, "stable item retained across multiple SetItems")
}

// TestList_SetItems_AllNewDropsEveryEntry covers F6 §4.5: when the
// SetItems slice has no pointer overlap with the previous slice,
// every cache entry from the previous slice is dropped. This is
// the pure-replace case (e.g. session switch).
func TestList_SetItems_AllNewDropsEveryEntry(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")
	c := newTrackedItem("c", "charlie")

	l := NewList(a, b, c)
	l.SetSize(40, 10)
	_ = l.Render()
	require.Equal(t, 1, a.renderHits)
	require.Equal(t, 1, b.renderHits)
	require.Equal(t, 1, c.renderHits)

	// Replace with a fully disjoint slice. Every entry from the
	// previous slice must be dropped.
	x := newTrackedItem("x", "xray")
	y := newTrackedItem("y", "yankee")
	l.SetItems(x, y)
	_ = l.Render()
	require.Equal(t, 1, x.renderHits, "new item renders once")
	require.Equal(t, 1, y.renderHits, "new item renders once")

	// Re-introducing the originals must rebuild every entry.
	l.SetItems(a, b, c)
	_ = l.Render()
	require.Equal(t, 2, a.renderHits, "previously-dropped item must re-render")
	require.Equal(t, 2, b.renderHits, "previously-dropped item must re-render")
	require.Equal(t, 2, c.renderHits, "previously-dropped item must re-render")
}

// TestVersioned_BumpMonotonic covers the basic Versioned contract:
// Version() starts at zero and Bump() advances it monotonically.
func TestVersioned_BumpMonotonic(t *testing.T) {
	t.Parallel()

	v := NewVersioned()
	require.Equal(t, uint64(0), v.Version())
	v.Bump()
	require.Equal(t, uint64(1), v.Version())
	v.Bump()
	v.Bump()
	require.Equal(t, uint64(3), v.Version())
}

// multiLineItem is a test helper whose Render returns a fixed
// multi-line body. Each line is uniquely identifiable (id:N) so a
// test can reconstruct the expected visible window by index. F7's
// byte-identity matrix is built around these.
type multiLineItem struct {
	*Versioned
	id     string
	height int
}

func newMultiLineItem(id string, height int) *multiLineItem {
	return &multiLineItem{
		Versioned: NewVersioned(),
		id:        id,
		height:    height,
	}
}

func (m *multiLineItem) Render(_ int) string {
	if m.height <= 0 {
		return ""
	}
	parts := make([]string, m.height)
	for i := range m.height {
		parts[i] = m.id + ":" + strconv.Itoa(i)
	}
	return strings.Join(parts, "\n")
}

// expectedRender computes what list.Render *should* produce from
// first principles given the item heights, viewport, offsetIdx,
// offsetLine, gap, and reverse settings. It mirrors the pre-F7
// "build everything, trim to height, reverse" semantics so we can
// assert byte-identity against the new bounded path.
func expectedRender(items []*multiLineItem, height, offsetIdx, offsetLine, gap int, reverse bool) string {
	if len(items) == 0 {
		return ""
	}
	budget := max(height, 0)
	var lines []string
	currentOffset := offsetLine
	for idx := offsetIdx; idx < len(items) && len(lines) < budget; idx++ {
		body := items[idx].Render(0)
		body = strings.TrimRight(body, "\n")
		itemLines := strings.Split(body, "\n")
		itemHeight := len(itemLines)

		if currentOffset >= 0 && currentOffset < itemHeight {
			lines = append(lines, itemLines[currentOffset:]...)
			for range gap {
				lines = append(lines, "")
			}
		} else {
			gapOffset := currentOffset - itemHeight
			gapRemaining := gap - gapOffset
			for range max(gapRemaining, 0) {
				lines = append(lines, "")
			}
		}
		currentOffset = 0
	}
	if len(lines) > budget {
		lines = lines[:budget]
	}
	if reverse {
		for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
			lines[i], lines[j] = lines[j], lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

// TestList_F7_ByteIdentityMatrix is T1 from the F7 plan: a sweep
// over (item heights × viewport heights × offsets × gaps × reverse)
// that asserts list.Render produces output byte-identical to a
// pre-F7-equivalent reference (build full buffer, trim at end).
func TestList_F7_ByteIdentityMatrix(t *testing.T) {
	t.Parallel()

	itemHeights := [][]int{
		{1},
		{5},
		{1, 1, 1},
		{3, 7, 2},
		{20, 5, 30},
		{50, 1, 50, 1},
	}
	viewportHeights := []int{1, 3, 5, 10, 25, 100}
	offsetIdxs := []int{0, 1, 2}
	offsetLines := []int{0, 1, 4}
	gaps := []int{0, 1, 3}
	reverses := []bool{false, true}

	for _, heights := range itemHeights {
		for _, vh := range viewportHeights {
			for _, oIdx := range offsetIdxs {
				if oIdx >= len(heights) {
					continue
				}
				for _, oLine := range offsetLines {
					maxOffset := heights[oIdx]
					if oLine >= maxOffset {
						continue
					}
					for _, gap := range gaps {
						for _, reverse := range reverses {
							items := make([]*multiLineItem, len(heights))
							asItems := make([]Item, len(heights))
							for i, h := range heights {
								items[i] = newMultiLineItem("i"+strconv.Itoa(i), h)
								asItems[i] = items[i]
							}
							l := NewList(asItems...)
							l.SetSize(40, vh)
							l.SetGap(gap)
							l.SetReverse(reverse)
							l.offsetIdx = oIdx
							l.offsetLine = oLine

							got := l.Render()
							want := expectedRender(items, vh, oIdx, oLine, gap, reverse)
							if n := strings.Count(want, "\n") + 1; n < vh && (oIdx > 0 || oLine > 0) {
								// The offset is past the end, so Render
								// clamps it. The output must still match
								// the reference at the clamped offset,
								// and be full unless that is the top.
								cIdx, cLine := l.ScrollPosition()
								want = expectedRender(items, vh, cIdx, cLine, gap, reverse)
								if cIdx > 0 || cLine > 0 {
									require.Equalf(t, vh, strings.Count(got, "\n")+1,
										"clamped render underfilled heights=%v vh=%d oIdx=%d oLine=%d gap=%d",
										heights, vh, oIdx, oLine, gap)
								}
							}
							require.Equalf(t, want, got,
								"mismatch heights=%v vh=%d oIdx=%d oLine=%d gap=%d reverse=%v",
								heights, vh, oIdx, oLine, gap, reverse)
						}
					}
				}
			}
		}
	}
}

// TestList_F7_GiantItemBoundedRender is T2: a single 10,000-line
// item with a 50-line viewport. Render must return exactly 50
// lines — no off-by-one, no trim issue. This is the F7 win in
// test form: per-frame work is bounded by viewport, not item
// height.
func TestList_F7_GiantItemBoundedRender(t *testing.T) {
	t.Parallel()

	const itemHeight = 10000
	const viewport = 50

	giant := newMultiLineItem("giant", itemHeight)
	l := NewList(giant)
	l.SetSize(40, viewport)

	out := l.Render()
	got := strings.Count(out, "\n") + 1
	require.Equal(t, viewport, got, "render output must be exactly viewport lines for an oversized item")

	// And the lines are the prefix of the item starting at
	// offset 0.
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		require.Equal(t, "giant:"+strconv.Itoa(i), line, "line %d does not match expected slice", i)
	}
}

// TestList_F7_GiantItemWithOffsetBoundedRender complements T2 with
// a non-zero offsetLine so we exercise both the "skip prefix" and
// "bound suffix" sides of the slice.
func TestList_F7_GiantItemWithOffsetBoundedRender(t *testing.T) {
	t.Parallel()

	const itemHeight = 10000
	const viewport = 50
	const offset = 1234

	giant := newMultiLineItem("giant", itemHeight)
	l := NewList(giant)
	l.SetSize(40, viewport)
	l.offsetLine = offset

	out := l.Render()
	lines := strings.Split(out, "\n")
	require.Len(t, lines, viewport, "render output must be exactly viewport lines for an oversized item")
	for i, line := range lines {
		require.Equal(t, "giant:"+strconv.Itoa(offset+i), line, "line %d does not match expected slice", i)
	}
}

// TestList_F7_GapOverflow is T3: viewport height 5, two items each
// 10 lines, gap of 3. Render returns exactly 5 lines and never
// includes gap rows beyond the viewport.
func TestList_F7_GapOverflow(t *testing.T) {
	t.Parallel()

	a := newMultiLineItem("a", 10)
	b := newMultiLineItem("b", 10)
	l := NewList(a, b)
	l.SetSize(40, 5)
	l.SetGap(3)

	out := l.Render()
	lines := strings.Split(out, "\n")
	require.Len(t, lines, 5, "viewport must clamp output to height even with gap rows pending")

	// Gap rows after item a would only appear if the viewport
	// extended past the first 10 lines, which it doesn't here.
	for i, line := range lines {
		require.Equal(t, "a:"+strconv.Itoa(i), line, "line %d", i)
	}
}

// TestList_F7_GapOverflow_BoundaryStraddle exercises a viewport
// that lands inside the gap region between two items: 12 lines
// viewport, item a height 10, item b height 10, gap 3 — first 10
// lines from a, then 2 of the 3 gap rows, no b lines yet.
func TestList_F7_GapOverflow_BoundaryStraddle(t *testing.T) {
	t.Parallel()

	a := newMultiLineItem("a", 10)
	b := newMultiLineItem("b", 10)
	l := NewList(a, b)
	l.SetSize(40, 12)
	l.SetGap(3)

	out := l.Render()
	lines := strings.Split(out, "\n")
	require.Len(t, lines, 12)

	for i := range 10 {
		require.Equal(t, "a:"+strconv.Itoa(i), lines[i])
	}
	require.Equal(t, "", lines[10])
	require.Equal(t, "", lines[11])
}

// TestList_F7_ReverseGiantItem is T4: same bounded-slicing
// invariant in reverse mode. Reverse mode keeps the same final
// trim semantics; bounded slicing must produce the same window
// (just reversed).
func TestList_F7_ReverseGiantItem(t *testing.T) {
	t.Parallel()

	const itemHeight = 10000
	const viewport = 50

	giant := newMultiLineItem("giant", itemHeight)
	l := NewList(giant)
	l.SetSize(40, viewport)
	l.SetReverse(true)

	out := l.Render()
	lines := strings.Split(out, "\n")
	require.Len(t, lines, viewport)

	// Expected: the same first-50 slice as the non-reverse path
	// but reversed.
	for i, line := range lines {
		expectedIdx := viewport - 1 - i
		require.Equal(t, "giant:"+strconv.Itoa(expectedIdx), line, "reverse line %d", i)
	}
}

// TestList_F7_OffsetLineAtItemBoundary is T5: offsetLine ==
// itemHeight lands exactly past the last visible line of the item
// at offsetIdx. The renderer must not address line N (which does
// not exist); the visible window starts at the gap rows (when gap
// > 0) or at the next item (when gap == 0).
func TestList_F7_OffsetLineAtItemBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		gap      int
		viewport int
		want     []string
	}{
		{
			name:     "gap zero jumps straight to next item",
			gap:      0,
			viewport: 5,
			want: []string{
				"b:0", "b:1", "b:2", "b:3", "b:4",
			},
		},
		{
			name:     "gap two emits gap rows then next item",
			gap:      2,
			viewport: 5,
			want: []string{
				"", "", "b:0", "b:1", "b:2",
			},
		},
	}

	const itemHeight = 4
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a := newMultiLineItem("a", itemHeight)
			b := newMultiLineItem("b", 10)
			l := NewList(a, b)
			l.SetSize(40, tc.viewport)
			l.SetGap(tc.gap)
			l.offsetIdx = 0
			l.offsetLine = itemHeight // exactly at the boundary

			out := l.Render()
			require.Equal(t, strings.Join(tc.want, "\n"), out)
		})
	}
}

// TestList_F7_OffsetLineInsideGap is T6: offsetLine is one row
// past the end of the item at offsetIdx, landing inside the gap
// region. The visible window starts at the second gap row and
// then continues into the next item.
func TestList_F7_OffsetLineInsideGap(t *testing.T) {
	t.Parallel()

	const itemHeight = 4
	const gap = 3
	const viewport = 5

	a := newMultiLineItem("a", itemHeight)
	b := newMultiLineItem("b", 10)
	l := NewList(a, b)
	l.SetSize(40, viewport)
	l.SetGap(gap)
	l.offsetIdx = 0
	l.offsetLine = itemHeight + 1 // one row into the gap

	out := l.Render()
	want := strings.Join([]string{
		"",    // second gap row
		"",    // third gap row
		"b:0", // next item starts
		"b:1",
		"b:2",
	}, "\n")
	require.Equal(t, want, out)
}

// TestList_F7_ViewportZeroOrNegative is T7: a non-positive
// viewport height must produce an empty string with no panic and
// must normalize l.height to zero (the budget := max(l.height, 0)
// side effect).
func TestList_F7_ViewportZeroOrNegative(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		height int
	}{
		{name: "height zero", height: 0},
		{name: "height negative", height: -1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a := newMultiLineItem("a", 5)
			l := NewList(a)
			l.SetSize(40, tc.height)

			out := l.Render()
			require.Equal(t, "", out, "render must be empty for non-positive viewport")
			require.Equal(t, 0, l.height, "render must normalize height to zero")
		})
	}
}

// stopAfter returns a Prewarm stop function that stops after n items.
func stopAfter(n int) func() bool {
	return func() bool {
		n--
		return n <= 0
	}
}

// TestList_Prewarm covers incremental cache warming: Prewarm renders items
// into the width cache until told to stop, so a later TotalHeight is free,
// and re-setting the same width afterward must not drop that warmed cache.
func TestList_Prewarm(t *testing.T) {
	t.Parallel()

	items := make([]Item, 6)
	tracked := make([]*trackedItem, 6)
	for i := range items {
		it := newTrackedItem(strconv.Itoa(i), "body")
		tracked[i] = it
		items[i] = it
	}
	l := NewList(items...)
	l.SetSize(40, 3)

	// Warm the first three items; only those render.
	next := l.Prewarm(0, stopAfter(3))
	require.Equal(t, 3, next)
	for i := 0; i < 3; i++ {
		require.Equal(t, 1, tracked[i].renderHits, "warmed item %d", i)
	}
	for i := 3; i < 6; i++ {
		require.Equal(t, 0, tracked[i].renderHits, "unwarmed item %d", i)
	}

	// A stop that is already due still renders one item, so warming
	// always makes progress.
	next = l.Prewarm(next, func() bool { return true })
	require.Equal(t, 4, next)
	require.Equal(t, 1, tracked[3].renderHits)

	// Warm the rest, then TotalHeight must not render anything again.
	require.Equal(t, 6, l.Prewarm(next, func() bool { return false }))
	before := totalRenderHits(tracked)
	_ = l.TotalHeight()
	require.Equal(t, before, totalRenderHits(tracked), "TotalHeight re-rendered after full warm")
	require.Equal(t, 6, l.Prewarm(6, func() bool { return true }), "a finished warm renders nothing")
	require.Equal(t, before, totalRenderHits(tracked))

	// Re-setting the same width is a no-op and must preserve the cache.
	l.SetSize(40, 3)
	_ = l.TotalHeight()
	require.Equal(t, before, totalRenderHits(tracked), "same-width SetSize dropped the warmed cache")
}

// TestList_Overflows covers the cheap bounded overflow check: it stops
// early once the viewport is exceeded and reports overflow correctly.
func TestList_Overflows(t *testing.T) {
	t.Parallel()

	items := make([]Item, 10)
	for i := range items {
		items[i] = newTrackedItem(strconv.Itoa(i), "body") // 1 line each
	}
	l := NewList(items...)
	l.SetSize(40, 4)

	require.True(t, l.Overflows(4), "10 one-line items overflow a height of 4")
	require.False(t, l.Overflows(20), "10 one-line items fit within a height of 20")
}

func totalRenderHits(items []*trackedItem) int {
	n := 0
	for _, it := range items {
		n += it.renderHits
	}
	return n
}

// tallItem renders a fixed number of lines, so tests can build lists
// whose first visible item is taller than the viewport.
type tallItem struct {
	*Versioned
	lines int
}

func newTallItem(lines int) *tallItem {
	return &tallItem{Versioned: NewVersioned(), lines: lines}
}

func (t *tallItem) Render(width int) string {
	return strings.TrimSuffix(strings.Repeat("x\n", t.lines), "\n")
}

// TestList_AtBottom_TallFirstVisibleItem covers the case where the item
// at offsetIdx is taller than the viewport: the accumulated height passes
// the viewport height long before the end of the list, but the lines
// scrolled out of view (offsetLine) make up the difference. AtBottom must
// account for offsetLine before bailing out early.
func TestList_AtBottom_TallFirstVisibleItem(t *testing.T) {
	t.Parallel()

	for _, gap := range []int{0, 1} {
		l := NewList(newTallItem(50), newTallItem(3))
		l.SetGap(gap)
		l.SetSize(40, 10)

		l.ScrollToBottom()
		require.True(t, l.AtBottom(), "gap=%d: at bottom after ScrollToBottom", gap)

		l.ScrollBy(-1)
		require.False(t, l.AtBottom(), "gap=%d: not at bottom after scrolling up", gap)

		l.ScrollBy(1)
		require.True(t, l.AtBottom(), "gap=%d: back at bottom after scrolling down", gap)
	}
}

// fiveByFour builds six four-line items with a one-line gap in an
// eight-line viewport, so the tail can be scrolled past and shrunk.
func fiveByFour() (*List, []*multiLineItem) {
	items := make([]*multiLineItem, 0, 6)
	listItems := make([]Item, 0, 6)
	for i := range 6 {
		it := newMultiLineItem(string(rune('a'+i)), 4)
		items = append(items, it)
		listItems = append(listItems, it)
	}
	l := NewList(listItems...)
	l.SetGap(1)
	l.SetSize(20, 8)
	return l, items
}

// A tail that shrinks while the view is scrolled near the end must not
// leave the view parked past the last line with blank rows below it.
func TestList_Render_ClampsWhenTailShrinks(t *testing.T) {
	t.Parallel()
	l, items := fiveByFour()
	l.ScrollToBottom()
	l.ScrollBy(-1)

	items[5].height = 1
	items[5].Bump()
	got := strings.Split(l.Render(), "\n")

	require.Len(t, got, 8, "viewport must stay full")
	require.Equal(t, "f:0", got[len(got)-1], "last line must be the end of the content")
	require.True(t, l.AtBottom())
}

// Removing the item the view starts inside must show the next item from
// its top, not skip as many of its lines as the removed item had scrolled.
func TestList_RemoveItem_TopItemResetsLineOffset(t *testing.T) {
	t.Parallel()
	l, items := fiveByFour()
	items[2].height = 1
	l.offsetIdx, l.offsetLine = 1, 3

	l.RemoveItem(1)
	got := strings.Split(l.Render(), "\n")

	require.Equal(t, "c:0", got[0])
}

// Shrinking the item set below the scroll offset (as a filter does) must
// show the end of what remains rather than one item at the top.
func TestList_SetItems_FewerItemsStaysFull(t *testing.T) {
	t.Parallel()
	l, items := fiveByFour()
	l.ScrollToBottom()

	l.SetItems(items[0], items[1], items[2])
	got := strings.Split(l.Render(), "\n")

	require.Len(t, got, 8)
	require.Equal(t, "c:3", got[len(got)-1])
}

// TestList_Restyle_KeepsHeights covers the theme-swap path: scroll geometry
// is served from the cached heights, only drawn items re-render, and an
// item that changed before the restyle still re-renders for its height.
func TestList_Restyle_KeepsHeights(t *testing.T) {
	t.Parallel()

	items := make([]*trackedItem, 0, 20)
	listItems := make([]Item, 0, 20)
	for idx := range 20 {
		item := newTrackedItem(strconv.Itoa(idx), "item "+strconv.Itoa(idx))
		items = append(items, item)
		listItems = append(listItems, item)
	}
	l := NewList(listItems...)
	l.SetSize(40, 3)
	l.ScrollToIndex(17)
	_ = l.Render()
	total := l.TotalHeight()
	offset := l.Offset()
	before := totalRenderHits(items)

	// An off-screen item that mutated before the restyle has no current
	// height to keep.
	items[0].Bump()

	restyled := 0
	l.Restyle(func(item Item) {
		restyled++
		item.(*trackedItem).Bump()
	})
	require.Equal(t, len(items), restyled)

	require.Equal(t, total, l.TotalHeight())
	require.Equal(t, offset, l.Offset())
	require.Equal(t, before+1, totalRenderHits(items), "only the mutated item re-renders for its height")

	_ = l.Render()
	require.Equal(t, before+4, totalRenderHits(items), "visible items re-render their content")
	require.Equal(t, 2, items[19].renderHits)
	require.Equal(t, 1, items[10].renderHits, "off-screen items keep their cached render")
}

// TestList_SetItemsEmpty_PreservesZeroOffset verifies that clearing a list
// with SetItems keeps offsetIdx non-negative so appending items later still
// renders them.
func TestList_SetItemsEmpty_PreservesZeroOffset(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha")
	b := newTrackedItem("b", "bravo")

	l := NewList(a)
	l.SetSize(40, 10)
	l.SetItems()

	offsetIdx, offsetLine := l.ScrollPosition()
	require.Equal(t, 0, offsetIdx)
	require.Equal(t, 0, offsetLine)

	l.AppendItems(a, b)
	rendered := l.Render()
	require.Contains(t, rendered, "alpha")
	require.Contains(t, rendered, "bravo")
}

// TestList_ScrollToIndexEmpty_PreservesZeroOffset verifies that ScrollToIndex
// on an empty list keeps offsetIdx at 0 so subsequent appends render cleanly.
func TestList_ScrollToIndexEmpty_PreservesZeroOffset(t *testing.T) {
	t.Parallel()

	l := NewList()
	l.SetSize(40, 10)
	l.ScrollToIndex(0)

	offsetIdx, offsetLine := l.ScrollPosition()
	require.Equal(t, 0, offsetIdx)
	require.Equal(t, 0, offsetLine)

	l.AppendItems(newTrackedItem("a", "alpha"))
	require.Contains(t, l.Render(), "alpha")
}

// TestList_SelectInViewEmpty_KeepsNoSelection verifies that selecting the
// first or last visible item on an empty list preserves -1 (no selection).
func TestList_SelectInViewEmpty_KeepsNoSelection(t *testing.T) {
	t.Parallel()

	l := NewList()
	l.SetSize(40, 10)

	l.SelectFirstInView()
	require.Equal(t, -1, l.Selected())

	l.SelectLastInView()
	require.Equal(t, -1, l.Selected())
}

// TestList_SetGap_InvalidatesTotalHeight verifies that changing the item gap
// invalidates totalHeightCache.
func TestList_SetGap_InvalidatesTotalHeight(t *testing.T) {
	t.Parallel()

	items := []Item{
		newMultiLineItem("a", 2),
		newMultiLineItem("b", 2),
		newMultiLineItem("c", 2),
	}
	l := NewList(items...)
	l.SetSize(40, 10)

	require.Equal(t, 6, l.TotalHeight())

	l.SetGap(2)
	require.Equal(t, 10, l.TotalHeight())
}

// TestList_Invalidate_InvalidatesTotalHeight verifies that Invalidating an
// item forces TotalHeight to recompute from fresh renders.
func TestList_Invalidate_InvalidatesTotalHeight(t *testing.T) {
	t.Parallel()

	a := newMultiLineItem("a", 2)
	b := newMultiLineItem("b", 3)
	l := NewList(a, b)
	l.SetSize(40, 10)

	require.Equal(t, 5, l.TotalHeight())

	a.height = 5
	l.Invalidate(a)
	require.Equal(t, 8, l.TotalHeight())
}

// stableItem is a trackedItem that reports a stable height.
type stableItem struct {
	*trackedItem
	lines int
}

func (s *stableItem) HeightStable() bool { return true }

func (s *stableItem) Render(width int) string {
	out := s.trackedItem.Render(width)
	return out + strings.Repeat("\nx", max(0, s.lines-1))
}

// TestList_HeightStable_SkipsRenderForGeometry verifies a version bump on
// an item with a stable height does not make TotalHeight render it, only
// drawing does, and that a height which changed anyway is corrected once
// the item is drawn.
func TestList_HeightStable_SkipsRenderForGeometry(t *testing.T) {
	t.Parallel()

	items := make([]*stableItem, 0, 50)
	listItems := make([]Item, 0, 50)
	tracked := make([]*trackedItem, 0, 50)
	for idx := range 50 {
		item := &stableItem{trackedItem: newTrackedItem(strconv.Itoa(idx), "item "+strconv.Itoa(idx)), lines: 1}
		items = append(items, item)
		listItems = append(listItems, item)
		tracked = append(tracked, item.trackedItem)
	}
	l := NewList(listItems...)
	l.SetSize(40, 5)
	require.Equal(t, 50, l.TotalHeight())
	_ = l.Render()
	before := totalRenderHits(tracked)

	// Every item mutates, as filtering does when it sets new matches.
	for _, item := range items {
		item.Bump()
	}
	l.SetItems(listItems...)
	require.Equal(t, 50, l.TotalHeight())
	require.Equal(t, before, totalRenderHits(tracked), "geometry must not render")

	_ = l.Render()
	require.Equal(t, before+5, totalRenderHits(tracked), "only visible items re-render")

	// A visible item whose height did change is corrected when drawn.
	items[0].lines = 3
	items[0].Bump()
	l.SetItems(listItems...)
	require.Equal(t, 50, l.TotalHeight())
	_ = l.Render()
	require.Equal(t, 52, l.TotalHeight())

	// Width changes still re-render, since heights may differ there.
	l.SetSize(30, 5)
	before = totalRenderHits(tracked)
	require.Equal(t, 52, l.TotalHeight())
	require.Equal(t, before+50, totalRenderHits(tracked))
}

// linesItem renders n numbered lines under a name.
type linesItem struct {
	*Versioned
	name string
	n    int
}

func (i *linesItem) Render(int) string {
	lines := make([]string, i.n)
	for j := range lines {
		lines[j] = i.name + strconv.Itoa(j)
	}
	return strings.Join(lines, "\n")
}

func TestList_AnchorBelow_GrowingFirstItemKeepsRowsBelow(t *testing.T) {
	t.Parallel()

	top := &linesItem{Versioned: NewVersioned(), name: "a", n: 10}
	below := &linesItem{Versioned: NewVersioned(), name: "b", n: 10}
	l := NewList(top, below)
	l.SetSize(20, 5)
	l.offsetIdx, l.offsetLine = 0, 8
	require.Equal(t, "a8\na9\nb0\nb1\nb2", l.Render())

	// The partly scrolled-out first item grows at its end, as a running
	// subagent does. The rows below it stay put.
	top.n = 14
	top.Bump()
	require.Equal(t, "a12\na13\nb0\nb1\nb2", l.Render())

	top.n = 11
	top.Bump()
	require.Equal(t, "a9\na10\nb0\nb1\nb2", l.Render())
}

func TestList_AnchorBelow_TopAlignedItemIsNotAnchored(t *testing.T) {
	t.Parallel()

	top := &linesItem{Versioned: NewVersioned(), name: "a", n: 2}
	below := &linesItem{Versioned: NewVersioned(), name: "b", n: 10}
	l := NewList(top, below)
	l.SetSize(20, 4)
	require.Equal(t, "a0\na1\nb0\nb1", l.Render())

	top.n = 3
	top.Bump()
	require.Equal(t, "a0\na1\na2\nb0", l.Render())
}

func TestList_KeepScrollPosition_SkipsAnchoring(t *testing.T) {
	t.Parallel()

	top := &linesItem{Versioned: NewVersioned(), name: "a", n: 10}
	below := &linesItem{Versioned: NewVersioned(), name: "b", n: 10}
	l := NewList(top, below)
	l.SetSize(20, 5)
	l.offsetIdx, l.offsetLine = 0, 8
	_ = l.Render()

	l.KeepScrollPosition(func() {
		top.n = 14
		top.Bump()
	})
	require.Equal(t, "a8\na9\na10\na11\na12", l.Render())
}

func TestList_AnchorBelow_StreamingLastItemHoldsPosition(t *testing.T) {
	t.Parallel()

	head := &linesItem{Versioned: NewVersioned(), name: "h", n: 3}
	stream := &linesItem{Versioned: NewVersioned(), name: "a", n: 20}
	l := NewList(head, stream)
	l.SetSize(20, 5)
	l.offsetIdx, l.offsetLine = 1, 6
	require.Equal(t, "a6\na7\na8\na9\na10", l.Render())

	// A streaming reply grows at its end with nothing below it, so the
	// lines being read stay put.
	stream.n = 30
	stream.Bump()
	require.Equal(t, "a6\na7\na8\na9\na10", l.Render())
}

func TestList_AnchorBelow_ItemFillingViewportHoldsPosition(t *testing.T) {
	t.Parallel()

	top := &linesItem{Versioned: NewVersioned(), name: "a", n: 20}
	below := &linesItem{Versioned: NewVersioned(), name: "b", n: 10}
	l := NewList(top, below)
	l.SetSize(20, 5)
	l.offsetIdx, l.offsetLine = 0, 6
	require.Equal(t, "a6\na7\na8\na9\na10", l.Render())

	// Nothing below the item is on screen, so there is nothing to anchor.
	top.n = 25
	top.Bump()
	require.Equal(t, "a6\na7\na8\na9\na10", l.Render())
}

func TestList_AnchorBelow_OnlyGapVisibleHoldsPosition(t *testing.T) {
	t.Parallel()

	top := &linesItem{Versioned: NewVersioned(), name: "a", n: 10}
	below := &linesItem{Versioned: NewVersioned(), name: "b", n: 10}
	l := NewList(top, below)
	l.SetGap(1)
	l.SetSize(20, 5)
	l.offsetIdx, l.offsetLine = 0, 6
	require.Equal(t, "a6\na7\na8\na9\n", l.Render())

	// Only the gap shows under the item, so no rows below need anchoring.
	top.n = 14
	top.Bump()
	require.Equal(t, "a6\na7\na8\na9\na10", l.Render())
}

// TestList_Render_ReusesUnchangedFrame asserts that a Render whose window
// is unchanged returns the last frame without joining it again, and that
// every change to what is visible produces a fresh, correct frame.
func TestList_Render_ReusesUnchangedFrame(t *testing.T) {
	t.Parallel()

	a := newTrackedItem("a", "alpha\nalpha 2\nalpha 3")
	b := newTrackedItem("b", "bravo\nbravo 2")
	c := newTrackedItem("c", "charlie\ncharlie 2\ncharlie 3")
	l := NewList(a, b, c)
	l.SetGap(1)
	l.SetSize(40, 5)

	first := l.Render()
	again := l.Render()
	require.Equal(t, first, again)
	require.Same(t, unsafe.StringData(first), unsafe.StringData(again),
		"an unchanged window must not be joined again")

	// fresh renders the current state with the memo dropped.
	fresh := func() string {
		l.frame.lines = nil
		return l.Render()
	}
	steps := map[string]func(){
		"scroll":     func() { l.ScrollBy(2) },
		"scroll top": func() { l.ScrollToTop() },
		"item edit": func() {
			a.body = "alpha edited\nalpha 2\nalpha 3"
			a.Bump()
		},
		"width":   func() { l.SetSize(30, 5) },
		"height":  func() { l.SetSize(30, 7) },
		"reverse": func() { l.SetReverse(true) },
		"append": func() {
			l.SetReverse(false)
			l.AppendItems(newTrackedItem("d", "delta"))
			l.ScrollToBottom()
		},
		"remove": func() { l.RemoveItem(l.Len() - 1) },
		"set items": func() {
			l.SetItems(newTrackedItem("e", "echo"), b)
		},
	}
	for _, name := range []string{
		"scroll", "scroll top", "item edit", "width", "height", "reverse",
		"append", "remove", "set items",
	} {
		before := l.Render()
		steps[name]()
		got := l.Render()
		require.NotEqual(t, before, got, name)
		require.Equal(t, fresh(), got, name)
	}
}
