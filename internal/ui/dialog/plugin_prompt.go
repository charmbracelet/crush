package dialog

import (
	"context"
	"image"
	"reflect"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	// maxPromptWidth is as wide as a prompt gets for long lines.
	maxPromptWidth = 100

	// maxProblemRows is how much shows of what is wrong with a value.
	maxProblemRows = 4

	// checkDelay is how long the plugin may look at a value before the
	// dialog says so.
	checkDelay = 200 * time.Millisecond
)

// PluginPrompt asks the user what a Lua plugin wants to know: one thing, or
// several on a page, which is a form.
type PluginPrompt struct {
	pluginDialog
	ctx    context.Context
	detail string
	danger bool
	form   bool

	fields  []*promptField
	current int // the field with the keyboard
	width   int // inside the border, if there is room

	// page is the part of the screen that scrolls: the detail, and in a
	// form the fields too. follow keeps the current field in sight until
	// the user scrolls to look elsewhere.
	page       image.Rectangle
	scroll     int
	scrollable bool
	follow     bool

	// timeLeft is when the dialog answers by itself, 0 if it does not.
	timeLeft time.Duration
	// check is the plugin looking at the values, nil if it is not.
	check *promptCheck

	// ctrlEnter is set if the terminal can tell ctrl+enter from enter.
	ctrlEnter bool

	keyMap struct {
		Enter,
		Submit,
		Next,
		Previous,
		Scroll,
		Editor key.Binding
	}
}

var (
	_ PluginDialog = (*PluginPrompt)(nil)
	_ HoverDialog  = (*PluginPrompt)(nil)
)

// promptWidget is what the user answers a question with.
type promptWidget interface {
	// focus says whether the widget has the keyboard.
	focus(on bool)
	// handle takes a key, a paste, or what a command of the widget
	// returned. used is false for a key the widget has no use for, and done
	// is true for one that settles the answer, such as y for yes.
	handle(msg tea.Msg) (cmd tea.Cmd, used, done bool)
	// value returns the answer, and whether it is still empty.
	value() (value any, empty bool)
	// size returns the fewest and the most rows the widget is good for.
	size(width int) (least, most int)
	// render draws the widget. The cursor is relative to it.
	render(width, rows int) (string, *tea.Cursor)
	// keys are the widget's keys for the help line.
	keys() []key.Binding

	// The mouse, relative to the widget. done is as for handle, and used is
	// false if there is nothing to scroll.
	click(x, y int) (done bool)
	motion(x, y int)
	release()
	wheel(rows int) (used bool)
}

// promptField is one question of a prompt.
type promptField struct {
	promptWidget
	label, detail string
	required      bool
	optional      bool   // can be left empty, which the label says
	missing       string // what to say if a required value is empty
	validate      func(ctx context.Context, text string) string
	// problem is what is wrong with the value. It goes away with the value.
	problem string
	// block is where the field is on the screen, and area its widget. Rows
	// of a form that are scrolled out of sight count too.
	block, area image.Rectangle
}

// promptCheck is one run of the plugin's validate functions.
type promptCheck struct {
	cancel context.CancelFunc
	// frame counts up once the dialog shows that it is checking.
	frame int
}

type (
	// countdownMsg is time passing for a dialog that answers by itself.
	countdownMsg struct{}

	// checkedMsg is the end of a check. field is the one with a problem, or
	// -1 if there is none.
	checkedMsg struct {
		check   *promptCheck
		field   int
		problem string
	}

	// checkingMsg shows that a check takes a while, and animates that.
	checkingMsg struct{ check *promptCheck }

	// PluginTextMsg is the text the user wrote in their own editor.
	PluginTextMsg string

	// ActionEditPluginText opens the text of a plugin's dialog in the
	// user's own editor. The dialog wants a [PluginTextMsg] back.
	ActionEditPluginText struct {
		ID           string
		Text         string
		Line, Column int
	}
)

