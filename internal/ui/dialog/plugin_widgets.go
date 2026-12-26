package dialog

import (
	"cmp"
	"fmt"
	"image"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/x/ansi"
)

// noMouse is for widgets that do without the mouse, or some of it.
type noMouse struct{}

func (noMouse) click(int, int) bool { return false }
func (noMouse) motion(int, int)     {}
func (noMouse) release()            {}
func (noMouse) wheel(int) bool      { return false }

// confirmWidget is a yes and a no button.
type confirmWidget struct {
	noMouse
	com *common.Common
	// The buttons are 0 for yes and 1 for no.
	labels           [2]string
	selected, preset int
	danger           bool
	// alone is set in a dialog of its own, where a button answers.
	alone, focused bool
	// seconds counts down on the preset button if it is not 0.
	seconds int
	hover   image.Point
	buttons [2]image.Rectangle

	keyMap struct{ Switch, Yes, No, Answer key.Binding }
}

const (
	yesNoPadding = 3
	yesNoGap     = 2

	// minConfirmWidth has room for all of the help line.
	minConfirmWidth = 56
)

func newConfirmWidget(com *common.Common, ask lua.Confirm, alone bool) (*confirmWidget, int) {
	w := &confirmWidget{
		com:    com,
		labels: [2]string{cmp.Or(ask.Yes, "Yes"), cmp.Or(ask.No, "No")},
		danger: ask.Danger,
		alone:  alone,
		hover:  image.Pt(-1, -1),
	}
	if !ask.Default {
		w.selected, w.preset = 1, 1
	}
	w.keyMap.Switch = key.NewBinding(key.WithKeys("left", "right", "h", "l", "tab", "shift+tab"), key.WithHelp("←/→", "choose"))
	w.keyMap.Yes = key.NewBinding(key.WithKeys("y", "Y"), key.WithHelp("y/n", "answer"))
	w.keyMap.No = key.NewBinding(key.WithKeys("n", "N"))
	w.keyMap.Answer = key.NewBinding(key.WithKeys("space"))
	return w, max(minConfirmWidth, lipgloss.Width(w.labels[0])+lipgloss.Width(w.labels[1])+4*yesNoPadding+yesNoGap+2)
}

func (w *confirmWidget) focus(on bool) { w.focused = on }

func (w *confirmWidget) handle(msg tea.Msg) (cmd tea.Cmd, used, done bool) {
	press, ok := msg.(tea.KeyPressMsg)
	switch {
	case !ok:
		return nil, false, false
	case key.Matches(press, w.keyMap.Switch):
		w.selected = 1 - w.selected
		return nil, true, false
	case key.Matches(press, w.keyMap.Yes):
		w.selected = 0
	case key.Matches(press, w.keyMap.No):
		w.selected = 1
	case key.Matches(press, w.keyMap.Answer) && w.alone:
	default:
		return nil, false, false
	}
	return nil, true, true
}

func (w *confirmWidget) value() (any, bool) { return w.selected == 0, false }

// views draws the buttons for a dialog of the given width.
func (w *confirmWidget) views(width int) (views [2]string, stacked bool) {
	for i, label := range w.labels {
		t := w.com.Styles
		if w.danger && i == 0 {
			danger := *t
			danger.Button.Focused = danger.Button.Negative
			t = &danger
		}
		if w.seconds > 0 && i == w.preset {
			label = fmt.Sprintf("%s (%d)", label, w.seconds)
		}
		// The keys only fit labels that start with their letter.
		underline := -1
		if strings.HasPrefix(strings.ToLower(label), "yn"[i:i+1]) {
			underline = 0
		}
		views[i] = common.Button(t, common.ButtonOpts{
			Text:           ansi.Truncate(label, max(1, width-2*yesNoPadding-2), "…"),
			UnderlineIndex: underline,
			Selected:       i == w.selected && w.focused,
			// Without the keyboard, the chosen button still stands out.
			Hovered: w.hover.In(w.buttons[i]) || i == w.selected && !w.focused,
			Padding: yesNoPadding,
		})
	}
	return views, lipgloss.Width(views[0])+yesNoGap+lipgloss.Width(views[1])+2 > width
}

