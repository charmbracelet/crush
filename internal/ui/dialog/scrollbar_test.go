package dialog

import (
	"fmt"
	"image"
	"strings"
	"testing"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/tools"
	mcp "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// scrollbarWorkspace answers Config with the configuration a test sets,
// which may be nil.
type scrollbarWorkspace struct {
	workspace.Workspace
	configuration *config.Config
}

func (w *scrollbarWorkspace) Config() *config.Config { return w.configuration }

// Draw and locate the painted glyphs, rather than trusting hit-test geometry.
func drawScrollbarDialog(t *testing.T, d interface {
	Draw(uv.Screen, uv.Rectangle) *tea.Cursor
}, area image.Rectangle,
) (uv.ScreenBuffer, image.Rectangle, image.Rectangle) {
	t.Helper()
	scr := uv.NewScreenBuffer(area.Max.X+3, area.Max.Y+2)
	d.Draw(scr, area)
	// A hovered or dragged thumb is drawn as a grip, whose middle cell
	// sits in the scrollbar's column.
	const grip = "█"
	isThumb := func(cell *uv.Cell) bool {
		return cell != nil && (cell.Content == styles.ScrollbarThumb || cell.Content == grip)
	}
	column := -1
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if isThumb(scr.CellAt(x, y)) {
				column = max(column, x)
			}
		}
	}
	require.NotEqual(t, -1, column, "expected an overflowing scrollbar")
	var bar, thumb image.Rectangle
	for y := area.Min.Y; y < area.Max.Y; y++ {
		if cell := scr.CellAt(column, y); cell != nil {
			row := image.Rect(column, y, column+1, y+1)
			switch {
			case isThumb(cell):
				thumb = thumb.Union(row)
				bar = bar.Union(row)
			case cell.Content == styles.ScrollbarTrack:
				bar = bar.Union(row)
			}
		}
	}
	return scr, bar, thumb
}

func exerciseDialogScrollbar(t *testing.T, d Dialog, area image.Rectangle) {
	t.Helper()
	o := NewOverlay(d)
	exerciseScrollbar(t, o, area, func(msg tea.Msg) {
		t.Helper()
		require.Nil(t, o.Update(msg), "scrollbar gestures never act")
	})
	// Dialog scrollbars sit against the border and widen only to the left, so
	// the column to their right must not hold the grip or start a drag.
	_, bar, thumb := drawScrollbarDialog(t, o, area)
	x, bottom := bar.Min.X, bar.Max.Y-1
	require.Nil(t, o.Update(tea.MouseMotionMsg{X: x, Y: thumb.Min.Y}))
	require.Nil(t, o.Update(tea.MouseClickMsg{X: x + 1, Y: thumb.Min.Y, Button: tea.MouseLeft}))
	require.Nil(t, o.Update(tea.MouseMotionMsg{X: x + 1, Y: bottom, Button: tea.MouseLeft}))
	_, _, after := drawScrollbarDialog(t, o, area)
	require.Equal(t, thumb.Min.Y, after.Min.Y, "column right of a dialog scrollbar must not start a drag")
	require.Nil(t, o.Update(tea.MouseReleaseMsg{X: x + 1, Y: bottom, Button: tea.MouseLeft}))
}

