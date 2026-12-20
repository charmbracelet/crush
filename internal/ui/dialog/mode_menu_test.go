package dialog

import (
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// newTestModeMenu draws a mode menu opened from a badge in the bottom-left
// corner of a w×h screen, as the status bar puts it.
func newTestModeMenu(t *testing.T, current Mode, w, h int, pressed bool) (*ModeMenu, uv.ScreenBuffer) {
	t.Helper()
	sty := styles.CharmtonePantera()
	d := NewModeMenu(&common.Common{Styles: &sty}, current, ModeNormal, image.Pt(1, h-2), pressed)
	return d, drawModeMenu(d, w, h)
}

func drawModeMenu(d *ModeMenu, w, h int) uv.ScreenBuffer {
	scr := uv.NewScreenBuffer(w, h)
	d.Draw(scr, image.Rect(0, 0, w, h))
	return scr
}

func modeKey(s string) tea.KeyPressMsg {
	switch s {
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

// modePoint is a cell inside the rows mode m was drawn on.
func modePoint(d *ModeMenu, m Mode) (int, int) {
	r := d.rows[m]
	return r.Min.X + r.Dx()/2, r.Max.Y - 1
}

func click(x, y int, button tea.MouseButton) tea.MouseClickMsg {
	return tea.MouseClickMsg(tea.Mouse{X: x, Y: y, Button: button})
}

func TestModeMenuOpensUpFromTheBadge(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	require.Equal(t, 1, d.frame.Min.X, "the menu lines up with the badge")
	require.Equal(t, 38, d.frame.Max.Y, "the menu sits right on top of the badge")
	require.True(t, d.HandlesHover(), "the menu focuses the mode under the pointer")
}

// The rows the menu hit tests must be the rows it paints each mode on, so a
// click lands on the mode under the pointer.
func TestModeMenuHitRowsMatchWhatIsDrawn(t *testing.T) {
	t.Parallel()

	d, scr := newTestModeMenu(t, ModeYolo, 100, 40, false)
	lines := strings.Split(screenText(scr), "\n")
	for m, o := range modeOptions {
		r := d.rows[m]
		require.Contains(t, lines[r.Min.Y], Mode(m).title(), "first row of %s", o.name)
		require.Contains(t, lines[r.Max.Y-1], o.desc, "last row of %s", o.name)
	}
	require.Contains(t, lines[d.rows[ModeYolo].Min.Y], "YOLO MODE ✓", "the current mode is checked after its name")
	require.NotContains(t, lines[d.rows[ModeNormal].Min.Y], "✓")
}

// The check mark is green whatever the mode it marks.
func TestModeMenuCheckIsAlwaysGreen(t *testing.T) {
	t.Parallel()

	for m := range modeOptions {
		d, scr := newTestModeMenu(t, Mode(m), 100, 40, false)
		cell := findCell(t, scr, d.rows[m].Min.Y, "✓")
		require.Equal(t, color.RGBAModel.Convert(d.com.Styles.Dialog.ModeMenu.Check.GetForeground()),
			color.RGBAModel.Convert(cell.Style.Fg), modeOptions[m].name)
	}
}

// The frame and its title keep one color whichever mode is focused.
func TestModeMenuFrameKeepsOneColor(t *testing.T) {
	t.Parallel()

	var want color.Color
	for m := range modeOptions {
		d, scr := newTestModeMenu(t, Mode(m), 100, 40, false)
		y := d.frame.Min.Y
		corner := color.RGBAModel.Convert(findCell(t, scr, y, "╭").Style.Fg)
		if want == nil {
			want = corner
		}
		require.Equal(t, want, corner, modeOptions[m].name)
		require.Equal(t, want, color.RGBAModel.Convert(findCell(t, scr, y, "M").Style.Fg), "the title matches the border")
	}
}

// The focused mode's name takes its accent; nothing else in the menu
// changes color with the focus.
func TestModeMenuFocusTintsTheName(t *testing.T) {
	t.Parallel()

	rgba := func(c color.Color) color.Color { return color.RGBAModel.Convert(c) }
	d, scr := newTestModeMenu(t, ModeSysadmin, 100, 40, false)
	focused := findCell(t, scr, d.rows[ModeSysadmin].Min.Y, "S")
	require.Equal(t, rgba(d.accent(ModeSysadmin)), rgba(focused.Style.Fg))
	require.Nil(t, focused.Style.Bg, "the focused mode has no raised background")
	other := findCell(t, scr, d.rows[ModePlan].Min.Y, "P")
	require.Equal(t, rgba(d.com.Styles.Dialog.ModeMenu.Name.GetForeground()), rgba(other.Style.Fg))

	descY := func(m Mode) int { return d.rows[m].Max.Y - 1 }
	require.Equal(t, rgba(findCell(t, scr, descY(ModePlan), "P").Style.Fg),
		rgba(findCell(t, scr, descY(ModeSysadmin), "N").Style.Fg), "descriptions keep one color")
}

// findCell returns the first cell on row y that holds content.
func findCell(t *testing.T, scr uv.ScreenBuffer, y int, content string) *uv.Cell {
	t.Helper()
	for x := range scr.Width() {
		if c := scr.CellAt(x, y); c != nil && c.Content == content {
			return c
		}
	}
	t.Fatalf("%q is not on row %d", content, y)
	return nil
}

// The frame always lands whole on screen; without room to say what each
// mode does, the menu lists just the names.
func TestModeMenuFitsTheScreen(t *testing.T) {
	t.Parallel()

	for _, size := range []struct{ w, h int }{{120, 40}, {60, 20}, {30, 12}, {20, 8}} {
		sty := styles.CharmtonePantera()
		d := NewModeMenu(&common.Common{Styles: &sty}, ModeNormal, ModeNormal, image.Pt(1, size.h-2), false)
		lines := drawFits(t, d, size.w, size.h)
		text := strings.Join(lines, "\n")
		for _, o := range modeOptions {
			require.Contains(t, text, strings.ToUpper(o.name), "%dx%d", size.w, size.h)
		}
		if size.h < 15 {
			require.NotContains(t, text, modeOptions[ModeNormal].desc, "%dx%d", size.w, size.h)
		}
	}
}

func TestModeMenuKeys(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	require.Equal(t, ModeNormal, d.selected, "the current mode starts focused")

	require.Nil(t, d.HandleMsg(modeKey("up")))
	require.Equal(t, ModeAuto, d.selected, "up wraps to the last mode")
	require.Nil(t, d.HandleMsg(modeKey("down")))
	require.Equal(t, ModeNormal, d.selected, "down wraps to the first mode")
	require.Nil(t, d.HandleMsg(modeKey("j")))
	require.Nil(t, d.HandleMsg(modeKey("j")))
	require.Equal(t, ModeYolo, d.selected)
	require.Nil(t, d.HandleMsg(modeKey("k")))
	require.Equal(t, ModePlan, d.selected)

	require.Equal(t, ActionSelectMode{Mode: ModePlan}, d.HandleMsg(modeKey("enter")))
	for i, want := range []Mode{ModeNormal, ModePlan, ModeYolo, ModeSysadmin, ModeAuto} {
		require.Equal(t, ActionSelectMode{Mode: want}, d.HandleMsg(modeKey(string(rune('1'+i)))))
	}
	require.Nil(t, d.HandleMsg(modeKey("6")))
	require.IsType(t, ActionClose{}, d.HandleMsg(modeKey("esc")))
}

// Auto comes after the cycle's modes and sysadmin, so it is only ever picked
// on purpose, and it says what it does like the rest.
func TestModeMenuListsAutoLast(t *testing.T) {
	t.Parallel()

	require.Equal(t, "Auto", ModeAuto.String())
	require.Equal(t, len(modeOptions)-1, int(ModeAuto))
	require.Equal(t, "The small model approves requests that look safe. The rest ask.", modeOptions[ModeAuto].desc)
}

func TestModeMenuMouse(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)

	x, y := modePoint(d, ModeSysadmin)
	require.Nil(t, d.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y})))
	require.Equal(t, ModeSysadmin, d.selected, "hovering a mode focuses it")
	// The padding beside a mode is part of it.
	require.Nil(t, d.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: d.frame.Min.X + 1, Y: d.rows[ModePlan].Min.Y})))
	require.Equal(t, ModePlan, d.selected)
	require.Nil(t, d.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: 90, Y: 5})))
	require.Equal(t, ModePlan, d.selected, "leaving the menu keeps the focus")

	x, y = modePoint(d, ModeYolo)
	require.Equal(t, ActionSelectMode{Mode: ModeYolo}, d.HandleMsg(click(x, y, tea.MouseLeft)))
	require.Equal(t, ActionSetDefaultMode{Mode: ModeYolo}, d.HandleMsg(click(x, y, tea.MouseRight)),
		"a right-click makes the mode the default")
	require.Nil(t, d.HandleMsg(click(x, y, tea.MouseMiddle)), "other buttons do nothing")
	require.Nil(t, d.HandleMsg(click(d.frame.Min.X+3, d.frame.Min.Y, tea.MouseRight)),
		"a right-click off the modes does nothing")
	require.Nil(t, d.HandleMsg(click(d.frame.Min.X+3, d.frame.Min.Y, tea.MouseLeft)), "the title is not a mode")

	require.IsType(t, ActionClose{}, d.HandleMsg(click(90, 5, tea.MouseLeft)), "a click outside closes the menu")
	require.IsType(t, ActionClose{}, d.HandleMsg(click(90, 5, tea.MouseRight)))
}

