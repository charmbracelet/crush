package dialog

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/shell"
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

// requireLit checks the cells of rect on scr against plain, the same dialog
// drawn with nothing under the pointer. Lit, each keeps its text and
// colors but shows the hover background and bold text; unlit, each is as
// plain shows it.
func requireLit(t *testing.T, sty *styles.Styles, scr, plain uv.Screen, rect image.Rectangle, lit bool, what string) {
	t.Helper()
	require.False(t, rect.Empty(), what)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			got, want := scr.CellAt(x, y), plain.CellAt(x, y)
			if !lit {
				require.Truef(t, got.Equal(want), "%s is unlit at %d,%d", what, x, y)
				continue
			}
			require.Equalf(t, want.Content, got.Content, "%s keeps its text at %d,%d", what, x, y)
			require.Truef(t, sameRGB(want.Style.Fg, got.Style.Fg), "%s keeps its color at %d,%d", what, x, y)
			require.Truef(t, sameRGB(sty.HoverColor(want.Style.Bg), got.Style.Bg), "%s is shaded at %d,%d", what, x, y)
			require.NotZerof(t, got.Style.Attrs&uv.AttrBold, "%s is bold at %d,%d", what, x, y)
		}
	}
}

func TestPickerHoverLightsTheRowUnderThePointer(t *testing.T) {
	t.Parallel()

	d := newSessionMouseDialog(t, testSessions(3), "s00")
	area := image.Rect(0, 0, 80, 30)
	plain := uv.NewScreenBuffer(80, 30)
	d.Draw(plain, area)
	scr := uv.NewScreenBuffer(80, 30)
	rows := d.pointer.rows
	row := func(i int) image.Rectangle {
		return image.Rect(rows.Min.X, rows.Min.Y+i, rows.Min.X+d.list.Width(), rows.Min.Y+i+1)
	}
	sty := d.com.Styles

	require.True(t, d.Hover(rows.Min.X+2, rows.Min.Y), "moving onto the cursor row lights it")
	d.Draw(scr, area)
	requireLit(t, sty, scr, plain, row(0), true, "the cursor row")
	requireLit(t, sty, scr, plain, row(1), false, "the next row")

	require.True(t, d.Hover(rows.Min.X+2, rows.Min.Y+1), "moving onto another row lights it")
	d.Draw(scr, area)
	require.False(t, d.Hover(rows.Min.X+5, rows.Min.Y+1), "moving along the lit row changes nothing")
	requireLit(t, sty, scr, plain, row(1), true, "the row under the pointer")
	requireLit(t, sty, scr, plain, row(0), false, "the cursor row once the pointer left it")
	requireLit(t, sty, scr, plain, row(2), false, "another row")

	require.True(t, d.Hover(0, 0), "leaving the dialog puts the row out")
	d.Draw(scr, area)
	requireLit(t, sty, scr, plain, rows, false, "the list")
}

// TestPickerHoverWaitsForThePointer verifies a key press, a paste or a held
// button puts out the row the pointer lit, even with the pointer still on
// it, until the pointer moves again.
func TestPickerHoverWaitsForThePointer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		msg  func(at image.Point) tea.Msg
	}{
		{"a key press", func(image.Point) tea.Msg { return tea.KeyPressMsg{Code: tea.KeyDown} }},
		{"a paste", func(image.Point) tea.Msg { return tea.PasteMsg{Content: "x"} }},
		{"a held button", func(at image.Point) tea.Msg {
			return tea.MouseMotionMsg{X: at.X, Y: at.Y + 1, Button: tea.MouseLeft}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			d := newSessionMouseDialog(t, testSessions(5), "s00")
			o := NewOverlay(d)
			area := image.Rect(0, 0, 80, 30)
			scr, plain := uv.NewScreenBuffer(80, 30), uv.NewScreenBuffer(80, 30)
			o.Draw(scr, area)
			rows := d.pointer.rows
			at := image.Pt(rows.Min.X+2, rows.Min.Y+2)
			row := image.Rect(rows.Min.X, at.Y, rows.Min.X+d.list.Width(), at.Y+1)

			require.True(t, o.Hover(at.X, at.Y))
			o.Draw(scr, area)
			o.Update(tc.msg(at))
			o.Draw(scr, area)
			o.Hover(-1, -1)
			o.Draw(plain, area)
			requireLit(t, d.com.Styles, scr, plain, rows, false, "the list after "+tc.name)

			require.True(t, o.Hover(at.X, at.Y), "moving the pointer again lights its row")
			o.Draw(scr, area)
			requireLit(t, d.com.Styles, scr, plain, row, true, "the row under the pointer")
		})
	}
}