// exerciseScrollbar sends pointer input to d's scrollbar through send, and
// checks the painted result: track hover shows and widens the thumb to a
// left-clipped grip, a track click jumps, a drag keeps its capture outside
// the bar, and a release ends the capture.
func exerciseScrollbar(t *testing.T, d interface {
	Draw(uv.Screen, uv.Rectangle) *tea.Cursor
}, area image.Rectangle, send func(tea.Msg),
) {
	t.Helper()
	scr, bar, thumb := drawScrollbarDialog(t, d, area)
	require.Equal(t, bar.Min.Y, thumb.Min.Y)
	before := scr.Render()
	x, bottom := bar.Min.X, bar.Max.Y-1
	send(tea.MouseMotionMsg{X: x, Y: bottom})
	scr, _, _ = drawScrollbarDialog(t, d, area)
	require.NotEqual(t, before, scr.Render(), "track hover changes the painted bar")
	require.Equal(t, "▕", scr.CellAt(x-1, thumb.Min.Y).Content, "hovering the bar widens the thumb into a left grip")
	require.Equal(t, "█", scr.CellAt(x, thumb.Min.Y).Content, "hovering the bar paints the thumb grip")
	require.NotEqual(t, "▏", scr.CellAt(x+1, thumb.Min.Y).Content, "the grip stays clipped at the scrollbar's right edge")
	send(tea.MouseClickMsg{X: x, Y: bottom, Button: tea.MouseLeft})
	_, _, thumb = drawScrollbarDialog(t, d, area)
	require.Equal(t, bar.Max.Y, thumb.Max.Y, "track click reaches the bottom and survives rendering")
	send(tea.MouseMotionMsg{X: x - 10, Y: bar.Min.Y - 3, Button: tea.MouseLeft})
	_, _, thumb = drawScrollbarDialog(t, d, area)
	require.Equal(t, bar.Min.Y, thumb.Min.Y, "capture works outside the bar")
	send(tea.MouseReleaseMsg{X: x - 10, Y: bar.Min.Y - 3, Button: tea.MouseLeft})
	send(tea.MouseMotionMsg{X: x, Y: bottom})
	_, _, thumb = drawScrollbarDialog(t, d, area)
	require.Equal(t, bar.Min.Y, thumb.Min.Y, "release outside ends capture")
}

// requireWheelScrollsContent checks the painted result of wheel input that
// wheel sends at a point: it scrolls the content under the pointer, or its
// scrollbar, by its full distance, and leaves the content still from
// outside, a point off the content given the drawn scrollbar. The content
// must start at the top.
func requireWheelScrollsContent(t *testing.T, d interface {
	Draw(uv.Screen, uv.Rectangle) *tea.Cursor
}, area image.Rectangle, outside func(bar image.Rectangle) image.Point, wheel func(point image.Point, deltaY float64),
) {
	t.Helper()
	// The first draw measures the content, which can change the help.
	drawScrollbarDialog(t, d, area)
	scr, bar, _ := drawScrollbarDialog(t, d, area)
	top := ansi.Strip(scr.Render())
	scroll := func(point image.Point, deltaY float64) string {
		t.Helper()
		wheel(point, deltaY)
		scr, _, _ := drawScrollbarDialog(t, d, area)
		return ansi.Strip(scr.Render())
	}
	content := image.Pt(bar.Min.X-3, bar.Min.Y+1)
	require.Equal(t, top, scroll(outside(bar), 6), "wheel outside the content leaves it still")
	for range 5 {
		scroll(content, 1)
	}
	require.NotEqual(t, top, scroll(content, 1), "wheel over the content scrolls it")
	require.NotEqual(t, top, scroll(content, -5), "wheel keeps its full distance")
	require.Equal(t, top, scroll(content, -1), "wheel returns to the top")
	require.NotEqual(t, top, scroll(bar.Min, 1), "wheel over the scrollbar scrolls its content")
	require.Equal(t, top, scroll(bar.Min, -1))
}

// aboveContent is the row above a dialog's scrolling content.
func aboveContent(bar image.Rectangle) image.Point {
	return image.Pt(bar.Min.X-3, bar.Min.Y-1)
}