// Pressing on the badge and releasing over a mode picks it, as in a native
// menu; a plain click on the badge leaves the menu open.
func TestModeMenuDragToPick(t *testing.T) {
	t.Parallel()

	release := func(x, y int) tea.MouseReleaseMsg {
		return tea.MouseReleaseMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft})
	}

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, true)
	x, y := modePoint(d, ModeYolo)
	require.Nil(t, d.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft})))
	require.Equal(t, ActionSelectMode{Mode: ModeYolo}, d.HandleMsg(release(x, y)))

	d, _ = newTestModeMenu(t, ModeNormal, 100, 40, true)
	require.Nil(t, d.HandleMsg(release(2, 38)), "releasing on the badge keeps the menu open")
	require.Nil(t, d.HandleMsg(release(x, y)), "a release with no press picks nothing")

	// A press on the menu's frame waits for a drag onto a mode too.
	require.Nil(t, d.HandleMsg(click(d.frame.Min.X+3, d.frame.Min.Y, tea.MouseLeft)))
	require.Equal(t, ActionSelectMode{Mode: ModeYolo}, d.HandleMsg(release(x, y)))
}

func TestModeMenuFollowsItsAnchor(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	d.SetAnchor(image.Pt(1, 28))
	drawModeMenu(d, 100, 40)
	require.Equal(t, 28, d.frame.Max.Y, "a resize moves the menu with its badge")
}

