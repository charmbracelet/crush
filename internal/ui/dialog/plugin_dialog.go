package dialog

import (
	"context"
	"fmt"
	"image"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// PluginDialog is a dialog that a Lua plugin opened. It answers the plugin's
// request exactly once, however it closes.
type PluginDialog interface {
	Dialog
	// Title says what the dialog is about.
	Title() string
	// Asks reports whether the dialog waits for an answer of the user. It
	// does not if it only shows something, or while the plugin is looking
	// at the answer.
	Asks() bool

	// closed tells the dialog that it left the screen.
	closed()
	// sendAfter returns a command that sends the dialog msg after a while.
	sendAfter(wait time.Duration, msg tea.Msg) tea.Cmd
	// pluginName is the plugin that opened the dialog.
	pluginName() string
}

type (
	// PluginDialogMsg is a message for one dialog of a plugin, which need
	// not be the front one.
	PluginDialogMsg struct {
		ID  string
		Msg tea.Msg
	}

	// ActionClosePluginDialog closes a dialog that has answered its plugin.
	ActionClosePluginDialog struct{ ID string }
)

// NewPluginDialog returns the dialog for what a plugin asks of the user, a
// request type of internal/lua, and the command that sets it going. reply
// takes the answer. ctx ends when the plugin stops waiting for it.
func NewPluginDialog(ctx context.Context, com *common.Common, request any, reply func(value any, err error)) (PluginDialog, tea.Cmd) {
	d := pluginDialog{
		com:   com,
		id:    fmt.Sprintf("plugin_%d", lastPluginDialog.Add(1)),
		help:  help.New(),
		reply: reply,
	}
	switch request := request.(type) {
	case lua.Pager:
		d.plugin, d.title = request.Plugin, request.Title
		return newPluginPager(d, request.Content), nil
	case lua.Spin:
		d.plugin, d.title = request.Plugin, request.Title
		return newPluginSpinner(d)
	default:
		return newPluginPrompt(ctx, d, request)
	}
}

// lastPluginDialog numbers the dialogs, which tells several of one plugin
// apart.
var lastPluginDialog atomic.Int64

// pluginDialog is what the dialogs of plugins have in common.
type pluginDialog struct {
	com     *common.Common
	id      string
	plugin  string
	title   string
	help    help.Model
	reply   func(value any, err error)
	replied bool
}

// ID implements [Dialog].
func (d *pluginDialog) ID() string { return d.id }

// Title implements [PluginDialog].
func (d *pluginDialog) Title() string { return d.title }

// Asks implements [PluginDialog].
func (d *pluginDialog) Asks() bool { return false }

func (d *pluginDialog) pluginName() string { return d.plugin }

func (d *pluginDialog) closed() { d.answer(nil, lua.ErrDismissed) }

func (d *pluginDialog) answer(value any, err error) {
	if !d.replied {
		d.replied = true
		d.reply(value, err)
	}
}

// finish answers the plugin and closes the dialog.
func (d *pluginDialog) finish(value any, err error) Action {
	d.answer(value, err)
	return ActionClosePluginDialog{ID: d.id}
}

// send returns cmd with its message addressed to this dialog.
func (d *pluginDialog) send(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	id := d.id
	return func() tea.Msg {
		msg := cmd()
		if _, ok := msg.(tea.BatchMsg); ok || msg == nil {
			return msg
		}
		return PluginDialogMsg{ID: id, Msg: msg}
	}
}

func (d *pluginDialog) sendAfter(wait time.Duration, msg tea.Msg) tea.Cmd {
	return d.send(tea.Tick(wait, func(time.Time) tea.Msg { return msg }))
}

// OpenPluginDialog opens a dialog of a plugin. The user does not expect it,
// so there is a grace period, and a spinner goes beneath whatever is open:
// there is nothing to do with it but cancel.
func (d *Overlay) OpenPluginDialog(dialog PluginDialog) {
	if isPluginSpinner(dialog) {
		place := len(d.dialogs)
		for place > 0 && !isPluginSpinner(d.dialogs[place-1]) {
			place--
		}
		if place < len(d.dialogs) {
			d.dialogs = slices.Insert(d.dialogs, place, Dialog(dialog))
			return
		}
	}
	if !d.openBeneath(dialog, QuitID) {
		d.OpenDialogWithGrace(dialog)
	}
}

func isPluginSpinner(dialog Dialog) bool {
	_, ok := dialog.(*PluginSpinner)
	return ok
}

// OpenPluginProgram opens a program of a plugin beneath whatever needs an
// answer, or else in front, with a grace period unless the user expects it.
func (d *Overlay) OpenPluginProgram(program *PluginProgram, expected bool) {
	switch {
	case d.openBeneath(program, PermissionsID, PinentryID, SSHID, QuitID):
	case expected:
		d.OpenDialog(program)
	default:
		d.OpenDialogWithGrace(program)
	}
}

// openBeneath opens a dialog beneath the first that has one of the IDs, and
// reports whether there is one. For that one nothing changes. A plugin can open
// something again and again as soon as the user has closed it, so the question
// whether to quit has to stay in front.
func (d *Overlay) openBeneath(dialog Dialog, ids ...string) bool {
	place := slices.IndexFunc(d.dialogs, func(other Dialog) bool { return slices.Contains(ids, other.ID()) })
	if place >= 0 {
		d.dialogs = slices.Insert(d.dialogs, place, dialog)
	}
	return place >= 0
}

// PluginQuestion returns the dialog of a plugin that waits for an answer of
// the user, or nil if there is none.
func (d *Overlay) PluginQuestion() PluginDialog {
	for _, dialog := range d.dialogs {
		if p, ok := dialog.(PluginDialog); ok && p.Asks() {
			return p
		}
	}
	return nil
}

// UpdatePlugin hands a message to the plugin's dialog it is for.
func (d *Overlay) UpdatePlugin(msg PluginDialogMsg) tea.Msg {
	dialog, ok := d.Dialog(msg.ID).(PluginDialog)
	if !ok {
		return nil
	}
	if _, ok := msg.Msg.(countdownMsg); ok && dialog != d.DialogLast() {
		// Something covers the dialog. Its time stands still until the user
		// can see it again.
		return ActionCmd{Cmd: dialog.sendAfter(time.Second, msg.Msg)}
	}
	return dialog.HandleMsg(msg.Msg)
}

// recipient returns the dialog that gets msg. That is the front one, but a
// dialog of a plugin can open over any of Crush's, which may still be waiting
// for something, such as a sign-in. So it only takes what the user does.
func (d *Overlay) recipient(msg tea.Msg) Dialog {
	switch msg.(type) {
	case tea.KeyMsg, tea.MouseMsg, tea.PasteMsg, common.CoalescedWheelMsg:
		return d.DialogLast()
	}
	for _, dialog := range slices.Backward(d.dialogs) {
		if _, ok := dialog.(PluginDialog); !ok {
			return dialog
		}
	}
	return nil
}

// graceID returns what a dialog has in common with the one before it if it
// follows up on that, and then the user expects it. Dialogs of a plugin do.
func graceID(dialog Dialog) string {
	if p, ok := dialog.(PluginDialog); ok {
		return "plugin:" + p.pluginName()
	}
	return dialog.ID()
}

// ofPlugin is a dialog that a plugin opened: a [PluginDialog] or a
// [PluginProgram].
type ofPlugin interface{ pluginName() string }

// pluginDialogsAfter tells a plugin's dialog that it closed. Whatever that
// uncovers gets a grace period, unless it is of the same plugin: the second of
// two quick presses of enter must not allow the tool call beneath. So does a
// plugin's dialog that something else uncovers, since the user has to find out
// what it is about just as when it opened.
func (d *Overlay) pluginDialogsAfter(closed Dialog, front bool) {
	if p, ok := closed.(PluginDialog); ok {
		p.closed()
	}
	next := d.DialogLast()
	if !front || next == nil {
		return
	}
	before, byPlugin := closed.(ofPlugin)
	after, ok := next.(ofPlugin)
	follows := byPlugin && ok && before.pluginName() == after.pluginName()
	_, asks := next.(PluginDialog)
	if byPlugin && !follows || asks && graceID(next) != graceID(closed) {
		d.grace.start(d.clock())
	}
}

// maxPluginTitleRows is how many rows a long title may wrap to.
const maxPluginTitleRows = 3

// pluginFrame lays out the dialog of a plugin: a title, a body and a help
// line, with blank rows between them.
type pluginFrame struct {
	rc    *RenderContext
	t     *styles.Styles
	area  uv.Rectangle
	inner int      // width inside the border
	title []string // without decoration
	info  string   // right of the title
	above bool     // blank row above the body
	below bool     // blank row below the body
	rows  int      // the most rows the body can take

	bounds image.Rectangle // where draw drew the dialog
}

// newPluginFrame returns a frame that is width cells wide inside its border,
// or as wide as area allows. info goes to the right of the title.
func (d *pluginDialog) newPluginFrame(area uv.Rectangle, width int, info string, km help.KeyMap) *pluginFrame {
	t := d.com.Styles
	d.help.Styles = t.DialogHelpStyles()
	view := t.Dialog.View
	width = max(0, min(width+view.GetHorizontalFrameSize(), area.Dx()-view.GetHorizontalBorderSize()))
	f := &pluginFrame{
		rc:    NewRenderContext(t, width),
		t:     t,
		area:  area,
		inner: max(0, width-view.GetHorizontalFrameSize()),
		above: true,
		below: true,
	}
	f.rc.Help = renderDialogHelp(t, &d.help, km, f.inner)
	titleWidth := max(1, f.inner-t.Dialog.Title.GetHorizontalFrameSize())
	if lipgloss.Width(info) < titleWidth/2 {
		f.info = info
	}
	if d.title != "" {
		f.title = clampRows(wrapLines(d.title, titleWidth-lipgloss.Width(f.info)), maxPluginTitleRows)
	}
	f.fit(1)
	return f
}

// setDanger paints the frame as for something that cannot be undone.
func (f *pluginFrame) setDanger() {
	s := f.t.Dialog.Sessions
	f.rc.TitleStyle, f.rc.ViewStyle = s.DeletingTitle, s.DeletingView
	f.rc.TitleGradientFromColor, f.rc.TitleGradientToColor = s.DeletingTitleGradientFromColor, s.DeletingTitleGradientToColor
}

// fit gives up rows of the frame until the body can have least rows: first
// the blank ones, then all but one row of the title, then the help line, and
// last the title.
func (f *pluginFrame) fit(least int) {
	room := func() int {
		rows := f.area.Dy() - f.rc.ViewStyle.GetVerticalFrameSize() - len(f.title)
		for _, taken := range []bool{f.above, f.below, f.rc.Help != ""} {
			if taken {
				rows--
			}
		}
		return rows
	}
	for _, shed := range []func(){
		func() { f.below = false },
		func() { f.above = false },
		func() { f.title = clampRows(f.title, 1) },
		func() { f.rc.Help = "" },
		func() { f.title = nil },
	} {
		if room() >= least {
			break
		}
		shed()
	}
	f.rows = max(1, room())
}

// draw draws the dialog with the given rows as its body, and returns the
// screen position of the body's first cell.
func (f *pluginFrame) draw(scr uv.Screen, body []string) image.Point {
	var rows []string
	if len(f.title) > 0 {
		width := f.inner - f.rc.TitleStyle.GetHorizontalFrameSize()
		last := len(f.title) - 1
		title := slices.Clone(f.title)
		title[last] = common.DialogTitle(f.t, title[last], width-lipgloss.Width(f.info),
			f.rc.TitleGradientFromColor, f.rc.TitleGradientToColor) + f.info
		rows = append(rows, strings.Split(f.rc.TitleStyle.Render(strings.Join(title, "\n")), "\n")...)
	}
	if f.above {
		rows = append(rows, "")
	}
	top := len(rows)
	for _, row := range body {
		// A row that is too wide would wrap and push the others down.
		rows = append(rows, ansi.Truncate(row, f.inner, ""))
	}
	if f.below {
		rows = append(rows, "")
	}
	f.rc.AddPart(strings.Join(rows, "\n"))
	view := f.rc.Render()
	w, h := lipgloss.Size(view)
	f.bounds = common.CenterRect(f.area, min(w, f.area.Dx()), min(h, f.area.Dy()))
	DrawCenter(scr, f.area, view)
	return f.bounds.Min.Add(image.Pt(
		f.rc.ViewStyle.GetBorderLeftSize()+f.rc.ViewStyle.GetPaddingLeft(),
		f.rc.ViewStyle.GetBorderTopSize()+f.rc.ViewStyle.GetPaddingTop()+top,
	))
}

// clampRows is [clampDialogLines] for text that is split into rows.
func clampRows(rows []string, n int) []string {
	if len(rows) <= n {
		return rows
	}
	return strings.Split(clampDialogLines(strings.Join(rows, "\n"), n), "\n")
}

// scrolled returns the rows of lines from offset that fit into height, with a
// scroll bar if there are more, which takes the last of width cells.
func scrolled(t *styles.Styles, lines []string, width, height, offset int) []string {
	if len(lines) <= height {
		return lines
	}
	window := lipgloss.NewStyle().Width(width - 1).Height(height).
		Render(strings.Join(lines[offset:offset+height], "\n"))
	return strings.Split(joinScrollbar(t, window, height, len(lines), height, offset), "\n")
}