func TestReasoningScrollbar(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	r := &Reasoning{com: &common.Common{Styles: &sty}, list: list.NewFilterableList(), help: help.New(), input: textinput.New()}
	r.keyMap.Next = key.NewBinding(key.WithKeys("down"))
	items := make([]list.FilterableItem, 20)
	for i := range items {
		items[i] = &ReasoningItem{Versioned: list.NewVersioned(), title: fmt.Sprintf("Effort %02d", i), t: &sty}
	}
	r.list.SetItems(items...)
	r.list.SetSelected(0)
	r.list.ScrollToSelected()
	area := image.Rect(5, 3, 85, 28)
	requireWheelScrollsContent(t, r, area, aboveContent, func(point image.Point, deltaY float64) {
		require.Nil(t, r.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: point.X, Y: point.Y}, DeltaY: deltaY}))
	})
	exerciseDialogScrollbar(t, r, area)

	_, bar, _ := drawScrollbarDialog(t, r, area)
	r.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
	r.HandleMsg(tea.MouseReleaseMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
	r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	_, _, thumb := drawScrollbarDialog(t, r, area)
	require.Equal(t, bar.Min.Y, thumb.Min.Y, "keyboard navigation resumes selection-follow")

	for _, interrupt := range []tea.Msg{tea.BlurMsg{}, tea.WindowSizeMsg{Width: 80, Height: 25}} {
		r.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: bar.Min.X, Y: bar.Min.Y, Button: tea.MouseLeft}))
		r.HandleMsg(interrupt)
		r.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
		_, _, thumb = drawScrollbarDialog(t, r, area)
		require.Equal(t, bar.Min.Y, thumb.Min.Y, "an interrupted drag must not resume")
	}
	overlay := NewOverlay(r)
	overlay.Update(tea.MouseClickMsg(tea.Mouse{X: bar.Min.X, Y: bar.Min.Y, Button: tea.MouseLeft}))
	overlay.OpenDialog(&stubDialog{id: "cover"})
	overlay.CloseFrontDialog()
	overlay.Update(tea.MouseMotionMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
	_, _, thumb = drawScrollbarDialog(t, r, area)
	require.Equal(t, bar.Min.Y, thumb.Min.Y, "covering a dialog ends its drag")
}

// confirmAction draws d, sends it msgs, and returns the last one's action.
func confirmAction(t *testing.T, d Dialog, area image.Rectangle, msgs []tea.Msg) Action {
	t.Helper()
	drawScreen(d, area)
	var action Action
	for _, msg := range msgs {
		action = d.HandleMsg(msg)
	}
	require.NotNil(t, action, "the confirm keys must act for the comparison to mean anything")
	return action
}