// The default mode carries a tag before its number, except Normal, whose
// name already says it, and the menu keeps its size when the default moves.
func TestModeMenuTagsTheDefault(t *testing.T) {
	t.Parallel()

	d, scr := newTestModeMenu(t, ModeNormal, 100, 40, false)
	frame := d.frame
	lines := strings.Split(screenText(scr), "\n")
	require.Equal(t, "NORMAL MODE ✓ 1", rowWords(lines[d.rows[ModeNormal].Min.Y]))
	for _, m := range []Mode{ModePlan, ModeYolo, ModeSysadmin, ModeAuto} {
		require.NotContains(t, lines[d.rows[m].Min.Y], "(default)")
	}

	d.SetDefaultMode(ModeYolo)
	lines = strings.Split(screenText(drawModeMenu(d, 100, 40)), "\n")
	require.Equal(t, "YOLO MODE (default) 3", rowWords(lines[d.rows[ModeYolo].Min.Y]))
	require.NotContains(t, lines[d.rows[ModeNormal].Min.Y], "(default)")
	require.Equal(t, frame, d.frame, "moving the default does not resize the menu")
}

// Shift turns every way of picking a mode into making it the default.
func TestModeMenuShiftSetsTheDefault(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	d.HandleMsg(modeKey("down"))
	require.Equal(t, ActionSetDefaultMode{Mode: ModePlan},
		d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}))
	require.Equal(t, ActionSetDefaultMode{Mode: ModePlan},
		d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter, Text: "\r", Mod: tea.ModShift}))
	require.Equal(t, ActionSetDefaultMode{Mode: ModeYolo},
		d.HandleMsg(tea.KeyPressMsg{Code: '3', Text: "#", Mod: tea.ModShift}))
	require.Equal(t, ActionSelectMode{Mode: ModeYolo}, d.HandleMsg(modeKey("3")), "a plain number still switches")

	d, _ = newTestModeMenu(t, ModeNormal, 100, 40, true)
	x, y := modePoint(d, ModeYolo)
	require.Equal(t, ActionSetDefaultMode{Mode: ModeYolo},
		d.HandleMsg(tea.MouseReleaseMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModShift})),
		"letting go of a drag with shift held sets the default")
	x, y = modePoint(d, ModePlan)
	require.Equal(t, ActionSetDefaultMode{Mode: ModePlan},
		d.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModShift})))
}