func (w *confirmWidget) size(width int) (least, most int) {
	if _, stacked := w.views(width); stacked {
		return 2, 2
	}
	return 1, 1
}

func (w *confirmWidget) render(width, _ int) (string, *tea.Cursor) {
	views, stacked := w.views(width)
	if stacked {
		var rows [2]string
		for i, view := range views {
			left := max(0, (width-lipgloss.Width(view))/2)
			rows[i] = strings.Repeat(" ", left) + view
			w.buttons[i] = image.Rect(left, i, left+lipgloss.Width(view), i+1)
		}
		return rows[0] + "\n" + rows[1], nil
	}
	// Alone they go to the right, as in the permission dialog, and in a form
	// below their label.
	yes, no := lipgloss.Width(views[0]), lipgloss.Width(views[1])
	left := 1
	if w.alone {
		left = width - 1 - no - yesNoGap - yes
	}
	w.buttons[0] = image.Rect(left, 0, left+yes, 1)
	w.buttons[1] = image.Rect(left+yes+yesNoGap, 0, left+yes+yesNoGap+no, 1)
	return strings.Repeat(" ", left) + views[0] + strings.Repeat(" ", yesNoGap) + views[1], nil
}

func (w *confirmWidget) keys() []key.Binding {
	return []key.Binding{w.keyMap.Switch, w.keyMap.Yes}
}

func (w *confirmWidget) motion(x, y int) { w.hover = image.Pt(x, y) }

func (w *confirmWidget) click(x, y int) bool {
	for i, button := range w.buttons {
		if image.Pt(x, y).In(button) {
			w.selected = i
			return true
		}
	}
	return false
}

// inputWidget is a line of text.
type inputWidget struct {
	noMouse
	com   *common.Common
	input textinput.Model
}

func newInputWidget(com *common.Common, ask lua.Input) (*inputWidget, int) {
	w := &inputWidget{com: com, input: newPluginInput(ask.Placeholder)}
	if ask.Password {
		w.input.EchoMode = textinput.EchoPassword
		w.input.EchoCharacter = '•'
	}
	w.input.SetValue(ask.Value)
	return w, 60
}

// newPluginInput returns a text input that looks like those of other dialogs.
func newPluginInput(placeholder string) textinput.Model {
	input := textinput.New()
	input.SetVirtualCursor(false)
	input.Prompt = "> "
	input.Placeholder = placeholder
	return input
}

// renderPluginInput draws an input for a dialog of the given width.
func renderPluginInput(com *common.Common, input *textinput.Model, width int) (string, *tea.Cursor) {
	t := com.Styles
	input.SetStyles(t.TextInput)
	sizeDialogInput(t, input, width)
	view := input.View()
	if input.Value() == "" && input.Placeholder != "" {
		// The input itself cuts a placeholder by characters, which garbles
		// wide ones.
		styles := t.TextInput.Blurred
		if input.Focused() {
			styles = t.TextInput.Focused
		}
		view = styles.Prompt.Render(input.Prompt) + styles.Placeholder.Render(ansi.Truncate(input.Placeholder, input.Width(), "…"))
	}
	frame := t.Dialog.InputPrompt.UnsetMarginTop().UnsetMarginBottom()
	cursor := input.Cursor()
	if cursor != nil {
		cursor.X += frame.GetMarginLeft()
	}
	return frame.Render(view), cursor
}

func (w *inputWidget) focus(on bool) {
	if on {
		w.input.Focus()
	} else {
		w.input.Blur()
	}
}

func (w *inputWidget) handle(msg tea.Msg) (cmd tea.Cmd, used, done bool) {
	if press, ok := msg.(tea.KeyPressMsg); ok {
		switch press.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
			return nil, false, false
		}
	}
	w.input, cmd = w.input.Update(msg)
	return cmd, true, false
}

func (w *inputWidget) value() (any, bool) {
	text := w.input.Value()
	return text, strings.TrimSpace(text) == ""
}

func (w *inputWidget) size(int) (least, most int) { return 1, 1 }

func (w *inputWidget) render(width, _ int) (string, *tea.Cursor) {
	return renderPluginInput(w.com, &w.input, width)
}