// TestPickerClickActsLikeEnter verifies a single click on a row does what
// enter does once the keys have moved the cursor there.
func TestPickerClickActsLikeEnter(t *testing.T) {
	t.Parallel()

	down := tea.KeyPressMsg{Code: tea.KeyDown}
	terminals := []TerminalEntry{
		{Session: &shell.InteractiveSession{}, Chat: "this chat"},
		{Session: &shell.InteractiveSession{}, Chat: "another chat"},
	}
	var servers []MCPToggleItem
	for i := range 3 {
		servers = append(servers, MCPToggleItem{Name: fmt.Sprintf("server-%02d", i), Status: "connected"})
	}
	images := writeTestPNGs(t, 3)
	for _, tc := range []struct {
		name  string
		open  func(t *testing.T) Dialog
		label string
		keys  []tea.KeyPressMsg
	}{
		{
			name:  "sessions",
			open:  func(t *testing.T) Dialog { return newSessionMouseDialog(t, testSessions(3), "s00") },
			label: "Session 02",
			keys:  []tea.KeyPressMsg{down, down},
		},
		{
			name: "commands",
			open: func(t *testing.T) Dialog {
				c, err := NewCommands(newPickerTestCommon(), "", false, false, false, nil, nil)
				require.NoError(t, err)
				return c
			},
			label: "Switch Model",
			keys:  []tea.KeyPressMsg{down, down},
		},
		{
			name:  "models",
			open:  func(t *testing.T) Dialog { return newModelsTestDialog(t, false) },
			label: "Model 00",
		},
		{
			name:  "terminals",
			open:  func(*testing.T) Dialog { return newTerminalsForTest(terminals...) },
			label: "another chat",
			keys:  []tea.KeyPressMsg{down},
		},
		{
			name:  "toggles",
			open:  func(*testing.T) Dialog { return newMCPTogglesForTest(slices.Clone(servers)) },
			label: "server-01",
			keys:  []tea.KeyPressMsg{down},
		},
		{
			name: "file picker",
			open: func(*testing.T) Dialog {
				fp, initCmd := newPreviewTestPicker(images)
				fp.HandleMsg(initCmd())
				return fp
			},
			label: "img02.png",
			keys:  []tea.KeyPressMsg{down, down},
		},
		{
			name:  "auth method",
			open:  func(*testing.T) Dialog { return newTestAuthMethod() },
			label: "API Key",
			keys:  []tea.KeyPressMsg{{Code: tea.KeyRight}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			twin := tc.open(t)
			drawFits(t, twin, 100, 40)
			for _, k := range tc.keys {
				twin.HandleMsg(k)
			}
			want := twin.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			require.NotNil(t, want)

			d := tc.open(t)
			x, y := filePickerAt(t, drawFits(t, d, 100, 40), tc.label)
			require.False(t, Activates(d.HandleMsg(click(x, y, tea.MouseLeft))), "a press acts on nothing yet")
			require.Nil(t, d.HandleMsg(tea.MouseReleaseMsg{X: 0, Y: 0, Button: tea.MouseLeft}),
				"nor does letting go off the row pressed")
			require.Equal(t, want, clickRelease(d, x, y))
		})
	}
}