// Number keys are read by where they sit on the keyboard, so they work the
// same on any layout. Each case is what a terminal sends with the kitty
// keyboard protocol's alternate keys, or without it.
func TestModeMenuNumberKeysOnAnyLayout(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	for _, tc := range []struct {
		name string
		key  tea.KeyPressMsg
		want Action
	}{
		{"US 1", tea.KeyPressMsg{Code: '1', Text: "1"}, ActionSelectMode{Mode: ModeNormal}},
		{"US shift+2", tea.KeyPressMsg{Code: '2', ShiftedCode: '@', Text: "@", Mod: tea.ModShift}, ActionSetDefaultMode{Mode: ModePlan}},
		{"Programmer Dvorak key in the 1 position types &", tea.KeyPressMsg{Code: '&', BaseCode: '1', Text: "&"}, ActionSelectMode{Mode: ModeNormal}},
		{"Programmer Dvorak shift and the 3 key", tea.KeyPressMsg{Code: '{', ShiftedCode: '5', BaseCode: '3', Text: "5", Mod: tea.ModShift}, ActionSetDefaultMode{Mode: ModeYolo}},
		// On Programmer Dvorak the digit 1 sits on the key in the 5
		// position, so shift and it follow the position like any other key.
		{"Programmer Dvorak shift and the key in the 5 position, which types 1", tea.KeyPressMsg{Code: '(', ShiftedCode: '1', BaseCode: '5', Text: "1", Mod: tea.ModShift}, ActionSetDefaultMode{Mode: ModeAuto}},
		{"a terminal without alternate keys sends the digit", tea.KeyPressMsg{Code: '4', Text: "4"}, ActionSelectMode{Mode: ModeSysadmin}},
		{"the last mode", tea.KeyPressMsg{Code: '5', Text: "5"}, ActionSelectMode{Mode: ModeAuto}},
		{"US shift+5", tea.KeyPressMsg{Code: '5', ShiftedCode: '%', Text: "%", Mod: tea.ModShift}, ActionSetDefaultMode{Mode: ModeAuto}},
		// Ghostty leaves the key's position out when the typed text is it.
		{"Ghostty: shift and the & key in the 1 spot types 1", tea.KeyPressMsg{Code: '&', ShiftedCode: '1', Text: "1", Mod: tea.ModShift}, ActionSetDefaultMode{Mode: ModeNormal}},
		// The digit 1 typed on the key in the 5 spot follows that spot.
		{"Ghostty: shift and the ( key in the 5 spot types 1", tea.KeyPressMsg{Code: '(', ShiftedCode: '1', BaseCode: '5', Text: "1", Mod: tea.ModShift}, ActionSetDefaultMode{Mode: ModeAuto}},
		{"Ghostty: US shift+1", tea.KeyPressMsg{Code: '1', ShiftedCode: '!', Text: "!", Mod: tea.ModShift}, ActionSetDefaultMode{Mode: ModeNormal}},
		{"German AltGr+Q types @", tea.KeyPressMsg{Code: '@', BaseCode: 'q', Text: "@"}, nil},
		{"legacy shift+2 is just a symbol", tea.KeyPressMsg{Code: '@', Text: "@"}, nil},
		{"ctrl+1 is not a pick", tea.KeyPressMsg{Code: '1', Mod: tea.ModCtrl}, nil},
		{"6 is past the last mode", tea.KeyPressMsg{Code: '6', Text: "6"}, nil},
	} {
		require.Equal(t, tc.want, d.HandleMsg(tc.key), tc.name)
	}
}

// Where the terminal cannot say where a key sits, as in tmux, shift and a
// number arrives as the symbol it types, which is read as on a US keyboard.
func TestModeMenuNumberKeysWithoutKeyPositions(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	at := tea.KeyPressMsg{Code: '@', Text: "@"}
	require.Nil(t, d.HandleMsg(at), "a terminal that reports positions sends the digit instead")

	d.SetKeyPositions(false)
	for i, sym := range []string{"!", "@", "#"} {
		require.Equal(t, ActionSetDefaultMode{Mode: Mode(i)},
			d.HandleMsg(tea.KeyPressMsg{Code: rune(sym[0]), Text: sym}), sym)
	}
	require.IsType(t, ActionCmd{}, d.HandleMsg(tea.KeyPressMsg{Code: '$', Text: "$"}), "Sysadmin still asks twice")
	require.Equal(t, ActionSelectMode{Mode: ModePlan}, d.HandleMsg(modeKey("2")), "a plain number still switches")
	require.Equal(t, ActionSetDefaultMode{Mode: ModeAuto}, d.HandleMsg(tea.KeyPressMsg{Code: '%', Text: "%"}))
	require.Nil(t, d.HandleMsg(tea.KeyPressMsg{Code: '^', Text: "^"}))
}