// TestDialogScrollbar checks every dialog's scrollbar and wheel wiring, and
// that neither moves the choice the confirm keys act on.
func TestDialogScrollbar(t *testing.T) {
	t.Parallel()
	enter := []tea.Msg{tea.KeyPressMsg{Code: tea.KeyEnter}}
	permissions := func(request permission.PermissionRequest) func(*testing.T) Dialog {
		return func(*testing.T) Dialog {
			sty := styles.CharmtonePantera()
			return NewPermissions(&common.Common{Styles: &sty}, request)
		}
	}
	long := permission.PermissionRequest{ToolName: "custom", Description: strings.Repeat("Review this line.\n", 100)}
	flagged := long
	flagged.Danger = strings.Repeat("A warning that wraps. ", 8)
	diff := permission.PermissionRequest{ToolName: tools.EditToolName, Params: tools.EditPermissionsParams{
		FilePath: "example.txt", OldContent: strings.Repeat("Before\n", 100), NewContent: strings.Repeat("After\n", 100),
	}}
	for _, test := range []struct {
		name   string
		dialog func(*testing.T) Dialog
		area   image.Rectangle
		// confirm acts on the keyboard's choice, and its last message
		// returns the action that shows that choice.
		confirm []tea.Msg
	}{
		{"permissions", permissions(long), image.Rect(5, 3, 185, 58), enter},
		{"flagged permissions", permissions(flagged), image.Rect(5, 3, 185, 58), enter},
		{"permissions diff", permissions(diff), image.Rect(5, 3, 185, 58), enter},
		{"small permissions", permissions(long), image.Rect(5, 3, 80, 23), enter},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			want := confirmAction(t, test.dialog(t), test.area, test.confirm)
			d := test.dialog(t)
			requireWheelScrollsContent(t, d, test.area, aboveContent, func(point image.Point, deltaY float64) {
				require.Nil(t, d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: point.X, Y: point.Y}, DeltaY: deltaY}))
			})
			if p, ok := d.(*Permissions); ok && p.hasDiffView() {
				_, bar, _ := drawScrollbarDialog(t, p, test.area)
				p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: bar.Min.X - 3, Y: bar.Min.Y - 1}, DeltaX: 1})
				require.Zero(t, p.diffXOffset, "horizontal wheel outside diff content leaves it still")
				p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: bar.Min.X - 3, Y: bar.Min.Y + 1}, DeltaX: 1})
				require.Positive(t, p.diffXOffset, "horizontal wheel over diff content scrolls it")
				p.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: bar.Min.X - 3, Y: bar.Min.Y + 1}, DeltaX: -1})
				require.Zero(t, p.diffXOffset)
			} else if p, ok := d.(*Permissions); ok {
				drawScrollbarDialog(t, p, test.area)
				require.False(t, p.viewportDirty)
				p.HandleMsg(tea.MouseMotionMsg{X: test.area.Min.X, Y: test.area.Min.Y})
				require.False(t, p.viewportDirty, "pointer motion must not dirty non-diff viewport content")
			}
			exerciseDialogScrollbar(t, d, test.area)
			require.Equal(t, want, confirmAction(t, d, test.area, test.confirm), "gestures leave the keyboard's choice alone")
		})
	}
}

func newScrollbarModels(onboarding bool) *Models {
	sty := styles.CharmtonePantera()
	m := &Models{
		com: &common.Common{Styles: &sty, Workspace: &scrollbarWorkspace{
			configuration: &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()},
		}},
		isOnboarding: onboarding, list: NewModelsList(&sty), input: textinput.New(), help: help.New(),
	}
	m.input.SetStyles(sty.TextInput)
	m.input.Focus()
	m.help.Styles = sty.DialogHelpStyles()
	m.keyMap.UpDown = key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "choose"))
	m.keyMap.Next = key.NewBinding(key.WithKeys("down"))
	m.keyMap.Select = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm"))
	group := NewModelGroup(&sty, "Example provider", false)
	for i := range 100 {
		model := catwalk.Model{ID: fmt.Sprintf("model-%02d", i), Name: fmt.Sprintf("Model %02d", i)}
		group.AppendItems(NewModelItem(&sty, catwalk.Provider{ID: "example"}, model, ModelTypeLarge, false))
	}
	m.list.SetGroups(group)
	m.list.SelectFirst()
	m.list.ScrollToTop()
	return m
}

