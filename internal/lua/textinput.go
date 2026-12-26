package lua

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	glua "github.com/yuin/gopher-lua"
)

const (
	// textFieldWidth is how wide a text field is while neither the plugin
	// nor the program it is in says.
	textFieldWidth = 40

	// textFieldHeight is how many lines a text field with several shows
	// before it scrolls, unless the plugin says.
	textFieldHeight = 8
)

// textField is a text field that a program keeps in its model. The editing is
// left to the text input of Bubbles, or to its text area for several lines,
// so a field behaves like any other in Crush.
//
// The Lua table of the field is the node that a view shows, drawn anew after
// every change. The options, the value among them, are behind its metatable
// for assignments to take effect.
type textField struct {
	p       *Plugin
	node    *glua.LTable
	options *glua.LTable

	// One of the two is set, and it is editor too.
	line   *textinput.Model
	area   *textarea.Model
	editor textEditor

	onSubmit *glua.LFunction
	room     int  // how wide the program is
	away     bool // the program does not get the keys
}

// textEditor is what the text input and the text area have in common.
type textEditor interface {
	Value() string
	SetValue(string)
	Focus() tea.Cmd
	Blur()
	Focused() bool
	View() string
}

// newTextField implements crush.ui.textinput(options). It returns a field to
// keep in the model, to pass messages to and to put into the view:
//
//	self.name = crush.ui.textinput { placeholder = "Name" }
//	...
//	if self.name:update(msg) then return end
//
// update returns whether the message changed anything. The options can be read
// and assigned at any time: value, placeholder, prompt, width, focused,
// password, multiline, height as the most lines to show, and on_submit, which
// is called with the value for the enter key.
func (p *Plugin) newTextField(L *glua.LState) int {
	f := &textField{p: p, node: L.NewTable(), options: L.NewTable(), room: textFieldWidth}
	f.options.RawSetString("focused", glua.LTrue)
	L.OptTable(1, L.NewTable()).ForEach(f.options.RawSet)
	if f.options.RawGetString("multiline") == glua.LTrue {
		f.area = newFieldArea()
		f.editor = f.area
	} else {
		f.line = newFieldLine()
		f.editor = f.line
	}
	if err := f.apply(L); err != nil {
		L.ArgError(1, err.Error())
	}

	update := L.NewFunction(f.update)
	meta := L.SetFuncs(L.NewTable(), map[string]glua.LGFunction{
		"__index": func(L *glua.LState) int {
			if L.Get(2) == glua.LString("update") {
				L.Push(update)
			} else {
				L.Push(f.options.RawGet(L.Get(2)))
			}
			return 1
		},
		"__newindex": f.assign,
	})
	L.SetMetatable(f.node, meta)
	L.Push(f.node)
	return 1
}

// The components mark their parts with these styles, which draw turns into
// colors of the theme.
var (
	promptMark  = lipgloss.NewStyle().Bold(true)
	hintMark    = lipgloss.NewStyle().Faint(true)
	blurredMark = lipgloss.NewStyle().Italic(true)
	cursorMark  = lipgloss.NewStyle().Reverse(true)
)

func newFieldLine() *textinput.Model {
	line := textinput.New()
	line.EchoCharacter = '•'
	line.SetStyles(textinput.Styles{
		Focused: textinput.StyleState{Prompt: promptMark, Placeholder: hintMark},
		Blurred: textinput.StyleState{Prompt: blurredMark, Placeholder: hintMark, Text: blurredMark},
	})
	// These keys are for suggestions, which a field does not have.
	line.KeyMap.AcceptSuggestion.SetEnabled(false)
	line.KeyMap.NextSuggestion.SetEnabled(false)
	line.KeyMap.PrevSuggestion.SetEnabled(false)
	return &line
}