// newPluginPrompt returns the dialog for a question or a form.
func newPluginPrompt(ctx context.Context, base pluginDialog, request any) (PluginDialog, tea.Cmd) {
	d := &PluginPrompt{pluginDialog: base, ctx: ctx, follow: true}
	d.keyMap.Enter = key.NewBinding(key.WithKeys("enter", "ctrl+y"), key.WithHelp("enter", "submit"))
	d.keyMap.Submit = key.NewBinding(key.WithKeys("ctrl+enter"), key.WithHelp("ctrl+enter", "submit"))
	d.keyMap.Next = key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next field"))
	d.keyMap.Previous = key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "previous field"))
	d.keyMap.Scroll = key.NewBinding(key.WithKeys("up", "down", "pgup", "pgdown"), key.WithHelp("↑/↓", "scroll"))
	d.keyMap.Editor = key.NewBinding(key.WithKeys("ctrl+o"), key.WithHelp("ctrl+o", "open editor"))

	switch request := request.(type) {
	case lua.Confirm:
		d.plugin, d.title, d.detail, d.timeLeft = request.Plugin, request.Question, request.Detail, request.Timeout
		d.danger = request.Danger
		d.keyMap.Enter.SetHelp("enter", "confirm")
		d.add(lua.Field{Ask: request})
	case lua.Choose:
		d.plugin, d.title, d.detail, d.timeLeft = request.Plugin, request.Title, request.Detail, request.Timeout
		d.keyMap.Enter.SetHelp("enter", "confirm")
		d.add(lua.Field{Ask: request, Required: !request.Multiple})
	case lua.Input:
		d.plugin, d.title, d.detail, d.timeLeft = request.Plugin, request.Title, request.Detail, request.Timeout
		d.add(lua.Field{Ask: request})
	case lua.Write:
		d.plugin, d.title, d.detail, d.timeLeft = request.Plugin, request.Title, request.Detail, request.Timeout
		d.add(lua.Field{Ask: request})
	case lua.Form:
		d.plugin, d.title, d.detail, d.timeLeft = request.Plugin, request.Title, request.Detail, request.Timeout
		d.form = true
		d.width = defaultDialogMaxWidth
		for _, field := range request.Fields {
			d.add(field)
		}
	}
	d.width = min(maxPromptWidth, max(d.width, lipgloss.Width(d.title)+2, lipgloss.Width(d.detail)+3))
	d.fields[0].focus(true)
	d.showTimeLeft()
	return d, d.countDown()
}

// add appends a field to the prompt.
func (d *PluginPrompt) add(field lua.Field) {
	f := &promptField{label: field.Label, required: field.Required, missing: "This can't be empty."}
	width := 0
	switch ask := field.Ask.(type) {
	case lua.Confirm:
		f.detail = ask.Detail
		f.promptWidget, width = newConfirmWidget(d.com, ask, !d.form)
	case lua.Choose:
		f.detail, f.optional, f.missing = ask.Detail, ask.Multiple, "Pick one."
		if ask.Multiple {
			f.missing = "Pick at least one."
		}
		f.promptWidget, width = newChooseWidget(d.com, ask, !d.form)
	case lua.Input:
		f.detail, f.optional, f.validate = ask.Detail, true, ask.Validate
		f.promptWidget, width = newInputWidget(d.com, ask)
	case lua.Write:
		f.detail, f.optional, f.validate = ask.Detail, true, ask.Validate
		f.promptWidget, width = newWriteWidget(d.com, ask, !d.form)
	}
	d.width = max(d.width, width)
	d.fields = append(d.fields, f)
}

// yesNo returns the widget of a yes or no question, or nil for another prompt.
func (d *PluginPrompt) yesNo() *confirmWidget {
	if d.form {
		return nil
	}
	w, _ := d.fields[0].promptWidget.(*confirmWidget)
	return w
}

// Asks implements [PluginDialog].
func (d *PluginPrompt) Asks() bool { return d.check == nil }

// SetKeyDisambiguation says whether the terminal can tell ctrl+enter from
// enter, so that the help only mentions it where it works.
func (d *PluginPrompt) SetKeyDisambiguation(on bool) { d.ctrlEnter = on }

// Hover implements [HoverDialog]: buttons light up under the pointer.
func (d *PluginPrompt) Hover(x, y int) bool {
	changed := false
	for _, f := range d.fields {
		at := image.Pt(x, y).Sub(f.area.Min)
		if w, ok := f.promptWidget.(*confirmWidget); ok {
			for _, button := range w.buttons {
				changed = changed || at.In(button) != w.hover.In(button)
			}
		}
		f.motion(at.X, at.Y)
	}
	return changed
}

