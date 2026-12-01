package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

func newPasteTestUI() *UI {
	u := newTestUI()
	u.dialog = dialog.NewOverlay()
	u.updateLayoutAndSize()
	return u
}

func TestPasteLabelThreshold(t *testing.T) {
	t.Parallel()

	_, ok := pasteLabel("one\ntwo")
	require.False(t, ok, "two lines should stay inline")

	label, ok := pasteLabel("one\ntwo\nthree")
	require.True(t, ok)
	require.Equal(t, "[Pasted ~3 lines]", label)

	_, ok = pasteLabel(strings.Repeat("a", pasteUnitThreshold))
	require.False(t, ok, "150 UTF-16 units is still inline")

	label, ok = pasteLabel(strings.Repeat("a", pasteUnitThreshold+1))
	require.True(t, ok)
	require.Equal(t, "[Pasted ~1 lines]", label)

	_, ok = pasteLabel("   ")
	require.False(t, ok, "whitespace should not collapse")
}

func TestHandlePasteCollapsesLargeText(t *testing.T) {
	t.Parallel()

	u := newPasteTestUI()
	text := "first\nsecond\nthird"
	_ = u.handlePasteMsg(tea.PasteMsg{Content: text})

	require.Equal(t, "[Pasted ~3 lines] ", u.textarea.Value())
	require.Len(t, u.pastes.blocks, 1)
	require.Equal(t, text, strings.TrimSpace(u.expandPastedText(u.textarea.Value())))
}

func TestRepeatedPasteExpandsLabel(t *testing.T) {
	t.Parallel()

	u := newPasteTestUI()
	text := "first\nsecond\nthird"
	_ = u.handlePasteMsg(tea.PasteMsg{Content: text})
	_ = u.handlePasteMsg(tea.PasteMsg{Content: text})

	require.Equal(t, text, strings.TrimSpace(u.textarea.Value()))
	require.Empty(t, u.pastes.blocks)
}

func TestPasteStoreExpandsInInsertionOrder(t *testing.T) {
	t.Parallel()

	var store pasteStore
	store.add("[Pasted ~3 lines]", "A", 0)
	store.add("[Pasted ~3 lines]", "B", 20)

	require.Equal(t, "A and B", store.expand("[Pasted ~3 lines] and [Pasted ~3 lines]"))
}

func TestPasteStoreExpandsSelection(t *testing.T) {
	t.Parallel()

	var store pasteStore
	store.add("[Pasted ~3 lines]", "x\ny\nz", 0)

	text := "A [Pasted ~3 lines] Z"
	start := strings.Index(text, "[")
	end := start + len("[Pasted ~3 lines]")

	require.Equal(t, "x\ny\nz", store.expandRange(text, start, end))
	require.Equal(t, "A x\ny\nz Z", store.expand(text))
}

func TestCopySelectionExpandsPastedText(t *testing.T) {
	t.Parallel()

	u := newPasteTestUI()
	text := "first\nsecond\nthird"
	_ = u.handlePasteMsg(tea.PasteMsg{Content: text})
	u.textarea.SelectAll()

	require.Equal(t, text, strings.TrimSpace(u.selectedPasteText()))
}