func newFieldArea() *textarea.Model {
	area := textarea.New()
	area.ShowLineNumbers = false
	area.DynamicHeight = true
	area.MaxWidth = 0
	// Unless this is set, MaxHeight limits the text and not just the view.
	area.MaxContentHeight = 100_000
	area.SetStyles(textarea.Styles{
		Focused: textarea.StyleState{Prompt: promptMark, Placeholder: hintMark, Selection: cursorMark},
		Blurred: textarea.StyleState{Prompt: blurredMark, Placeholder: hintMark, Text: blurredMark, CursorLine: blurredMark},
	})
	// As in Crush's editor.
	area.KeyMap.InsertNewline.SetKeys("enter", "shift+enter", "alt+enter", "ctrl+j")
	area.KeyMap.SelectAll.SetKeys("ctrl+shift+a")
	return &area
}

// assign implements field.option = value.
func (f *textField) assign(L *glua.LState) int {
	name := L.CheckAny(2)
	old := f.options.RawGet(name)
	f.options.RawSet(name, L.Get(3))
	if err := f.apply(L); err != nil {
		f.options.RawSet(name, old)
		L.RaiseError("%s", err.Error())
	}
	return 0
}

// apply has the component follow the options.
func (f *textField) apply(L *glua.LState) error {
	s := &spec{table: f.options}
	value := s.str("value", "")
	placeholder, prompt := plainLine(s.str("placeholder", "")), plainLine(s.str("prompt", "> "))
	width, height := toCells(s.num("width", float64(f.room))), toCells(s.num("height", textFieldHeight))
	focused, password := s.flag("focused", true), s.flag("password", false)
	multiline := s.flag("multiline", false)
	onSubmit := s.fn("on_submit")
	if err := s.done(); err != nil {
		return err
	}
	if multiline != (f.area != nil) {
		return errors.New("multiline can't change once there is a field; make another one")
	}
	if multiline && password {
		return errors.New("a field for a password has a single line; leave out multiline")
	}

	f.onSubmit = onSubmit
	promptWidth := ansi.StringWidth(prompt)
	if f.area != nil {
		f.area.Placeholder = placeholder
		f.area.SetPromptFunc(promptWidth, func(line textarea.PromptInfo) string {
			if line.LineNumber == 0 {
				return prompt
			}
			return "" // Filled up with blanks.
		})
		f.area.MaxHeight = height
		f.area.SetWidth(width)
	} else {
		f.line.Placeholder, f.line.Prompt = placeholder, prompt
		f.line.EchoMode = textinput.EchoNormal
		if password {
			f.line.EchoMode = textinput.EchoPassword
		}
		// The cursor takes a cell of its own at the end of the text.
		f.line.SetWidth(max(1, width-promptWidth-1))
		f.line.SetCursor(f.line.Position())
	}
	if value != f.editor.Value() {
		f.editor.SetValue(value)
		if f.line != nil {
			f.line.CursorEnd()
		}
	}
	if focused && !f.away {
		f.editor.Focus()
	} else {
		f.editor.Blur()
	}
	f.draw(L)
	return nil
}

// update implements field:update(msg).
func (f *textField) update(L *glua.LState) int {
	used := false
	// What is not a table did not come from Crush.
	if msg, ok := L.Get(2).(*glua.LTable); ok {
		text := func(name string) string {
			s, _ := msg.RawGetString(name).(glua.LString)
			return string(s)
		}
		switch text("type") {
		case "key":
			used = text("action") != "release" && f.press(L, text("key"), text("text"))
		case "paste":
			used = f.edit(L, tea.PasteMsg{Content: text("text")})
		case "resize":
			if width, ok := msg.RawGetString("width").(glua.LNumber); ok {
				f.room = toCells(float64(width))
				_ = f.apply(L) // The options have been fine before.
			}
		case "focus":
			f.away = msg.RawGetString("focused") == glua.LFalse
			_ = f.apply(L)
		}
	}
	L.Push(glua.LBool(used))
	return 1
}

// press handles a key, given by its name and by the text it types, if any. It
// returns whether the field had a use for it.
func (f *textField) press(L *glua.LState, name, text string) bool {
	if name == "enter" && f.onSubmit != nil && f.editor.Focused() {
		L.Push(f.onSubmit)
		L.Push(glua.LString(f.editor.Value()))
		L.Call(1, 0)
		return true
	}
	// The components look at the name of a key to find out what it does, and
	// if that is nothing, they type its text.
	press := tea.KeyPressMsg{Code: tea.KeyExtended, Text: name}
	if !f.binds(press) {
		press.Text = text
	}
	return press.Text != "" && f.edit(L, press)
}