func (d *PluginPrompt) closed() {
	d.stopCheck()
	d.pluginDialog.closed()
}

// HandleMsg implements [Dialog].
func (d *PluginPrompt) HandleMsg(msg tea.Msg) Action {
	field := d.fields[d.current]
	switch msg := msg.(type) {
	case countdownMsg:
		return d.tick()
	case checkedMsg:
		return d.checked(msg)
	case checkingMsg:
		if msg.check != d.check {
			return nil
		}
		msg.check.frame++
		return ActionCmd{Cmd: d.sendAfter(spinner.Dot.FPS, msg)}
	case tea.KeyPressMsg:
		d.keepOpen()
		return d.handleKey(msg)
	case tea.MouseClickMsg:
		d.keepOpen()
		return d.handleClick(image.Pt(msg.X, msg.Y))
	case tea.MouseMotionMsg:
		for _, f := range d.fields {
			f.motion(msg.X-f.area.Min.X, msg.Y-f.area.Min.Y)
		}
		return nil
	case tea.MouseReleaseMsg:
		field.release()
		return nil
	case common.CoalescedWheelMsg:
		d.keepOpen()
		d.handleWheel(image.Pt(msg.Mouse.X, msg.Mouse.Y), int(msg.DeltaY))
		return nil
	default:
		// A paste, or what a command of the widget returned.
		d.keepOpen()
		var cmd tea.Cmd
		d.change(field, func() { cmd, _, _ = field.handle(msg) })
		return ActionCmd{Cmd: d.send(cmd)}
	}
}

func (d *PluginPrompt) handleKey(msg tea.KeyPressMsg) Action {
	field := d.fields[d.current]
	d.follow = true
	switch {
	case key.Matches(msg, cancelKey):
		return d.finish(nil, lua.ErrDismissed)
	case d.form && key.Matches(msg, d.keyMap.Next):
		d.focus(d.current + 1)
		return nil
	case d.form && key.Matches(msg, d.keyMap.Previous):
		d.focus(d.current - 1)
		return nil
	case key.Matches(msg, d.keyMap.Enter) && d.current < len(d.fields)-1:
		d.focus(d.current + 1)
		return nil
	case key.Matches(msg, d.keyMap.Enter, d.keyMap.Submit):
		return d.submit()
	case key.Matches(msg, d.keyMap.Editor):
		if w, ok := field.promptWidget.(*writeWidget); ok {
			return ActionEditPluginText{ID: d.id, Text: w.editor.Value(), Line: w.editor.Line() + 1, Column: w.editor.Column() + 1}
		}
	}

	var cmd tea.Cmd
	var used, done bool
	d.change(field, func() { cmd, used, done = field.handle(msg) })
	if done && !d.form {
		return d.submit()
	}
	if !used && key.Matches(msg, d.keyMap.Scroll) {
		d.handleSpareKey(msg)
	}
	return ActionCmd{Cmd: d.send(cmd)}
}

// handleSpareKey handles the up and down keys where the current field has no
// use for them: they go from field to field in a form, and scroll otherwise.
func (d *PluginPrompt) handleSpareKey(msg tea.KeyPressMsg) {
	switch {
	case msg.Code == tea.KeyUp && d.form:
		d.focus(d.current - 1)
	case msg.Code == tea.KeyDown && d.form:
		d.focus(d.current + 1)
	case msg.Code == tea.KeyUp:
		d.scrollBy(-1)
	case msg.Code == tea.KeyDown:
		d.scrollBy(1)
	case msg.Code == tea.KeyPgUp:
		d.scrollBy(-d.page.Dy())
	case msg.Code == tea.KeyPgDown:
		d.scrollBy(d.page.Dy())
	}
}

// scrollBy scrolls the page. Drawing it keeps the scroll within bounds.
func (d *PluginPrompt) scrollBy(rows int) {
	d.scroll += rows
	d.follow = false
}

