package dialog

import (
	"image"
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func sameRGB(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	return ar == br && ag == bg && ab == bb
}

func TestPickerHoverLightsTheRowUnderThePointer(t *testing.T) {
	t.Parallel()

	d := newSessionMouseDialog(t, testSessions(3), "s00")
	area := image.Rect(0, 0, 80, 30)
	scr := uv.NewScreenBuffer(80, 30)
	d.Draw(scr, area)
	rows := d.pointer.rows

	require.False(t, d.Hover(rows.Min.X+2, rows.Min.Y), "the selected row is drawn selected, not lit")
	require.True(t, d.Hover(rows.Min.X+2, rows.Min.Y+1), "moving onto another row lights it")
	d.Draw(scr, area)
	require.False(t, d.Hover(rows.Min.X+5, rows.Min.Y+1), "moving along the lit row changes nothing")

	hover := d.com.Styles.Dialog.HoverItem.GetBackground()
	require.True(t, sameRGB(hover, scr.CellAt(rows.Min.X, rows.Min.Y+1).Style.Bg), "the lit row starts lit")
	require.True(t, sameRGB(hover, scr.CellAt(rows.Min.X+d.list.Width()-1, rows.Min.Y+1).Style.Bg), "the lit row ends lit")
	require.False(t, sameRGB(hover, scr.CellAt(rows.Min.X, rows.Min.Y+2).Style.Bg), "the other rows stay unlit")

	require.True(t, d.Hover(0, 0), "leaving the dialog puts the row out")
	d.Draw(scr, area)
	require.False(t, sameRGB(hover, scr.CellAt(rows.Min.X, rows.Min.Y+1).Style.Bg))
}

func TestPickerScrollbarDrags(t *testing.T) {
	t.Parallel()

	d := newSessionMouseDialog(t, testSessions(40), "s00")
	area := image.Rect(0, 0, 80, 30)
	scr := uv.NewScreenBuffer(80, 30)
	d.Draw(scr, area)
	rows := d.pointer.rows
	barX := rows.Min.X + d.list.Width()
	require.Equal(t, styles.ScrollbarThumb, scr.CellAt(barX, rows.Min.Y).Content, "the bar is drawn right of the rows")
	maxTop := d.list.TotalHeight() - d.list.Height()

	require.True(t, d.Hover(barX, rows.Min.Y), "the bar lights up under the pointer")
	d.Draw(scr, area)
	require.Equal(t, styles.ScrollbarLit, scr.CellAt(barX, rows.Min.Y).Content)

	require.Nil(t, d.HandleMsg(click(barX, rows.Min.Y, tea.MouseLeft)))
	require.Zero(t, d.list.Offset(), "grabbing the thumb does not move it")
	d.HandleMsg(tea.MouseMotionMsg{X: barX + 9, Y: rows.Max.Y - 1, Button: tea.MouseLeft})
	require.Equal(t, maxTop, d.list.Offset(), "dragging the thumb down the track, even off the bar, scrolls")
	d.HandleMsg(tea.MouseReleaseMsg{X: barX + 9, Y: rows.Max.Y - 1, Button: tea.MouseLeft})
	require.False(t, d.pointer.bar.Dragging())
	d.HandleMsg(tea.MouseMotionMsg{X: barX, Y: rows.Min.Y, Button: tea.MouseLeft})
	require.Equal(t, maxTop, d.list.Offset(), "the release ends the drag")

	d.Draw(scr, area)
	require.Equal(t, maxTop, d.list.Offset(), "drawing keeps where the bar scrolled to")
	require.Equal(t, "s00", d.selectedSessionItem().ID(), "the bar does not move the selection")

	d.HandleMsg(click(barX, rows.Min.Y, tea.MouseLeft))
	d.HandleMsg(tea.MouseReleaseMsg{X: barX, Y: rows.Min.Y, Button: tea.MouseLeft})
	require.Zero(t, d.list.Offset(), "a press on the track brings the thumb there")
}

func TestPickerClickOutsideActsLikeEsc(t *testing.T) {
	t.Parallel()

	d := newSessionMouseDialog(t, testSessions(40), "s00")
	area := image.Rect(0, 0, 80, 30)
	scr := uv.NewScreenBuffer(80, 30)
	d.Draw(scr, area)

	d.HandleMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.Equal(t, sessionsModeDeleting, d.sessionsMode)
	d.Draw(scr, area)
	rows := d.pointer.rows
	require.False(t, d.Hover(rows.Min.X+2, rows.Min.Y+1), "rows do not light up while asking to confirm")
	d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: rows.Min.X + 2, Y: rows.Min.Y + 1}, DeltaY: 3})
	require.Zero(t, d.list.Offset(), "the wheel does not scroll while asking to confirm")
	require.Nil(t, d.HandleMsg(click(rows.Min.X+2, rows.Min.Y+1, tea.MouseLeft)))
	require.Equal(t, "s00", d.selectedSessionItem().ID(), "rows do not take clicks while asking to confirm")

	require.Nil(t, d.HandleMsg(click(0, 0, tea.MouseLeft)))
	require.Equal(t, sessionsModeNormal, d.sessionsMode, "a click outside cancels like esc")
	require.IsType(t, ActionClose{}, d.HandleMsg(click(0, 0, tea.MouseLeft)), "a click outside closes like esc")
}