func TestModelsScrollbar(t *testing.T) {
	t.Parallel()
	for _, onboarding := range []bool{false, true} {
		t.Run(fmt.Sprintf("onboarding=%t", onboarding), func(t *testing.T) {
			t.Parallel()
			m := newScrollbarModels(onboarding)
			area := image.Rect(5, 3, 95, 38)
			exerciseDialogScrollbar(t, m, area)
			_, bar, _ := drawScrollbarDialog(t, m, area)
			m.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
			m.HandleMsg(tea.MouseReleaseMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
			m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
			selection, ok := m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}).(ActionSelectModel)
			require.True(t, ok)
			require.Equal(t, "model-01", selection.Model.Model, "dragging does not replace keyboard selection")
			scr, _, thumb := drawScrollbarDialog(t, m, area)
			require.Equal(t, bar.Min.Y, thumb.Min.Y, "keyboard navigation resumes selection-follow")
			require.Contains(t, ansi.Strip(scr.Render()), "Model 01")

			// Clicking the scrollbar breaks any pending double-click on a model.
			rowPt := paintedTextPoint(t, scr, "Model 01")
			require.Nil(t, m.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: rowPt.X, Y: rowPt.Y, Button: tea.MouseLeft})))
			require.Nil(t, m.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: thumb.Min.X, Y: thumb.Min.Y, Button: tea.MouseLeft})))
			require.Nil(t, m.HandleMsg(tea.MouseReleaseMsg{X: thumb.Min.X, Y: thumb.Min.Y, Button: tea.MouseLeft}))
			require.Nil(t, m.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: rowPt.X, Y: rowPt.Y, Button: tea.MouseLeft})), "clicking the scrollbar resets double-click state")

			// Blur and resize clear painted list geometry until the next draw.
			for _, interrupt := range []tea.Msg{tea.BlurMsg{}, tea.WindowSizeMsg{Width: 90, Height: 30}} {
				drawScrollbarDialog(t, m, area)
				before := m.list.Offset()
				m.HandleMsg(interrupt)
				require.Nil(t, m.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: rowPt.X, Y: rowPt.Y, Button: tea.MouseLeft})))
				m.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: rowPt.X, Y: rowPt.Y}, DeltaY: 3})
				require.Equal(t, before, m.list.Offset(), "stale listArea must not accept wheel after %T", interrupt)
			}

			m.HandleMsg(keyMsg('9'))
			m.HandleMsg(keyMsg('9'))
			scr = uv.NewScreenBuffer(area.Max.X, area.Max.Y)
			m.Draw(scr, area)
			require.Contains(t, ansi.Strip(scr.Render()), "Model 99")
			require.NotContains(t, ansi.Strip(scr.Render()), styles.ScrollbarThumb)
			require.False(t, NewOverlay(m).HandlesHover(), "filtering to one model removes the scrollbar")
		})
	}
}

func newScrollbarArguments(description string) *Arguments {
	sty := styles.CharmtonePantera()
	arguments := make([]commands.Argument, 20)
	for i := range arguments {
		arguments[i] = commands.Argument{ID: fmt.Sprint(i), Title: fmt.Sprintf("Argument %02d", i)}
	}
	return NewArguments(&common.Common{Styles: &sty}, "Arguments", description, arguments, ActionRunCustomCommand{})
}

func TestArgumentsScrollbar(t *testing.T) {
	t.Parallel()
	for _, description := range []string{"", "Some description that wraps across multiple lines in this dialog."} {
		t.Run(description, func(t *testing.T) {
			t.Parallel()
			d := newScrollbarArguments(description)
			area := image.Rect(5, 3, 85, 33)
			requireWheelScrollsContent(t, d, area, aboveContent, func(point image.Point, deltaY float64) {
				require.Nil(t, d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: point.X, Y: point.Y}, DeltaY: deltaY}))
			})
			// The wheel focuses the fields it shows, so return to the first.
			d.focusInput(0)
			exerciseDialogScrollbar(t, d, area)
			_, bar, _ := drawScrollbarDialog(t, d, area)
			d.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
			d.HandleMsg(tea.MouseReleaseMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
			scr := uv.NewScreenBuffer(area.Max.X, area.Max.Y)
			require.Nil(t, d.Draw(scr, area), "hide the cursor when its field is outside the viewport")
			d.HandleMsg(keyMsg('x'))
			d.Draw(scr, area)
			require.Contains(t, ansi.Strip(scr.Render()), "Argument 00")
			require.Equal(t, "x", d.inputs[0].Value(), "scrolling does not change the input being edited")
		})
	}
}