// TestCommandsClickRunsQuit verifies a click on Quit quits, as enter does
// on it: no command needs a second click.
func TestCommandsClickRunsQuit(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", false, false, false, nil, nil)
	require.NoError(t, err)
	for _, r := range "quit" {
		c.HandleMsg(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	x, y := filePickerAt(t, drawFits(t, c, 100, 40), "Quit")
	require.Equal(t, ActionQuit{}, clickRelease(c, x, y))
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
	require.Equal(t, styles.ScrollbarGripLeft, scr.CellAt(barX-1, rows.Min.Y).Content, "the lit thumb widens into a grip")
	require.False(t, d.Hover(barX-1, rows.Min.Y), "the grip keeps the bar lit and lights no row")

	require.Nil(t, d.HandleMsg(click(barX-1, rows.Min.Y, tea.MouseLeft)))
	require.True(t, d.pointer.bar.Dragging(), "a press on the grip grabs the thumb")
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
	require.Equal(t, sessionsModeDeleting, d.sessionsMode, "a click outside does not answer the question")
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.Equal(t, sessionsModeNormal, d.sessionsMode)

	d.HandleMsg(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	require.Equal(t, sessionsModeUpdating, d.sessionsMode)
	d.HandleMsg(tea.KeyPressMsg{Code: '!', Text: "!"})
	name := d.selectedSessionItem().InputValue()
	require.Nil(t, d.HandleMsg(click(0, 0, tea.MouseLeft)))
	require.Equal(t, sessionsModeUpdating, d.sessionsMode, "a click outside keeps the rename going")
	require.Equal(t, name, d.selectedSessionItem().InputValue(), "and the name typed so far")
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})

	require.IsType(t, ActionClose{}, d.HandleMsg(click(0, 0, tea.MouseLeft)), "a click outside closes like esc")
}

func TestThemeClickSwitches(t *testing.T) {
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

	require.Equal(t, ActionSwitchTheme{Theme: name}, clickRelease(th, at.X, at.Y),
		"a click picks the theme like enter")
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

func TestToggleDialogPointer(t *testing.T) {
	t.Parallel()

	var items []MCPToggleItem
	for i := range 20 {
		items = append(items, MCPToggleItem{Name: fmt.Sprintf("server-%02d", i), Status: "connected"})
	}
	d := newMCPTogglesForTest(items)
	// Short enough that the rows shrink to fit, as drawing then keeps the
	// cursor in view unless the pointer scrolled.
	area := image.Rect(0, 0, 100, 14)
	scr := uv.NewScreenBuffer(100, 14)
	d.Draw(scr, area)
	plain := uv.NewScreenBuffer(100, 14)
	d.Draw(plain, area)
	rows := d.pointer.rows
	require.Less(t, d.rows.height, maxVisibleToggleRows)
	require.Contains(t, scr.Line(rows.Min.Y).String(), "server-00", "the rows start where the pointer looks for them")

	require.True(t, d.Hover(rows.Min.X+2, rows.Min.Y), "moving onto the cursor row lights it")
	d.Draw(scr, area)
	requireLit(t, d.com.Styles, scr, plain, image.Rect(rows.Min.X, rows.Min.Y, rows.Min.X+d.rows.width, rows.Min.Y+1), true, "the cursor row")
	require.True(t, d.Hover(rows.Min.X+2, rows.Min.Y+1), "moving onto a row lights it")
	d.Draw(scr, area)
	requireLit(t, d.com.Styles, scr, plain, image.Rect(rows.Min.X, rows.Min.Y+1, rows.Min.X+d.rows.width, rows.Min.Y+2), true, "the row")

	toggled, ok := clickRelease(d, rows.Min.X+2, rows.Min.Y+1).(ActionToggleMCP)
	require.True(t, ok, "a click toggles the row")
	require.Equal(t, "server-01", toggled.Name)
	require.Equal(t, 1, d.cursor)

	d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: rows.Min.X + 2, Y: rows.Min.Y}, DeltaY: 3})
	require.Equal(t, 3, d.offset)
	d.Draw(scr, area)
	require.Contains(t, scr.Line(rows.Min.Y).String(), "server-03", "drawing keeps where the wheel scrolled to")

	barX := rows.Min.X + d.rows.width
	require.Equal(t, styles.ScrollbarTrack, scr.CellAt(barX, rows.Max.Y-1).Content, "the bar is drawn where the pointer grabs it")
	d.HandleMsg(click(barX, rows.Max.Y-1, tea.MouseLeft))
	d.HandleMsg(tea.MouseReleaseMsg{X: barX, Y: rows.Max.Y - 1, Button: tea.MouseLeft})
	require.Equal(t, len(items)-d.rows.height, d.offset, "a press at the end of the track scrolls to the end")

	global := d.radios.spans[MCPToggleScopeGlobal]
	require.Equal(t, "G", scr.CellAt(global.Min.X+2, global.Min.Y).Content, "the Global radio is where the pointer looks for it")
	require.True(t, d.Hover(global.Min.X, global.Min.Y), "the radio a click would switch to lights up")
	require.Nil(t, d.HandleMsg(click(global.Min.X, global.Min.Y, tea.MouseLeft)))
	require.NotEqual(t, MCPToggleScopeGlobal, d.Scope(), "a press picks nothing yet")
	require.Nil(t, d.HandleMsg(tea.MouseReleaseMsg{X: global.Min.X, Y: global.Min.Y, Button: tea.MouseLeft}))
	require.Equal(t, MCPToggleScopeGlobal, d.Scope(), "its release does")

	require.IsType(t, ActionClose{}, d.HandleMsg(click(0, 0, tea.MouseLeft)), "a click outside closes the dialog")
}