// The default key turns the next pick into setting the default, which works
// on any layout and in tmux, where shift and a number can't be told apart
// from the number.
func TestModeMenuDefaultKey(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	dKey := tea.KeyPressMsg{Code: 'd', Text: "d"}
	require.Nil(t, d.HandleMsg(dKey))
	lines := strings.Split(screenText(drawModeMenu(d, 100, 40)), "\n")
	require.Contains(t, lines[d.frame.Min.Y], "Set default", "the title says what the next pick does")
	require.Equal(t, "1-5/enter", d.ShortHelp()[0].Help().Key)
	require.Equal(t, ActionSetDefaultMode{Mode: ModeYolo}, d.HandleMsg(modeKey("3")))
	require.Equal(t, ActionSelectMode{Mode: ModeYolo}, d.HandleMsg(modeKey("3")), "it is used up by one pick")
	require.Equal(t, "shift+enter", d.ShortHelp()[1].Help().Key, "where shift works, the hint is shift")
	d.SetKeyPositions(false)
	require.Equal(t, "d", d.ShortHelp()[1].Help().Key, "where it doesn't, as in tmux, the hint is d")
	d.SetKeyPositions(true)

	d.HandleMsg(modeKey("down"))
	d.HandleMsg(dKey)
	require.Equal(t, ActionSetDefaultMode{Mode: ModePlan}, d.HandleMsg(modeKey("enter")))

	d.HandleMsg(dKey)
	require.Nil(t, d.HandleMsg(modeKey("esc")), "esc cancels it without closing the menu")
	require.Equal(t, ActionSelectMode{Mode: ModeNormal}, d.HandleMsg(modeKey("1")))

	d.HandleMsg(dKey)
	x, y := modePoint(d, ModePlan)
	require.Equal(t, ActionSetDefaultMode{Mode: ModePlan}, d.HandleMsg(click(x, y, tea.MouseLeft)), "a click counts as the pick")

	// Sysadmin still needs asking twice, and the default key in between
	// keeps the first request.
	d.HandleMsg(dKey)
	require.IsType(t, ActionCmd{}, d.HandleMsg(modeKey("4")))
	d.HandleMsg(dKey)
	require.Equal(t, ActionSetDefaultMode{Mode: ModeSysadmin}, d.HandleMsg(modeKey("4")))
}

// Making Sysadmin the default starts every session with nothing blocked, so
// it only goes through when asked for twice in a row.
func TestModeMenuConfirmsSysadminDefault(t *testing.T) {
	t.Parallel()

	d, _ := newTestModeMenu(t, ModeNormal, 100, 40, false)
	shift4 := tea.KeyPressMsg{Code: '4', Mod: tea.ModShift}

	require.IsType(t, ActionCmd{}, d.HandleMsg(shift4), "the first request only warns")
	lines := strings.Split(screenText(drawModeMenu(d, 100, 40)), "\n")
	require.Contains(t, lines[d.rows[ModeSysadmin].Min.Y], "(again to confirm)")
	require.Nil(t, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyLeftShift, Mod: tea.ModShift}), "pressing shift alone keeps it pending")
	require.Equal(t, ActionSetDefaultMode{Mode: ModeSysadmin}, d.HandleMsg(shift4))

	require.IsType(t, ActionCmd{}, d.HandleMsg(shift4))
	d.HandleMsg(modeKey("down"))
	require.IsType(t, ActionCmd{}, d.HandleMsg(shift4), "anything in between cancels it")

	x, y := modePoint(d, ModeSysadmin)
	right := tea.MouseClickMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseRight})
	release := tea.MouseReleaseMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseRight})
	d, _ = newTestModeMenu(t, ModeNormal, 100, 40, false)
	require.IsType(t, ActionCmd{}, d.HandleMsg(right))
	require.Nil(t, d.HandleMsg(release), "letting go of the first click keeps it pending")
	require.Equal(t, ActionSetDefaultMode{Mode: ModeSysadmin}, d.HandleMsg(right))

	d.SetDefaultMode(ModeSysadmin)
	require.Equal(t, ActionSetDefaultMode{Mode: ModeSysadmin}, d.HandleMsg(right), "nothing to confirm when it already is")
}

// rowWords returns the words inside the menu's frame on a row.
func rowWords(line string) string {
	f := strings.Fields(strings.ReplaceAll(line, "▌", ""))
	return strings.Join(f[1:len(f)-1], " ")
}