func newScrollbarTheme(mode themesMode) *Theme {
	sty := styles.CharmtonePantera()
	d := &Theme{com: &common.Common{Styles: &sty}, mode: mode, list: list.NewFilterableList(), input: textinput.New(), help: help.New()}
	d.input.SetStyles(sty.TextInput)
	d.input.Focus()
	d.help.Styles = sty.DialogHelpStyles()
	d.keyMap.Next = key.NewBinding(key.WithKeys("down"))
	items := make([]list.FilterableItem, 40)
	for i := range items {
		name := fmt.Sprintf("Theme %02d", i)
		item := &ThemeItem{Versioned: list.NewVersioned(), name: name, label: name, mode: mode, t: &sty}
		if i == 0 && mode == themesModeRenaming {
			item.renameInput = textinput.New()
			item.renameInput.SetVirtualCursor(false)
			item.renameInput.Prompt = ""
			item.renameInput.SetStyles(sty.TextInput)
			item.renameInput.SetValue(name)
			item.renameInput.Focus()
		}
		items[i] = item
	}
	d.list.SetItems(items...)
	d.list.Focus()
	d.list.SetSelected(0)
	d.list.ScrollToSelected()
	return d
}

func TestThemeScrollbar(t *testing.T) {
	t.Parallel()
	for _, mode := range []themesMode{themesModeNormal, themesModeRenaming, themesModeDeleting} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			t.Parallel()
			d := newScrollbarTheme(mode)
			area := image.Rect(5, 3, 85, 33)
			requireWheelScrollsContent(t, d, area, aboveContent, func(point image.Point, deltaY float64) {
				require.Nil(t, d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: point.X, Y: point.Y}, DeltaY: deltaY}))
			})
			exerciseDialogScrollbar(t, d, area)
			require.Equal(t, "Theme 00", d.selectedThemeItem().name)
			if mode == themesModeRenaming {
				_, bar, _ := drawScrollbarDialog(t, d, area)
				d.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
				d.HandleMsg(tea.MouseReleaseMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
				scr := uv.NewScreenBuffer(area.Max.X, area.Max.Y)
				require.Nil(t, d.Draw(scr, area), "hide the rename cursor when its row is scrolled off-screen")
				d.HandleMsg(keyMsg('x'))
				require.NotNil(t, d.Draw(scr, area), "typing restores the rename cursor on the first draw")
			}
		})
	}
}

func TestCommandsChannelsAndTogglesScrollbar(t *testing.T) {
	t.Parallel()
	t.Run("commands", func(t *testing.T) {
		t.Parallel()
		c := newPickerTestCommands(t)
		area := image.Rect(5, 3, 95, 16)
		exerciseDialogScrollbar(t, c, area)
	})
	t.Run("channels", func(t *testing.T) {
		t.Parallel()
		states := make(map[string]mcp.ClientInfo, 25)
		for i := range 25 {
			name := fmt.Sprintf("chan-%02d", i)
			states[name] = mcp.ClientInfo{Name: name, State: mcp.StateConnected, Channel: true}
		}
		d := newTestChannels(t, states)
		area := image.Rect(5, 3, 95, 25)
		exerciseDialogScrollbar(t, d, area)
	})
	t.Run("mcp toggles", func(t *testing.T) {
		t.Parallel()
		items := make([]MCPToggleItem, 25)
		for i := range items {
			items[i] = MCPToggleItem{Name: fmt.Sprintf("server-%02d", i), Status: "connected"}
		}
		d := newMCPTogglesForTest(items)
		area := image.Rect(5, 3, 95, 25)
		exerciseDialogScrollbar(t, d, area)
		// Also verify short-terminal fit keeps scrollbar aligned.
		exerciseDialogScrollbar(t, d, image.Rect(5, 3, 95, 14))
	})
	t.Run("skills toggles", func(t *testing.T) {
		t.Parallel()
		items := make([]SkillToggleItem, 25)
		for i := range items {
			items[i] = SkillToggleItem{Name: fmt.Sprintf("skill-%02d", i)}
		}
		d := newSkillsTogglesForTest(items)
		area := image.Rect(5, 3, 95, 25)
		exerciseDialogScrollbar(t, d, area)
	})
}