func (w *inputWidget) keys() []key.Binding { return nil }

// writeWidget is a text of several lines.
type writeWidget struct {
	noMouse
	com     *common.Common
	editor  textarea.Model
	rows    int         // the most it takes
	drawn   image.Point // the size it had last
	newline key.Binding
}

// writeBar is the bar on the left of a text, and the space after it.
const writeBar = "┃ "

func newWriteWidget(com *common.Common, ask lua.Write, alone bool) (*writeWidget, int) {
	w := &writeWidget{
		com:    com,
		editor: newQuestionTextarea(com.Styles, ask.Placeholder, 0),
		rows:   4,
		// ctrl+j works in every terminal, unlike the others.
		newline: key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"), key.WithHelp("ctrl+j", "newline")),
	}
	width := defaultDialogMaxWidth
	if alone {
		w.rows, width = 12, 80
	}
	w.editor.DynamicHeight = false
	// The height is set for every frame. A maximum would also bound how many
	// wrapped lines the editor remembers, and make long texts slow.
	w.editor.MaxHeight = 0
	w.editor.SetValue(ask.Value)
	return w, width
}

func (w *writeWidget) focus(on bool) {
	if on {
		w.editor.Focus()
	} else {
		w.editor.Blur()
	}
}

func (w *writeWidget) handle(msg tea.Msg) (cmd tea.Cmd, used, done bool) {
	switch msg := msg.(type) {
	case PluginTextMsg:
		w.editor.SetValue(string(msg))
		w.showCursor()
		return nil, true, false
	case tea.KeyPressMsg:
		if key.Matches(msg, w.newline) {
			w.editor.DeleteSelection()
			w.editor.InsertRune('\n')
			w.showCursor()
			return nil, true, false
		}
		// Going beyond the first or last row leaves the text.
		row := w.editor.LineInfo()
		switch {
		case msg.Code == tea.KeyUp && msg.Mod == 0 && w.editor.Line() == 0 && row.RowOffset == 0,
			msg.Code == tea.KeyDown && msg.Mod == 0 && w.editor.Line() == w.editor.LineCount()-1 && row.RowOffset == row.Height-1:
			return nil, false, false
		}
	}
	w.editor, cmd = w.editor.Update(msg)
	return cmd, true, false
}

// showCursor scrolls to the cursor, which the editor does by itself only for
// the keys it handles.
func (w *writeWidget) showCursor() { w.editor, _ = w.editor.Update(nil) }

func (w *writeWidget) value() (any, bool) {
	text := w.editor.Value()
	return text, strings.TrimSpace(text) == ""
}

func (w *writeWidget) size(int) (least, most int) { return min(3, w.rows), w.rows }

func (w *writeWidget) render(width, rows int) (string, *tea.Cursor) {
	t := w.com.Styles
	bar := t.TextInput.Blurred.Prompt.Render(writeBar)
	if w.editor.Focused() {
		bar = t.Editor.QuestionCursorBar.Render(writeBar)
	}
	bar = " " + bar
	barWidth := lipgloss.Width(bar)

	w.editor.SetStyles(questionTextareaStyles(t))
	if size := image.Pt(width, rows); size != w.drawn {
		w.drawn = size
		w.editor.SetWidth(max(1, width-barWidth-1))
		w.editor.SetHeight(rows)
		w.showCursor()
	}
	lines := strings.Split(w.editor.View(), "\n")
	for i, line := range lines {
		lines[i] = bar + line
	}
	cursor := w.editor.Cursor()
	if cursor != nil {
		cursor.X += barWidth
	}
	return strings.Join(lines, "\n"), cursor
}

func (w *writeWidget) keys() []key.Binding { return []key.Binding{w.newline} }

// textX is where x is in the text, right of the bar.
func (w *writeWidget) textX(x int) int { return x - 1 - lipgloss.Width(writeBar) }

func (w *writeWidget) click(x, y int) bool {
	w.editor.BeginSelection(w.textX(x), y)
	return false
}

func (w *writeWidget) motion(x, y int) { w.editor.ExtendSelection(w.textX(x), y) }

func (w *writeWidget) release() { w.editor.EndSelection() }