func (d *PluginPrompt) handleClick(at image.Point) Action {
	// What the pointer is on stays where it is.
	d.follow = false
	for i, f := range d.fields {
		if !at.In(d.visible(f.block)) {
			continue
		}
		d.focus(i)
		if !at.In(f.area) {
			break
		}
		done := false
		d.change(f, func() { done = f.click(at.X-f.area.Min.X, at.Y-f.area.Min.Y) })
		if done && !d.form {
			return d.submit()
		}
		break
	}
	return nil
}

func (d *PluginPrompt) handleWheel(at image.Point, rows int) {
	for _, f := range d.fields {
		if at.In(d.visible(f.area)) && f.wheel(rows) {
			return
		}
	}
	d.scrollBy(rows)
}

// visible returns the part of a field's area that is not scrolled out of
// sight.
func (d *PluginPrompt) visible(area image.Rectangle) image.Rectangle {
	if d.form {
		return area.Intersect(d.page)
	}
	return area
}

// focus gives a field the keyboard. The first follows the last.
func (d *PluginPrompt) focus(i int) {
	d.fields[d.current].focus(false)
	d.current = (i + len(d.fields)) % len(d.fields)
	d.fields[d.current].focus(true)
}

// change runs fn, which lets a field handle input. If its value changes, what
// is known about the old one no longer counts.
func (d *PluginPrompt) change(f *promptField, fn func()) {
	before, _ := f.value()
	fn()
	if after, _ := f.value(); !reflect.DeepEqual(before, after) {
		f.problem = ""
		d.stopCheck()
	}
}

// submit answers the plugin once nothing is missing and the plugin has nothing
// against the values.
func (d *PluginPrompt) submit() Action {
	if d.check != nil {
		return nil
	}
	validating := false
	for i, f := range d.fields {
		if _, empty := f.value(); empty && f.required {
			d.focus(i)
			f.problem = f.missing
			return nil
		}
		validating = validating || f.validate != nil
	}
	if !validating {
		return d.accept()
	}

	// Plugins may take their time, so this must not wait for them. The user
	// can go on typing meanwhile, which stops the check.
	ctx, cancel := context.WithCancel(d.ctx)
	check := &promptCheck{cancel: cancel}
	d.check = check
	return ActionCmd{Cmd: tea.Batch(
		d.send(d.validateCmd(ctx, check)),
		d.sendAfter(checkDelay, checkingMsg{check: check}),
	)}
}

// validateCmd returns a command that has the plugin look at the texts one
// after the other, up to the first that it has something against.
func (d *PluginPrompt) validateCmd(ctx context.Context, check *promptCheck) tea.Cmd {
	texts := make([]string, len(d.fields))
	validate := make([]func(context.Context, string) string, len(d.fields))
	for i, f := range d.fields {
		if value, _ := f.value(); f.validate != nil {
			texts[i], validate[i] = value.(string), f.validate
		}
	}
	return func() tea.Msg {
		for i, text := range texts {
			if validate[i] == nil {
				continue
			}
			if problem := validate[i](ctx, text); problem != "" {
				return checkedMsg{check: check, field: i, problem: problem}
			}
		}
		return checkedMsg{check: check, field: -1}
	}
}

// checked goes on after the plugin has looked at the values.
func (d *PluginPrompt) checked(msg checkedMsg) Action {
	if msg.check != d.check {
		return nil
	}
	d.stopCheck()
	if msg.field >= 0 {
		d.follow = true
		d.focus(msg.field)
		d.fields[msg.field].problem = msg.problem
		return nil
	}
	return d.accept()
}

func (d *PluginPrompt) stopCheck() {
	if d.check != nil {
		d.check.cancel()
		d.check = nil
	}
}

// accept answers the plugin with the values.
func (d *PluginPrompt) accept() Action {
	values := make([]any, len(d.fields))
	for i, f := range d.fields {
		values[i], _ = f.value()
	}
	if d.form {
		return d.finish(values, nil)
	}
	return d.finish(values[0], nil)
}

// countDown waits for the next full second of the time that is left.
func (d *PluginPrompt) countDown() tea.Cmd {
	if d.timeLeft <= 0 {
		return nil
	}
	return d.sendAfter(d.untilNextSecond(), countdownMsg{})
}

func (d *PluginPrompt) untilNextSecond() time.Duration {
	if part := d.timeLeft % time.Second; part > 0 {
		return part
	}
	return time.Second
}