// binds reports whether a key does something other than typing.
func (f *textField) binds(press tea.KeyPressMsg) bool {
	var keyMap reflect.Value
	if f.area != nil {
		keyMap = reflect.ValueOf(f.area.KeyMap)
	} else {
		keyMap = reflect.ValueOf(f.line.KeyMap)
	}
	for i := range keyMap.NumField() {
		if binding, ok := keyMap.Field(i).Interface().(key.Binding); ok && key.Matches(press, binding) {
			return true
		}
	}
	return false
}

// edit gives the component a message, and then the result of what it asked
// for, such as the clipboard's text for ctrl+v. It returns whether that
// changed anything.
func (f *textField) edit(L *glua.LState, msg tea.Msg) bool {
	before := f.state()
	for msg != nil {
		var cmd tea.Cmd
		if f.area != nil {
			*f.area, cmd = f.area.Update(msg)
		} else {
			*f.line, cmd = f.line.Update(msg)
		}
		msg = nil
		if cmd != nil {
			f.p.release(L, func(context.Context) { msg = cmd() })
		}
	}
	f.draw(L)
	return f.state() != before
}

// fieldState is what editing changes.
type fieldState struct {
	value, selected string
	line, column    int
}

func (f *textField) state() fieldState {
	if f.area != nil {
		return fieldState{f.area.Value(), f.area.SelectedText(), f.area.Line(), f.area.Column()}
	}
	return fieldState{value: f.line.Value(), column: f.line.Position()}
}

// draw makes the field's table the node that looks like the component.
func (f *textField) draw(L *glua.LState) {
	f.options.RawSetString("value", glua.LString(f.editor.Value()))
	for i := f.node.Len(); i > 0; i-- {
		f.node.RawSetInt(i, glua.LNil)
	}
	lines := strings.Split(f.editor.View(), "\n")
	if f.line != nil {
		f.node.RawSetString(kindField, glua.LString("row"))
		appendSpans(L, f.node, lines[0])
		return
	}
	f.node.RawSetString(kindField, glua.LString("col"))
	for _, line := range lines {
		row := L.NewTable()
		row.RawSetString(kindField, glua.LString("row"))
		appendSpans(L, row, line)
		f.node.Append(row)
	}
}

// appendSpans adds text nodes to a row that look like a line of a component.
func appendSpans(L *glua.LState, row *glua.LTable, line string) {
	screen := uv.NewScreenBuffer(ansi.StringWidth(line), 1)
	screen.Method = ansi.GraphemeWidth // As StringWidth counts.
	uv.NewStyledString(line).Draw(screen, screen.Bounds())
	var text strings.Builder
	var mark uint8
	flush := func() {
		if text.Len() == 0 {
			return
		}
		node := L.NewTable()
		node.RawSetString(kindField, glua.LString("text"))
		node.Append(glua.LString(text.String()))
		switch {
		case mark&uv.AttrReverse != 0:
			node.RawSetString("reverse", glua.LTrue)
		case mark&uv.AttrBold != 0:
			node.RawSetString("fg", glua.LString("accent"))
		case mark&uv.AttrFaint != 0:
			node.RawSetString("fg", glua.LString("fg_most_subtle"))
		case mark&uv.AttrItalic != 0:
			node.RawSetString("fg", glua.LString("fg_more_subtle"))
		}
		row.Append(node)
		text.Reset()
	}
	for x := range screen.Bounds().Dx() {
		cell := screen.CellAt(x, 0)
		if cell == nil || cell.Width == 0 {
			continue // The second half of a wide character.
		}
		if cell.Style.Attrs != mark {
			flush()
			mark = cell.Style.Attrs
		}
		text.WriteString(cell.Content)
	}
	flush()
}