func TestThemeClickPreviewsAndDoubleClickSwitches(t *testing.T) {
	t.Parallel()

	th := NewTheme(newPickerTestCommon())
	area := image.Rect(0, 0, 100, 30)
	th.Draw(uv.NewScreenBuffer(100, 30), area)
	rows := th.pointer.rows

	var at image.Point
	var name string
	for y := rows.Min.Y; y < rows.Max.Y && name == ""; y++ {
		idx, _ := th.list.ItemIndexAtPosition(0, y-rows.Min.Y)
		if item, ok := th.list.ItemAt(idx).(*ThemeItem); ok && idx != th.list.Selected() && item.name != newThemeItemName {
			at, name = image.Pt(rows.Min.X+2, y), item.name
		}
	}
	require.NotEmpty(t, name, "a theme other than the selected one is shown")

	action := th.HandleMsg(click(at.X, at.Y, tea.MouseLeft))
	require.Equal(t, ActionPreviewTheme{Theme: name}, action, "a click previews the theme")
	require.False(t, Activates(action), "a preview leaves the second click of a double click to the dialog")
	require.Equal(t, ActionSwitchTheme{Theme: name}, th.HandleMsg(click(at.X, at.Y, tea.MouseLeft)),
		"a double click picks the theme like enter")
}

func TestPickerWheelOutlastsKeepingTheSelectionInView(t *testing.T) {
	t.Parallel()

	th := NewTheme(newPickerTestCommon())
	area := image.Rect(0, 0, 100, 12)
	scr := uv.NewScreenBuffer(100, 12)
	th.list.SetSelected(th.list.Len() - 1)
	th.Draw(scr, area)
	require.True(t, th.list.SelectedItemInView())
	rows := th.pointer.rows

	th.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: rows.Min.X + 2, Y: rows.Min.Y}, DeltaY: float64(-th.list.Offset())})
	require.Zero(t, th.list.Offset())
	require.False(t, th.list.SelectedItemInView(), "the wheel scrolled the selection out of view")
	th.Draw(scr, area)
	require.Zero(t, th.list.Offset(), "drawing keeps where the wheel scrolled to")
}

// BenchmarkPickerPointerMotion is the pointer moving over the rows of a
// picker with no button down: each report that lights another row redraws
// the dialog.
func BenchmarkPickerPointerMotion(b *testing.B) {
	d := newSessionMouseDialog(b, testSessions(100), "s00")
	area := image.Rect(0, 0, 80, 30)
	scr := uv.NewScreenBuffer(80, 30)
	d.Draw(scr, area)
	rows := d.pointer.rows
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if d.Hover(rows.Min.X+2+i%7, rows.Min.Y+i%rows.Dy()) {
			d.Draw(scr, area)
		}
	}
}
