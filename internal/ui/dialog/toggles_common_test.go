package dialog

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestTogglesEmptyState verifies the toggles dialogs' empty message is
// spaced from the title and help, and the help lists only esc.
func TestTogglesEmptyState(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	for name, d := range map[string]interface {
		Draw(uv.Screen, uv.Rectangle) *tea.Cursor
	}{
		"mcp":    NewMCPToggles(com, nil),
		"skills": NewSkillsToggles(com, nil),
	} {
		lines := drawFits(t, d, 100, 30)
		var rows []string
		for _, l := range lines {
			if l = strings.TrimSpace(l); l != "" {
				rows = append(rows, strings.Trim(l, "│ "))
			}
		}
		// Border, title, blank, message, blank, help, border.
		require.Lenf(t, rows, 7, "%s:\n%s", name, strings.Join(lines, "\n"))
		require.Empty(t, rows[2], name)
		require.Contains(t, rows[3], "configured", name)
		require.Empty(t, rows[4], name)
		require.Equal(t, "esc exit", rows[5], name)
	}
}

// toggleCase builds a toggles dialog of named items, refreshes its items
// the way the UI does while it is open, and says which action toggling an
// item returns.
type toggleCase struct {
	name    string
	build   func(names ...string) Dialog
	refresh func(d Dialog, names []string)
	toggled func(name string, global bool) Action
}

var toggleCases = []toggleCase{
	{
		"mcp",
		func(names ...string) Dialog {
			items := make([]MCPToggleItem, len(names))
			for i, name := range names {
				items[i] = MCPToggleItem{Name: name, Status: "starting"}
			}
			return newMCPTogglesForTest(items)
		},
		func(d Dialog, names []string) { d.(*MCPToggles).SetItemStatus(names[0], "connected") },
		func(name string, global bool) Action {
			return ActionToggleMCP{Name: name, Disabled: true, Global: global}
		},
	},
	{
		"skills",
		func(names ...string) Dialog {
			items := make([]SkillToggleItem, len(names))
			for i, name := range names {
				items[i] = SkillToggleItem{Name: name}
			}
			return newSkillsTogglesForTest(items)
		},
		func(d Dialog, _ []string) {
			s := d.(*SkillToggles)
			s.SetItems(s.Items())
		},
		func(name string, global bool) Action {
			return ActionToggleSkill{Name: name, Disabled: true, Global: global}
		},
	},
}

func toggleNames(count int) []string {
	names := make([]string, count)
	for i := range names {
		names[i] = fmt.Sprintf("entry-%02d", i)
	}
	return names
}

// TestTogglesMouse checks the pointer in the toggles dialogs: a left click
// toggles the row it lands on and picks the scope it lands on, and the
// wheel scrolls only from the list, beneath rows that clicks still find.
func TestTogglesMouse(t *testing.T) {
	t.Parallel()
	// The short window shows fewer rows, which must not snap back to the
	// cursor after the wheel.
	for _, test := range toggleCases {
		for _, bottom := range []int{30, 15} {
			t.Run(fmt.Sprintf("%s/bottom=%d", test.name, bottom), func(t *testing.T) {
				t.Parallel()
				d := test.build(toggleNames(30)...)
				area := image.Rect(3, 2, 87, bottom)
				painted := func() string { return ansi.Strip(drawScreen(d, area).Render()) }
				row := paintedTextPoint(t, drawScreen(d, area), "entry-01")
				require.Nil(t, d.HandleMsg(tea.MouseClickMsg{X: row.X, Y: row.Y, Button: tea.MouseRight}), "only left clicks toggle")
				require.Nil(t, d.HandleMsg(clickAt(row.Add(image.Pt(0, -2)))), "the blank line above the rows holds none")
				require.Equal(t, test.toggled("entry-01", false), d.HandleMsg(clickAt(row)))

				global := paintedTextPoint(t, drawScreen(d, area), "Global")
				require.Nil(t, d.HandleMsg(clickAt(global)))
				drawScreen(d, area)
				require.Nil(t, d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: global.X, Y: global.Y}, DeltaY: 3}))
				require.Contains(t, painted(), "entry-00", "the wheel leaves the list still from outside it")
				require.Nil(t, d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: row.X, Y: row.Y}, DeltaY: 3}))
				require.NotContains(t, painted(), "entry-02")
				require.Equal(t, test.toggled("entry-04", true), d.HandleMsg(clickAt(paintedTextPoint(t, drawScreen(d, area), "entry-04"))),
					"a click after the wheel toggles the row painted under it, in the clicked scope")
			})
		}
	}
}

// TestTogglesScrollbarDragSurvivesRefresh checks that items refreshed while
// the scrollbar is dragged leave the drag going and the cursor in place.
func TestTogglesScrollbarDragSurvivesRefresh(t *testing.T) {
	t.Parallel()
	for _, test := range toggleCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			names := toggleNames(50)
			d := test.build(names...)
			area := image.Rect(0, 0, 90, 20)
			_, _, thumb := drawScrollbarDialog(t, d, area)
			require.Nil(t, d.HandleMsg(clickAt(thumb.Min)))
			test.refresh(d, names)
			drawScreen(d, area)
			require.Nil(t, d.HandleMsg(tea.MouseMotionMsg{X: thumb.Min.X - 5, Y: thumb.Min.Y + 4, Button: tea.MouseLeft}))
			require.NotContains(t, ansi.Strip(drawScreen(d, area).Render()), "entry-00", "the drag continues")
			require.Nil(t, d.HandleMsg(tea.MouseReleaseMsg{X: thumb.Min.X - 5, Y: thumb.Min.Y + 4, Button: tea.MouseLeft}))
			require.Equal(t, test.toggled("entry-00", false), d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}), "dragging never moves the cursor")
		})
	}
}

func TestTogglesMouseBlurRequiresFocusedDraw(t *testing.T) {
	t.Parallel()
	for _, test := range toggleCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			d := test.build(toggleNames(5)...)
			area := image.Rect(3, 2, 87, 30)
			click := clickAt(paintedTextPoint(t, drawScreen(d, area), "entry-01"))
			d.HandleMsg(tea.BlurMsg{})
			drawScreen(d, area)
			require.Nil(t, d.HandleMsg(click), "covered or unfocused draws must not rearm rows")
			d.HandleMsg(tea.FocusMsg{})
			require.Nil(t, d.HandleMsg(click), "focus requires a fresh visible draw")
			drawScreen(d, area)
			require.Equal(t, test.toggled("entry-01", false), d.HandleMsg(click))
		})
	}
}