// testCommon is the shared context for dialogs that need only styles and no
// configuration.
func testCommon() *common.Common {
	sty := styles.CharmtonePantera()
	return &common.Common{Styles: &sty, Workspace: &scrollbarWorkspace{}}
}

func newScrollbarThemeEditor() *ThemeEditor {
	return NewThemeEditor(testCommon(), "charmtone-panther")
}

func TestThemeEditorScrollbar(t *testing.T) {
	t.Parallel()
	d := newScrollbarThemeEditor()
	palette := d.palette
	area := image.Rect(5, 3, 85, 33)
	requireWheelScrollsContent(t, d, area, aboveContent, func(point image.Point, deltaY float64) {
		require.Nil(t, d.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: point.X, Y: point.Y}, DeltaY: deltaY}))
	})
	exerciseDialogScrollbar(t, d, area)
	require.Equal(t, palette, d.palette, "gestures do not edit colors")
	require.Zero(t, d.index, "gestures do not change the active color")
	_, bar, _ := drawScrollbarDialog(t, d, area)
	d.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
	d.HandleMsg(tea.MouseReleaseMsg(tea.Mouse{X: bar.Min.X, Y: bar.Max.Y - 1, Button: tea.MouseLeft}))
	scr := uv.NewScreenBuffer(90, 40)
	require.Nil(t, d.Draw(scr, area), "hide the cursor while the edited color is off-screen")
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	require.NotNil(t, d.Draw(scr, area), "keyboard navigation restores selection-follow")
	require.Equal(t, 1, d.index)
}

