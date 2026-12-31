package lua_test

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// fieldProgram opens a program with a single text field, made with the given options,
// that reports whether the field used the last message.
func fieldProgram(t *testing.T, options string) (*lua.Program, *programStage) {
	t.Helper()
	_, s := playPrograms(t, `
		crush.on("start", function()
			crush.ui.run {
				field = crush.ui.textinput `+options+`,
				update = function(self, msg)
					if msg.assign then
						self.field[msg.assign] = msg.value
					elseif msg.type ~= "resize" then
						self.used = self.field:update(msg)
					elseif self.field:update(msg) then
						error("the size is for everyone")
					end
				end,
				view = function(self) return { self.field, (self.used and "+" or "-") .. self.field.value } end,
			}
		end)`)
	return s.next(t), s
}

// fieldLooks waits until the program with a field shows it like this: the cursor in
// brackets, and after it "+" if the field used the last message, with its
// value.
func fieldLooks(t *testing.T, program *lua.Program, want string) {
	t.Helper()
	got := ""
	ok := func() bool {
		got = fieldText(program.View().Node(20, 10))
		return got == want
	}
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			require.Equal(t, want, got)
		}
	}
}

// fieldText is the text of a node with reversed cells in brackets, without blanks
// at the ends of lines.
func fieldText(n *lua.Node) string {
	if n == nil {
		return ""
	}
	if n.Bool("reverse") {
		return "[" + n.Text + "]"
	}
	var parts []string
	for _, child := range n.Children {
		parts = append(parts, fieldText(child))
	}
	switch n.Kind {
	case "row":
		return strings.TrimRight(strings.Join(parts, ""), " ")
	case "col":
		return n.Text + strings.Join(parts, "\n")
	}
	return n.Text
}

func TestTextField(t *testing.T) {
	t.Parallel()
	program, _ := fieldProgram(t, `{}`)
	fieldLooks(t, program, "> [ ]\n-")
	pressKeys(program, "h", "i")
	fieldLooks(t, program, "> hi[ ]\n+hi")

	for _, step := range []struct{ key, want string }{
		{"left", "> h[i]\n+hi"},
		{"ctrl+a", "> [h]i\n+hi"},
		{"left", "> [h]i\n-hi"}, // Nothing to do, so it is the program's.
		{"backspace", "> [h]i\n-hi"},
		{"delete", "> [i]\n+i"},
		{"end", "> i[ ]\n+i"},
		{"up", "> i[ ]\n-i"},
		{"tab", "> i[ ]\n-i"},
		{"enter", "> i[ ]\n-i"},
		{"f5", "> i[ ]\n-i"},
		{"ctrl+x", "> i[ ]\n-i"},
		{"+", "> i+[ ]\n+i+"},
	} {
		pressKeys(program, step.key)
		fieldLooks(t, program, step.want)
	}
	program.Send(lua.Event{"type": "key", "key": "space", "text": " ", "action": "repeat"})
	program.Send(lua.Event{"type": "paste", "text": "two words\nand\ttabs"})
	fieldLooks(t, program, "> wo words and tabs[ ]\n+i+ two words and tabs")
	pressKeys(program, "ctrl+w", "alt+b")
	fieldLooks(t, program, "> i+ two words [a]nd\n+i+ two words and ")
	pressKeys(program, "ctrl+k", "ctrl+u")
	fieldLooks(t, program, "> [ ]\n+")
	program.Send(lua.Event{"type": "key", "key": "a", "text": "a", "action": "release"})
	program.Send(lua.Event{"type": "tick"})
	program.Send(lua.Event{"type": "key"})
	program.Send(lua.Event{"type": "paste"})
	fieldLooks(t, program, "> [ ]\n-")
}

func TestTextFieldWithWideCharacters(t *testing.T) {
	t.Parallel()
	program, _ := fieldProgram(t, `{ value = "日本語", prompt = "名: " }`)
	fieldLooks(t, program, "名: 日本語[ ]\n-日本語")
	pressKeys(program, "left", "left")
	fieldLooks(t, program, "名: 日[本]語\n+日本語")
	pressKeys(program, "é")
	fieldLooks(t, program, "名: 日é[本]語\n+日é本語")
	program.Send(lua.Event{"type": "paste", "text": "👨‍👩‍👧e\u0301"})
	fieldLooks(t, program, "名: 日é👨‍👩‍👧e\u0301[本]語\n+日é👨‍👩‍👧e\u0301本語")
}

