package dialog

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/stretchr/testify/require"
)

func newPickerTestCommands(t *testing.T) *Commands {
	t.Helper()
	c, err := NewCommands(newPickerTestCommon(), "", false, false, false, false, nil, nil)
	require.NoError(t, err)
	return c
}

// TestCommandsResizeKeepsFilter verifies resizing the terminal does not
// clear what the user typed into the command filter.
func TestCommandsResizeKeepsFilter(t *testing.T) {
	t.Parallel()
	c := newPickerTestCommands(t)
	drawFits(t, c, 100, 30)
	for _, r := range "sess" {
		c.HandleMsg(keyMsg(r))
	}
	filtered := len(c.list.FilteredItems())
	text := strings.Join(drawFits(t, c, 90, 30), "\n")
	require.Equal(t, "sess", c.input.Value())
	require.Contains(t, text, "> sess")
	require.Len(t, c.list.FilteredItems(), filtered)
}

// TestCommandsShowsScrollbar verifies the command list shows a scrollbar
// when it overflows, like the other pickers.
func TestCommandsShowsScrollbar(t *testing.T) {
	t.Parallel()
	c := newPickerTestCommands(t)
	text := strings.Join(drawFits(t, c, 100, 12), "\n")
	require.Contains(t, text, "┃")
}

// TestCommandsHelpHidesTabWithoutLists verifies tab is only advertised
// when there are other command lists to switch to, after enter and esc.
func TestCommandsHelpHidesTabWithoutLists(t *testing.T) {
	t.Parallel()
	c := newPickerTestCommands(t)
	text := strings.Join(drawFits(t, c, 100, 30), "\n")
	require.NotContains(t, text, "tab")
	require.Contains(t, text, "esc")

	c, err := NewCommands(newPickerTestCommon(), "", false, false, false, false,
		[]commands.CustomCommand{{ID: "user:hi", Name: "hi"}}, nil)
	require.NoError(t, err)
	help := c.ShortHelp()
	require.Equal(t, "tab", help[len(help)-1].Help().Key)
}

func TestCommands_SubMenuNavigation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		keys       []tea.KeyPressMsg
		wantStack  int
		wantBread  []string
		wantClose  bool
		wantAction bool
	}{
		{
			name:      "enter parent pushes sub-menu, no action fires",
			keys:      []tea.KeyPressMsg{{Code: tea.KeyEnter}},
			wantStack: 1,
			wantBread: []string{"Parent"},
		},
		{
			name:      "esc in sub-menu pops back",
			keys:      []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: tea.KeyEscape}},
			wantStack: 0,
			wantBread: []string{},
		},
		{
			name:      "backspace in sub-menu pops back",
			keys:      []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: tea.KeyBackspace}},
			wantStack: 0,
			wantBread: []string{},
		},
		{
			name:      "esc at top level closes dialog",
			keys:      []tea.KeyPressMsg{{Code: tea.KeyEscape}},
			wantStack: 0,
			wantClose: true,
		},
		{
			name:       "leaf child action fires on enter",
			keys:       []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: tea.KeyEnter}, {Code: tea.KeyEnter}},
			wantStack:  2,
			wantBread:  []string{"Parent", "Child A"},
			wantAction: true,
		},
		{
			name:      "nested sub-menu pushes twice",
			keys:      []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: tea.KeyEnter}},
			wantStack: 2,
			wantBread: []string{"Parent", "Child A"},
		},
		{
			name:      "pop from nested restores to first sub-menu",
			keys:      []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: tea.KeyEnter}, {Code: tea.KeyEscape}},
			wantStack: 1,
			wantBread: []string{"Parent"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := setupMenuHierarchy(t)

			var gotAction Action
			for _, k := range tc.keys {
				gotAction = c.HandleMsg(k)
			}

			require.Equal(t, tc.wantStack, len(c.menuStack), "menu stack depth")
			require.Equal(t, tc.wantBread, c.breadcrumb, "breadcrumb")

			if tc.wantClose {
				_, ok := gotAction.(ActionClose)
				require.True(t, ok, "expected ActionClose")
			}
			if tc.wantAction {
				require.NotNil(t, gotAction, "expected an action to fire")
				_, ok := gotAction.(ActionNewSession)
				require.True(t, ok, "expected ActionNewSession from leaf")
			}
		})
	}
}

func TestCommands_FilterScopedToCurrentLevel(t *testing.T) {
	t.Parallel()

	c := setupMenuHierarchy(t)

	// Navigate into the sub-menu.
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, c.inSubMenu())

	// Type a filter that matches a child but not the parent.
	c.HandleMsg(keyMsg('a'))

	filtered := c.list.FilteredItems()
	// Should have at least one item (Child A matches "a").
	require.NotEmpty(t, filtered)

	// None of the filtered items should be the parent.
	for _, item := range filtered {
		if ci, ok := item.(*CommandItem); ok {
			require.NotEqual(t, ci.id, "parent", "filter should not show parent items")
		}
	}
}

func TestCommands_TabDisabledInSubMenu(t *testing.T) {
	t.Parallel()

	c := setupMenuHierarchy(t)
	require.False(t, c.inSubMenu())

	// Tab normally cycles command types (no-op here since no custom commands).
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, SystemCommands, c.selected)

	// Navigate into sub-menu.
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, c.inSubMenu())

	// Tab should be a no-op while in sub-menu (selected stays SystemCommands).
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, SystemCommands, c.selected)
}

