package dialog

import (
	"image"
	"image/color"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func themeMousePicker() *Theme {
	th := NewTheme(testCommon())
	item := func(name, label string) *ThemeItem {
		return &ThemeItem{Versioned: &list.Versioned{}, name: name, label: label, t: th.com.Styles}
	}
	th.list.SetItems(
		item(newThemeItemName, "New Theme..."),
		&themeSpacer{Versioned: &list.Versioned{}, height: 1},
		&ThemeSectionHeader{Versioned: &list.Versioned{}, title: "System", t: th.com.Styles},
		item("alpha", "Alpha"), item("bravo", "Bravo"), item("charlie", "Charlie"),
	)
	th.list.SetSelected(3)
	th.list.ScrollToTop()
	return th
}

func TestThemeEditorClickSelectsPaintedSlot(t *testing.T) {
	t.Parallel()
	ed := NewThemeEditor(testCommon(), "charmtone-panther")
	// Narrow rows must not wrap and shift the slots below them.
	area := image.Rect(7, 4, 42, 20)
	accent := color.RGBAModel.Convert(ed.com.Styles.Dialog.SelectedItem.GetBackground())
	isCursor := func(p image.Point) bool {
		bg := drawScreen(ed, area).CellAt(p.X, p.Y).Style.Bg
		return bg != nil && color.RGBAModel.Convert(bg) == accent
	}
	scr := drawScreen(ed, area)
	first := paintedTextPoint(t, scr, "primary")
	target := paintedTextPoint(t, scr, "accent")

	ed.HandleMsg(keyMsg('z'))
	drawScreen(ed, area)
	require.Nil(t, ed.HandleMsg(clickAt(target)), "an invalid draft keeps the cursor on its slot")
	require.True(t, isCursor(first))
	require.False(t, isCursor(target))

	ed.HandleMsg(tea.KeyPressMsg{Code: tea.KeyBackspace})
	drawScreen(ed, area)
	require.Nil(t, ed.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: first.X, Y: first.Y}, DeltaY: 3}))
	target = paintedTextPoint(t, drawScreen(ed, area), "fg_subtle")
	require.IsType(t, ActionPreviewThemePalette{}, ed.HandleMsg(clickAt(target)))
	require.True(t, isCursor(target), "a click after the wheel selects the slot painted under it")
}

// A double click on a theme previews it, then applies it. The preview is not
// an activation, so the double-click guard lets the second click through.
func TestThemeDoubleClickApplies(t *testing.T) {
	t.Parallel()
	th := themeMousePicker()
	area := image.Rect(7, 4, 97, 34)
	bravo := paintedTextPoint(t, drawScreen(th, area), "Bravo")
	preview := th.HandleMsg(clickAt(bravo))
	require.IsType(t, ActionPreviewTheme{}, preview)
	require.False(t, Activates(preview))
	drawScreen(th, area)
	require.Equal(t, ActionSwitchTheme{Theme: "bravo"}, th.HandleMsg(clickAt(bravo)))

	// New Theme has nothing to preview, so one click opens it directly.
	newTheme := paintedTextPoint(t, drawScreen(th, area), "New Theme...")
	require.Equal(t, ActionOpenDialog{ThemeNewID}, th.HandleMsg(clickAt(newTheme)))
}

func TestThemeMouseRebuildPreservesFilter(t *testing.T) {
	t.Parallel()
	th := NewTheme(testCommon())
	for _, r := range "zzzz" {
		th.HandleMsg(keyMsg(r))
	}
	th.RefreshThemes("")
	scr := drawScreen(th, image.Rect(7, 4, 97, 34))
	require.NotContains(t, ansi.Strip(scr.Render()), "keanu", "rebuilding keeps the typed filter")
}

// TestPendingDeleteRowContrast checks the rows of a list with a current
// entry while a delete is pending: the target is painted as danger, even
// when it is the current entry, and the current entry keeps the accent.
func TestPendingDeleteRowContrast(t *testing.T) {
	// Deleting needs user themes, so this test points the global config at
	// a temporary directory and cannot run in parallel.
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	for _, name := range []string{"active-theme", "other-theme"} {
		path, err := styles.ThemePath(name)
		require.NoError(t, err)
		require.NoError(t, styles.SaveThemeFile(path, &styles.ThemeFile{Base: "keanu"}))
	}
	// Keanu's danger and accent colours differ from each other.
	palette, err := styles.LoadTheme("keanu")
	require.NoError(t, err)
	themes := func(*testing.T) Dialog {
		return NewTheme(&common.Common{Styles: &palette, Workspace: &scrollbarWorkspace{configuration: &config.Config{
			Options: &config.Options{TUI: &config.TUIOptions{ActiveTheme: "active-theme"}},
		}}})
	}
	sessions := func(t *testing.T) Dialog {
		d, err := NewSessions(&common.Common{Styles: &palette, Workspace: &sessionMouseWorkspace{sessions: []session.Session{
			{ID: "active", Title: "Open session", UpdatedAt: time.Now().Add(-time.Hour).Unix()},
			{ID: "other", Title: "Other session", UpdatedAt: time.Now().Add(-24 * time.Hour).Unix()},
		}}}, "active")
		require.NoError(t, err)
		return d
	}
	for _, test := range []struct {
		name  string
		build func(*testing.T) Dialog
		// current and other are the painted label and hint of the current
		// row and of the row below it. The cursor starts on the current row.
		current, other []string
		targetOther    bool
	}{
		{"sessions/target current", sessions, []string{"Open session", "1 hour ago"}, []string{"Other session", "1 day ago"}, false},
		{"sessions/target other", sessions, []string{"Open session", "1 hour ago"}, []string{"Other session", "1 day ago"}, true},
		{"theme/target current", themes, []string{"active-theme", "current"}, []string{"other-theme"}, false},
		{"theme/target other", themes, []string{"active-theme", "current"}, []string{"other-theme"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := test.build(t)
			area := image.Rect(0, 0, 100, 45)
			drawScreen(d, area)
			target, rest := test.current, test.other
			if test.targetOther {
				target, rest = rest, target
				d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
			}
			require.Nil(t, d.HandleMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}))
			scr := drawScreen(d, area)
			for _, label := range target {
				requirePickerPaint(t, scr, label, palette.Dialog.Sessions.DeletingItemFocused)
			}
			if test.targetOther {
				for _, label := range test.current {
					requirePickerPaint(t, scr, label, palette.Dialog.SelectedItem)
				}
			}
			point := paintedTextPoint(t, scr, rest[0])
			require.Nil(t, d.HandleMsg(motionAt(point)))
			require.Nil(t, d.HandleMsg(clickAt(point)))
			require.Equal(t, scr.Render(), drawScreen(d, area).Render(), "the pointer never hovers or retargets a pending delete")
			d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
			requirePickerPaint(t, drawScreen(d, area), test.current[0], palette.Dialog.SelectedItem)
		})
	}
}