func TestTitleRadiosPointer(t *testing.T) {
	t.Parallel()

	area := image.Rect(0, 0, 100, 30)
	scr := uv.NewScreenBuffer(100, 30)
	plain := uv.NewScreenBuffer(100, 30)

	c, err := NewCommands(newPickerTestCommon(), "", false, false, false,
		[]commands.CustomCommand{{ID: "user:hi", Name: "hi"}},
		[]commands.MCPPrompt{{ID: "docs:search", Title: "search", PromptID: "search", ClientID: "docs"}})
	require.NoError(t, err)
	c.Draw(scr, area)
	c.Draw(plain, area)
	require.Len(t, c.radios.spans, 3, "system, user and MCP radios")
	system, mcp := c.radios.spans[0], c.radios.spans[2]
	require.Equal(t, "M", scr.CellAt(mcp.Min.X+3, mcp.Min.Y).Content, "the MCP radio is where the pointer looks for it")
	for _, r := range "ses" {
		c.HandleMsg(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	filtered := len(c.list.FilteredItems())
	require.Nil(t, c.HandleMsg(click(system.Min.X, system.Min.Y, tea.MouseLeft)))
	require.Equal(t, "ses", c.input.Value(), "a click on the picked radio keeps the filter")
	require.Len(t, c.list.FilteredItems(), filtered)
	require.False(t, c.Hover(system.Min.X, system.Min.Y), "the picked radio does not light up")
	require.True(t, c.Hover(mcp.Min.X, mcp.Min.Y), "the radio a click would pick lights up")
	c.Draw(scr, area)
	requireLit(t, c.com.Styles, scr, plain, mcp, true, "the MCP radio")
	requireLit(t, c.com.Styles, scr, plain, system, false, "the picked radio")
	require.Nil(t, c.HandleMsg(click(mcp.Min.X, mcp.Min.Y, tea.MouseLeft)))
	require.Nil(t, c.HandleMsg(tea.MouseReleaseMsg{X: system.Min.X, Y: system.Min.Y, Button: tea.MouseLeft}))
	require.NotEqual(t, MCPPrompts, c.selected, "sliding off before letting go picks nothing")
	require.Nil(t, c.HandleMsg(click(mcp.Min.X, mcp.Min.Y, tea.MouseLeft)))
	require.Nil(t, c.HandleMsg(tea.MouseReleaseMsg{X: mcp.Min.X, Y: mcp.Min.Y, Button: tea.MouseLeft}))
	require.Equal(t, MCPPrompts, c.selected, "a click picks it")
	require.Len(t, c.list.FilteredItems(), 1, "and lists its commands")
	c.Draw(scr, area)
	c.Hover(-1, -1)
	c.Draw(plain, area)
	requireLit(t, c.com.Styles, scr, plain, mcp, false, "picked, the MCP radio")

	m := newModelsTestDialog(t, false)
	m.keyMap.Tab = key.NewBinding(key.WithKeys("tab"))
	m.Draw(scr, area)
	require.Len(t, m.radios.spans, 3, "large, small and auto mode radios")
	small := m.radios.spans[ModelTypeSmall]
	require.Equal(t, "S", scr.CellAt(small.Min.X+3, small.Min.Y).Content, "the Small radio is where the pointer looks for it")
	require.True(t, m.Hover(small.Min.X, small.Min.Y), "the radio a click would pick lights up")
	release := tea.MouseReleaseMsg{X: small.Min.X, Y: small.Min.Y, Button: tea.MouseLeft}
	require.Nil(t, m.HandleMsg(click(small.Min.X, small.Min.Y, tea.MouseLeft)))
	require.Nil(t, m.HandleMsg(release))
	require.Equal(t, ModelTypeSmall, m.modelType, "a click picks it")
	m.Draw(scr, area)
	require.Nil(t, m.HandleMsg(click(small.Min.X, small.Min.Y, tea.MouseLeft)))
	require.Nil(t, m.HandleMsg(release))
	require.Equal(t, ModelTypeSmall, m.modelType, "a click on the picked radio keeps it")
	// Tab walks the types in turn, so a click reaches any of them.
	for _, want := range []ModelType{ModelTypeLarge, ModelTypeAutoMode} {
		r := m.radios.spans[want]
		require.Nil(t, m.HandleMsg(click(r.Min.X, r.Min.Y, tea.MouseLeft)))
		require.Nil(t, m.HandleMsg(tea.MouseReleaseMsg{X: r.Min.X, Y: r.Min.Y, Button: tea.MouseLeft}))
		require.Equal(t, want, m.modelType, "a click picks %s", want)
		m.Draw(scr, area)
	}

	m = newModelsTestDialog(t, true)
	m.Draw(scr, area)
	require.Empty(t, m.radios.spans, "onboarding has no radios to pick")
}

func TestThemeEditorPointer(t *testing.T) {
	t.Parallel()

	ed := NewThemeEditor(newPickerTestCommon(), "charmtone-panther")
	area := image.Rect(0, 0, 100, 30)
	scr := uv.NewScreenBuffer(100, 30)
	ed.Draw(scr, area)
	rows := ed.pointer.rows
	require.Contains(t, scr.Line(rows.Min.Y).String(), ed.slots[0].name, "the slots start where the pointer looks for them")

	require.False(t, ed.Hover(rows.Min.X+2, rows.Min.Y), "the slot being edited does not light up")

	require.True(t, ed.Hover(rows.Min.X+2, rows.Min.Y+2), "moving onto a slot lights it")
	preview, ok := ed.HandleMsg(click(rows.Min.X+2, rows.Min.Y+2, tea.MouseLeft)).(ActionPreviewThemePalette)
	require.True(t, ok, "a click selects the slot")
	require.Equal(t, 2, ed.index)
	require.Equal(t, ed.slots[2].get(preview.Palette), ed.input.Value(), "the input edits the clicked slot")
	require.Nil(t, ed.HandleMsg(click(rows.Min.X+2, rows.Min.Y+2, tea.MouseLeft)), "a double click does not save")
	require.Nil(t, ed.HandleMsg(click(0, 0, tea.MouseLeft)), "a click outside does not drop the edits")

	ed.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: rows.Min.X + 2, Y: rows.Min.Y}, DeltaY: 5})
	require.Equal(t, 5, ed.scroll)
	require.Nil(t, ed.Draw(scr, area), "no cursor while the slot it edits is scrolled away")
	require.Equal(t, 5, ed.scroll, "drawing keeps where the wheel scrolled to")

	ed.HandleMsg(tea.KeyPressMsg{Code: 'f', Text: "f"})
	require.NotNil(t, ed.Draw(scr, area), "typing brings the slot back into view")
	require.Equal(t, ed.index, ed.scroll)
}