// TestQuestionScrollbar checks the scrollbar and wheel wiring of inline
// questions, and that neither answers nor moves the answer.
func TestQuestionScrollbar(t *testing.T) {
	t.Parallel()
	area := image.Rect(5, 3, 75, 18)
	drawCursor := func(f *QuestionForm) *tea.Cursor {
		return f.Draw(uv.NewScreenBuffer(area.Max.X, area.Max.Y), area)
	}
	choices := make([]question.Choice, 40)
	for i := range choices {
		choices[i] = question.Choice{ID: fmt.Sprint(i), Label: fmt.Sprintf("Choice %02d", i)}
	}
	confirmQuestions := make([]question.Question, 30)
	for i := range confirmQuestions {
		confirmQuestions[i] = question.Question{ID: fmt.Sprint(i), Type: question.TypeYesNo, Text: fmt.Sprintf("Question %02d", i)}
	}
	for _, test := range []struct {
		name      string
		questions []question.Question
		// setUp reaches the scrollable state from the top.
		setUp func(f *QuestionForm)
		// then continues after the gestures and submits.
		then   func(t *testing.T, f *QuestionForm)
		fillIn string
	}{
		{
			name:      "choice",
			questions: []question.Question{{ID: "q", Type: question.TypeSingleChoice, Text: "Pick a choice", Choices: choices}},
			setUp:     func(*QuestionForm) {},
			then: func(t *testing.T, f *QuestionForm) {
				// The fill-in is last, so reaching it scrolls to the bottom,
				// and enter starts editing it.
				f.HandleKey(tea.KeyPressMsg{Code: tea.KeyUp})
				f.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
				_, bar, _ := drawScrollbarDialog(t, f, area)
				f.HandleScrollbar(tea.MouseClickMsg{X: bar.Min.X, Y: bar.Min.Y, Button: tea.MouseLeft})
				f.HandleScrollbar(tea.MouseReleaseMsg{X: bar.Min.X, Y: bar.Min.Y, Button: tea.MouseLeft})
				require.Nil(t, drawCursor(f), "scrolling can hide the focused fill-in without moving focus")
				f.HandlePaste(tea.PasteMsg{Content: "My answer"})
				require.NotNil(t, drawCursor(f), "pasting restores cursor-follow")
				done, _ := f.HandleKey(enterKey)
				require.True(t, done)
			},
			fillIn: "My answer",
		},
		{
			name:      "confirm",
			questions: confirmQuestions,
			setUp:     func(f *QuestionForm) { f.HandleKey(tea.KeyPressMsg{Code: '[', Text: "["}) },
			then: func(t *testing.T, f *QuestionForm) {
				// Hovering the scrollbar or blurring clears button hover.
				scr, bar, _ := drawScrollbarDialog(t, f, area)
				yup := paintedTextPoint(t, scr, "Yup!")
				idleStyle := scr.CellAt(yup.X, yup.Y).Style
				f.SetHover(yup.X, yup.Y)
				require.NotEqual(t, idleStyle, drawScreen(f, area).CellAt(yup.X, yup.Y).Style)
				require.True(t, f.HandleScrollbar(tea.MouseMotionMsg{X: bar.Min.X, Y: bar.Min.Y}))
				require.Equal(t, idleStyle, drawScreen(f, area).CellAt(yup.X, yup.Y).Style, "moving to the scrollbar clears button hover")
				f.SetHover(yup.X, yup.Y)
				f.HandleScrollbar(tea.BlurMsg{})
				require.Equal(t, idleStyle, drawScreen(f, area).CellAt(yup.X, yup.Y).Style, "blur clears button hover")
				done, _ := f.HandleKey(enterKey)
				require.True(t, done, "gestures keep the confirmation choice")
			},
		},
		{
			name: "free text",
			questions: []question.Question{{
				ID: "text", Type: question.TypeFreeText, Text: "Describe your answer",
				Description: strings.Repeat("Some context for this question.  \n", 40),
			}},
			setUp: func(f *QuestionForm) {
				f.HandlePaste(tea.PasteMsg{Content: "An answer"})
				f.HandleWheel(0, -1000)
			},
			then: func(t *testing.T, f *QuestionForm) {
				require.Nil(t, drawCursor(f), "hide the cursor while the answer is outside the viewport")
				f.HandleKey(keyMsg('x'))
				require.NotNil(t, drawCursor(f), "typing restores cursor-follow")
				done, _ := f.HandleKey(enterKey)
				require.True(t, done)
			},
			fillIn: "An answerx",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sty := styles.CharmtonePantera()
			f := NewQuestionForm(&sty, question.Request{Questions: test.questions})
			var answers []question.Answer
			f.OnAnswer = func(value []question.Answer) { answers = value }
			test.setUp(f)
			// The question pins its header above the scrolling rows, so
			// the row above the bar is still the question.
			aboveQuestion := func(image.Rectangle) image.Point {
				return image.Pt(f.contentArea.Min.X+2, f.contentArea.Min.Y-1)
			}
			requireWheelScrollsContent(t, f, area, aboveQuestion, func(point image.Point, deltaY float64) {
				f.HandleWheelAt(point.X, point.Y, 0, deltaY)
			})
			exerciseScrollbar(t, f, area, func(msg tea.Msg) {
				t.Helper()
				require.True(t, f.HandleScrollbar(msg), "the scrollbar takes its gestures from the content")
			})
			_, bar, thumb := drawScrollbarDialog(t, f, area)
			require.True(t, f.HandleScrollbar(tea.MouseMotionMsg{X: bar.Min.X, Y: thumb.Min.Y}))
			require.False(t, f.HandleScrollbar(tea.MouseMotionMsg{X: bar.Min.X + 1, Y: thumb.Min.Y}), "column right of an inline scrollbar is not part of its grip")
			require.False(t, f.HandleScrollbar(tea.MouseClickMsg{X: bar.Min.X + 1, Y: thumb.Min.Y, Button: tea.MouseLeft}))
			require.Nil(t, answers, "gestures never answer")
			test.then(t, f)
			require.Len(t, answers, len(test.questions))
			require.Equal(t, test.fillIn, answers[0].FillInText)
		})
	}
}