// tick is time passing. When none is left, the dialog answers for the user: a
// yes or no question with its default, and any other with nothing.
func (d *PluginPrompt) tick() Action {
	if d.timeLeft <= 0 {
		return nil
	}
	d.timeLeft -= d.untilNextSecond()
	d.showTimeLeft()
	if d.timeLeft > 0 {
		return ActionCmd{Cmd: d.countDown()}
	}
	if w := d.yesNo(); w != nil {
		return d.finish(w.preset == 0, lua.ErrTimeout)
	}
	return d.finish(nil, lua.ErrTimeout)
}

// keepOpen stops the countdown: the user is there.
func (d *PluginPrompt) keepOpen() {
	d.timeLeft = 0
	d.showTimeLeft()
}

// showTimeLeft puts the countdown on the button it is going to press.
func (d *PluginPrompt) showTimeLeft() {
	if w := d.yesNo(); w != nil {
		w.seconds = d.secondsLeft()
	}
}

func (d *PluginPrompt) secondsLeft() int {
	return int((d.timeLeft + time.Second - 1) / time.Second)
}

// Draw implements [Dialog].
func (d *PluginPrompt) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.com.Styles
	info := ""
	if d.timeLeft > 0 && d.yesNo() == nil {
		info = t.Dialog.SecondaryText.UnsetPadding().Render(" " + strconv.Itoa(d.secondsLeft()) + "s")
	}
	f := d.newPluginFrame(area, d.width, info, d)
	if d.danger {
		f.setDanger()
	}
	if d.check != nil && d.check.frame > 0 {
		frames := spinner.Dot.Frames
		f.rc.Help = t.Dialog.HelpView.Render(
			t.Dialog.Spinner.Render(frames[d.check.frame%len(frames)]) + t.Dialog.Help.ShortDesc.Render("Checking…"))
	}

	var body []string
	var cursor *tea.Cursor
	if d.form {
		body, cursor = d.drawForm(f)
	} else {
		body, cursor = d.drawQuestion(f)
	}
	origin := f.draw(scr, body)
	d.page = d.page.Add(origin)
	for _, field := range d.fields {
		field.block, field.area = field.block.Add(origin), field.area.Add(origin)
	}
	if cursor != nil {
		cursor.X += origin.X
		cursor.Y += origin.Y
	}
	return cursor
}

// drawQuestion returns the body of a prompt with one field: the detail, which
// scrolls if it is long, and the field, which stays put.
func (d *PluginPrompt) drawQuestion(f *pluginFrame) ([]string, *tea.Cursor) {
	const gap = 1
	field := d.fields[0]
	problem := d.problemRows(field, f.inner)
	detail := d.detailRows(d.detail, f.inner)
	least, most := field.size(f.inner)
	if len(detail) > 0 {
		f.fit(gap + 1 + least + len(problem))
	} else {
		f.fit(least + len(problem))
	}

	// The field gets all the rows it can use, except that the detail may
	// have half of them if it is long.
	room := f.rows - len(problem) - gap
	height := max(0, min(len(detail), room-least, max(room/2, room-most)))
	d.scroll = max(0, min(d.scroll, len(detail)-height))
	d.scrollable = height < len(detail)
	d.page = image.Rect(0, 0, f.inner, height)
	var rows []string
	if height > 0 {
		rows = append(scrolled(f.t, detail, f.inner, height, d.scroll), "")
	}
	view, cursor := field.render(f.inner, max(1, min(most, f.rows-len(problem)-len(rows))))
	field.area = image.Rect(0, len(rows), f.inner, len(rows)+lipgloss.Height(view))
	field.block = field.area
	if cursor != nil {
		cursor.Y += len(rows)
	}
	rows = append(rows, strings.Split(view, "\n")...)
	return append(rows, problem...), cursor
}