func TestCommands_LeafEnterFiresActionAndCloses(t *testing.T) {
	t.Parallel()

	c := newPickerTestCommands(t)

	// Add a leaf item to the system commands.
	leaf := NewCommandItem(c.com.Styles, "leaf", "Leaf Item", "", ActionNewSession{})
	items := make([]list.FilterableItem, 1)
	items[0] = leaf
	c.list.SetItems(items...)
	c.list.SetSelected(0)

	action := c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	_, ok := action.(ActionNewSession)
	require.True(t, ok, "leaf item should fire its action")
}

func TestCommands_BreadcrumbDraw(t *testing.T) {
	t.Parallel()

	c := setupMenuHierarchy(t)
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, c.inSubMenu())
	require.Equal(t, []string{"Parent"}, c.breadcrumb)

	// The title shows the path and replaces the list switcher, since tab
	// does nothing inside a sub-menu.
	text := strings.Join(drawFits(t, c, 100, 30), "\n")
	require.Contains(t, text, "Commands ▸ Parent")
	require.NotContains(t, text, "System")
	require.Contains(t, text, "backspace")

	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	text = strings.Join(drawFits(t, c, 100, 30), "\n")
	require.NotContains(t, text, "▸")
	require.NotContains(t, text, "backspace")
}

// TestCommands_PopRestoresFullParentList verifies popping a sub-menu brings
// back every top-level item, not only those matching an earlier filter.
func TestCommands_PopRestoresFullParentList(t *testing.T) {
	t.Parallel()

	c := newPickerTestCommands(t)

	leaf := NewCommandItem(c.com.Styles, "leaf", "Leaf", "", ActionNewSession{})
	parent := NewCommandItem(c.com.Styles, "parent", "Alpha", "", nil).WithChildren(leaf)
	sibling := NewCommandItem(c.com.Styles, "sibling", "Zulu", "", ActionNewSession{})

	items := []list.FilterableItem{parent, sibling}
	c.list.SetItems(items...)
	c.list.SetSelected(0)

	// Filter so only the parent ("Alpha") matches, leaving the sibling hidden.
	c.HandleMsg(keyMsg('a'))
	require.Len(t, c.list.FilteredItems(), 1, "filter should narrow to the parent")

	// Enter the parent's sub-menu, then pop back to the top level.
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, c.inSubMenu())
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, c.inSubMenu())

	// Both top-level items must be restored — not just the previously-filtered
	// subset. Regression guard for pushMenu snapshotting FilteredItems() while a
	// filter was active.
	require.Len(t, c.list.FilteredItems(), 2, "popping should restore the full parent list")
}

func TestCommands_BackspaceEditsTopLevelFilter(t *testing.T) {
	t.Parallel()

	c := newPickerTestCommands(t)

	// Type into the top-level type-ahead filter.
	c.HandleMsg(keyMsg('m'))
	c.HandleMsg(keyMsg('c'))
	c.HandleMsg(keyMsg('p'))
	require.Equal(t, "mcp", c.input.Value())
	require.False(t, c.inSubMenu())

	// Backspace at the top level must edit the filter, not be swallowed by the
	// Back (pop-sub-menu) key binding. Regression guard for the case matching
	// backspace unconditionally.
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyBackspace})
	require.False(t, c.inSubMenu())
	require.Equal(t, "mc", c.input.Value(), "backspace should delete a char from the top-level filter")
}

func setupMenuHierarchy(t *testing.T) *Commands {
	t.Helper()
	// The only top-level item is a parent whose first child is itself a
	// parent of a leaf.
	c := newPickerTestCommands(t)

	leaf := NewCommandItem(c.com.Styles, "leaf", "Leaf", "", ActionNewSession{})
	nestedParent := NewCommandItem(c.com.Styles, "child_a", "Child A", "", nil).WithChildren(leaf)
	leaf2 := NewCommandItem(c.com.Styles, "child_b", "Child B", "", ActionNewSession{})
	parent := NewCommandItem(c.com.Styles, "parent", "Parent", "", nil).WithChildren(nestedParent, leaf2)

	items := make([]list.FilterableItem, 1)
	items[0] = parent
	c.list.SetItems(items...)
	c.list.SetSelected(0)
	return c
}

// TestCommands_ResizeKeepsSubMenu verifies resizing while inside a sub-menu
// neither leaves it nor shows a stale top-level list once popped.
func TestCommands_ResizeKeepsSubMenu(t *testing.T) {
	t.Parallel()
	c := newPickerTestCommands(t)
	drawFits(t, c, 100, 30)
	top := len(c.list.FilteredItems())
	parent := NewCommandItem(c.com.Styles, "parent", "Parent", "", nil).WithChildren(
		NewCommandItem(c.com.Styles, "leaf", "Leaf", "", ActionNewSession{}),
	)
	c.list.SetItems(parent)
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, c.inSubMenu())

	drawFits(t, c, 90, 30)
	require.True(t, c.inSubMenu(), "resize should not leave the sub-menu")
	require.Len(t, c.list.FilteredItems(), 1)

	// Popping restores the saved list, and the next draw rebuilds the system
	// list for the new width.
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, c.inSubMenu())
	require.Len(t, c.list.FilteredItems(), 1, "the saved list comes back first")
	text := strings.Join(drawFits(t, c, 90, 30), "\n")
	require.Len(t, c.list.FilteredItems(), top)
	require.Contains(t, text, "New Session")
}