func TestTextFieldOptions(t *testing.T) {
	t.Parallel()
	program, s := fieldProgram(t, `{ placeholder = "Your\nname", width = 12, prompt = "", on_submit = function(text) crush.notify("got " .. text) end }`)
	assign := func(option string, value any) {
		program.Send(lua.Event{"assign": option, "value": value})
	}
	fieldLooks(t, program, "[Y]our name\n-")
	pressKeys(program, "enter")
	fieldLooks(t, program, "[Y]our name\n+")
	assign("value", "0123456789abcdef")
	fieldLooks(t, program, "56789abcdef[ ]\n+0123456789abcdef")
	pressKeys(program, "enter", "home")
	fieldLooks(t, program, "[0]123456789ab\n+0123456789abcdef")
	s.WaitMessages(t, "got ", "got 0123456789abcdef")

	assign("width", 60)
	assign("prompt", "$ ")
	fieldLooks(t, program, "$ [0]123456789abcdef\n+0123456789abcdef")
	assign("password", true)
	fieldLooks(t, program, "$ [•]•••••••••••••••\n+0123456789abcdef")
	assign("focused", false)
	pressKeys(program, "x", "enter")
	fieldLooks(t, program, "$ ••••••••••••••••\n-0123456789abcdef")
	assign("focused", true)
	assign("password", false)
	assign("on_submit", nil)
	pressKeys(program, "enter")
	fieldLooks(t, program, "$ [0]123456789abcdef\n-0123456789abcdef")

	// The cursor shows only where typing goes.
	program.Send(lua.Event{"type": "focus", "focused": false})
	fieldLooks(t, program, "$ 0123456789abcdef\n-0123456789abcdef")
	program.Send(lua.Event{"type": "focus", "focused": true})
	fieldLooks(t, program, "$ [0]123456789abcdef\n-0123456789abcdef")
	require.Len(t, s.Messages(), 2)
}

func TestTextFieldFillsTheProgram(t *testing.T) {
	t.Parallel()
	program, _ := fieldProgram(t, `{ value = ("x"):rep(50) }`)
	pressKeys(program, "x")
	fieldLooks(t, program, "> "+strings.Repeat("x", 17)+"[ ]\n+"+strings.Repeat("x", 51))
}

func TestTextFieldWithSeveralLines(t *testing.T) {
	t.Parallel()
	program, _ := fieldProgram(t, `{ multiline = true, height = 3, placeholder = "Notes" }`)
	fieldLooks(t, program, "> [N]otes\n-")
	pressKeys(program, "a", "enter", "b")
	fieldLooks(t, program, "> a\n  b[ ]\n+a\nb")
	pressKeys(program, "up")
	fieldLooks(t, program, "> a[ ]\n  b\n+a\nb")
	pressKeys(program, "up")
	fieldLooks(t, program, "> a[ ]\n  b\n-a\nb")
	pressKeys(program, "left")
	fieldLooks(t, program, "> [a]\n  b\n+a\nb")
	program.Send(lua.Event{"type": "paste", "text": "1\n2\n3\n4\n5\n6\n7\n8\n9\n"})
	fieldLooks(t, program, "  8\n  9\n  [a]\n+1\n2\n3\n4\n5\n6\n7\n8\n9\na\nb")
	pressKeys(program, "ctrl+shift+a", "x")
	fieldLooks(t, program, "> x[ ]\n+x")
	pressKeys(program, "shift+left")
	fieldLooks(t, program, "> [x]\n+x")
}

func TestTextFieldWithSeveralLinesSubmits(t *testing.T) {
	t.Parallel()
	program, s := fieldProgram(t, `{ multiline = true, on_submit = function(text) crush.sleep(0.01) crush.notify(text) end }`)
	pressKeys(program, "a", "shift+enter", "b", "ctrl+j", "c", "enter")
	s.WaitMessages(t, "a\nb\nc")
	fieldLooks(t, program, "> a\n  b\n  c[ ]\n+a\nb\nc")
}

func TestBadTextFields(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.ui.textinput("name")`:                                 `table expected`,
		`crush.ui.textinput { vale = "x" }`:                          `unknown field "vale"; the fields are focused, height, multiline, on_submit, `,
		`crush.ui.textinput { value = 12 }`:                          `value must be a string, not a number`,
		`crush.ui.textinput { width = "12" }`:                        `width must be a number, not a string`,
		`crush.ui.textinput { on_submit = "x" }`:                     `on_submit must be a function`,
		`crush.ui.textinput { password = true, multiline = true }`:   `a field for a password has a single line`,
		`local f = crush.ui.textinput {} f.color = "red"`:            `test.lua:1: unknown field "color"`,
		`local f = crush.ui.textinput {} f.multiline = true`:         `multiline can't change`,
		`local f = crush.ui.textinput {} f.value = {} f.value = "x"`: `value must be a string, not a table`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}

	// None of these make sense, but none of them may break anything.
	m := luatest.Load(t, `
		crush.on("go.on", function(ev)
			for _, n in ipairs { 0 / 0, 1 / 0, -1 / 0, -5, 0, 0.5 } do
				for _, multiline in ipairs { true, false } do
					local f = crush.ui.textinput { width = n, height = n, multiline = multiline, value = "a\0b\27[31m\255\r\n", prompt = "\27\n\255" }
					f:update { type = "resize", width = n }
					f:update { type = "key", key = "x", text = "\255" }
					f:update { type = "key", key = {}, text = 5 }
					f:update { type = "paste", text = ("long\n"):rep(20) }
					f:update("not a table")
					f:update()
				end
			end
			local ok, err = pcall(function() crush.ui.textinput {}.color = "red" end)
			ev.err = err
			ev.done = true
		end)`, nil)
	ev := m.Emit(t.Context(), "go.on", "", lua.Event{})
	require.Equal(t, true, ev["done"])
	require.Contains(t, ev["err"], `unknown field "color"`)
}