// drawForm returns the body of a form: the part of its page that is in sight.
func (d *PluginPrompt) drawForm(f *pluginFrame) ([]string, *tea.Cursor) {
	page, cursor := d.formPage(f.inner)
	d.scrollable = len(page) > f.rows
	if d.scrollable {
		// Lists can have a scroll bar of their own, so keep some distance.
		page, cursor = d.formPage(f.inner - 2)
	}
	height := min(len(page), f.rows)
	if d.follow {
		// All of the field, or from its first row on if it is too long, but
		// always the cursor. The detail shows with the first field.
		block := d.fields[d.current].block
		d.scroll = min(max(d.scroll, block.Max.Y-height), block.Min.Y)
		if d.current == 0 && block.Max.Y <= height {
			d.scroll = 0
		}
		if cursor != nil {
			d.scroll = max(d.scroll, cursor.Y-height+1)
		}
	}
	d.scroll = max(0, min(d.scroll, len(page)-height))
	d.page = image.Rect(0, 0, f.inner, height)
	for _, field := range d.fields {
		up := image.Pt(0, d.scroll)
		field.block, field.area = field.block.Sub(up), field.area.Sub(up)
	}
	if cursor != nil {
		cursor.Y -= d.scroll
		if cursor.Y < 0 || cursor.Y >= height {
			cursor = nil
		}
	}
	return scrolled(f.t, page, f.inner, height, d.scroll), cursor
}

// formPage lays out all of a form: the detail and the fields below each other.
// The cursor and the areas of the fields are relative to the page.
func (d *PluginPrompt) formPage(width int) (page []string, cursor *tea.Cursor) {
	if page = d.detailRows(d.detail, width); len(page) > 0 {
		page = append(page, "")
	}
	for i, f := range d.fields {
		if i > 0 {
			page = append(page, "")
		}
		top := len(page)
		page = append(page, d.labelRow(f, i == d.current, width))
		page = append(page, d.detailRows(f.detail, width)...)
		_, most := f.size(width)
		view, cur := f.render(width, most)
		f.area = image.Rect(0, len(page), width, len(page)+lipgloss.Height(view))
		if cur != nil && i == d.current {
			cursor = cur
			cursor.Y += len(page)
		}
		page = append(page, strings.Split(view, "\n")...)
		page = append(page, d.problemRows(f, width)...)
		f.block = image.Rect(0, top, width, len(page))
	}
	return page, cursor
}

// labelRow names a field the way the arguments dialog does.
func (d *PluginPrompt) labelRow(f *promptField, current bool, width int) string {
	s := d.com.Styles.Dialog.Arguments
	label, mark := s.InputLabelBlurred, s.InputRequiredMarkBlurred
	if current {
		label, mark = s.InputLabelFocused, s.InputRequiredMarkFocused
	}
	note := ""
	switch {
	case f.required:
		note = mark.String()
	case f.optional:
		note = " " + s.InputLabelBlurred.Render("optional")
	}
	return " " + label.Render(ansi.Truncate(f.label, max(1, width-2-lipgloss.Width(note)), "…")) + note
}

func (d *PluginPrompt) detailRows(detail string, width int) []string {
	if detail == "" {
		return nil
	}
	style := d.com.Styles.Dialog.PromptMessage
	// One column stays free for a scroll bar.
	rows := wrapLines(detail, width-style.GetHorizontalFrameSize()-1)
	return strings.Split(style.Render(strings.Join(rows, "\n")), "\n")
}

func (d *PluginPrompt) problemRows(f *promptField, width int) []string {
	if f.problem == "" {
		return nil
	}
	style := d.com.Styles.Dialog.TitleError.Padding(0, 1)
	rows := clampRows(wrapLines(f.problem, width-style.GetHorizontalFrameSize()), maxProblemRows)
	return strings.Split(style.Render(strings.Join(rows, "\n")), "\n")
}

// ShortHelp implements [help.KeyMap].
func (d *PluginPrompt) ShortHelp() []key.Binding {
	field := d.fields[d.current]
	enter, rest := d.keyMap.Enter, field.keys()
	if d.form && d.current < len(d.fields)-1 {
		enter.SetHelp("enter", "next")
		if d.ctrlEnter {
			rest = append(rest, d.keyMap.Submit)
		}
	}
	if _, ok := field.promptWidget.(*writeWidget); ok {
		rest = append(rest, d.keyMap.Editor)
	}
	if d.yesNo() != nil && d.scrollable {
		rest = append(rest, d.keyMap.Scroll)
	}
	return dialogHelp(enter, cancelKey, rest...)
}

// FullHelp implements [help.KeyMap].
func (d *PluginPrompt) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}
