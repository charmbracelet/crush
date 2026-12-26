package model

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func (w *pluginWorkspace) MCPResources() map[string][]*mcp.Resource { return nil }

func (w *pluginWorkspace) ListFiles(context.Context) ([]string, error) {
	return []string{"main.go", "numbers.go"}, nil
}

func (w *pluginWorkspace) HostContext(context.Context) (host proto.HostContext, err error) {
	return host, nil
}

// newEditorUI returns a UI with plugins, one per source, called a, b and so
// on.
func newEditorUI(t *testing.T, sources ...string) *pluginUI {
	t.Helper()
	files := make(map[string]string)
	for i, source := range sources {
		files[string(rune('a'+i))+".lua"] = source
	}
	p := newPluginsUI(t, luatest.LoadFiles(t, files, lua.Options{}, &luatest.Fake{}))
	for _, plugin := range p.plugins.Plugins() {
		require.NoError(t, plugin.Err)
	}
	// How fast the machine is must not decide a test.
	p.pluginEditor.keyWait = time.Minute
	return p
}

// path returns where a file of the project is, which is next to the plugins.
func (p *pluginUI) path(name string) string {
	return filepath.Join(filepath.Dir(p.plugins.Plugins()[0].File), name)
}

// addFile puts a file into the project.
func (p *pluginUI) addFile(name, content string) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(p.path(name), []byte(content), 0o644))
}

// handleKeys waits until every key is handled.
func (p *pluginUI) handleKeys() {
	p.t.Helper()
	p.until("handling every key", func() bool { return p.pluginEditor.shown == nil })
}

// hasText waits until every key is handled and then expects this in the
// editor.
func (p *pluginUI) hasText(want string) {
	p.t.Helper()
	p.handleKeys()
	require.Equal(p.t, want, p.editorState().Text)
}

func TestNoKeyHandlerMeansNoDetour(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `local h = crush.editor.on_key(function() return true end) h.remove()`)
	p.press("a")
	require.Equal(t, "a", p.prompt.Value())
}

// Keys, pastes and enter arrive in the order they were typed, each once,
// whatever plugins do with some of them and however long that takes.
func TestTypingKeepsItsOrder(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `
		crush.editor.on_key(function(key, text)
			if text:match("%d") then crush.sleep(tonumber(text) / 5000) end
			if text:match("%u") then
				crush.editor.insert("<" .. text:lower())
				crush.sleep(0)
				crush.editor.insert(">")
				return true
			end
		end)
	`, `crush.editor.on_key(function(key) return key == "~" end)`)

	random := rand.New(rand.NewPCG(1, 2))
	var input []tea.Msg
	var want []string
	line := ""
	for i := range 200 {
		switch n := random.IntN(20); {
		case n == 0:
			paste := fmt.Sprintf("[%d]", i)
			input = append(input, tea.PasteMsg{Content: paste})
			line += paste
		case n == 1 && line != "":
			input = append(input, keyPress("enter"))
			want = append(want, line)
			line = ""
		case n == 2:
			input = append(input, keyPress("~"))
		default:
			letters := []rune("abcdefxyzABCXYZ0123456789é漢")
			r := letters[random.IntN(len(letters))]
			input = append(input, keyPress(string(r)))
			if unicode.IsUpper(r) {
				line += "<" + string(unicode.ToLower(r)) + ">"
			} else {
				line += string(r)
			}
		}
	}
	p.await("typing", func() {
		for _, msg := range input {
			p.send(msg)
		}
	})
	p.hasText(line)
	p.until("sending", func() bool { return len(p.ws.sent()) == len(want) })
	require.ElementsMatch(t, want, p.ws.sent(), "commands run at the same time, so only their text counts here")
}

// Every character is typed once here, while a dialog comes and goes at any
// moment. Each has to end up in the editor or in the dialog, once and in order.
func TestNoKeyIsLostOrDoubled(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `
		math.randomseed(1)
		crush.editor.on_key(function(key, text)
			if math.random() < 0.3 then crush.sleep(math.random() / 500) end
			if math.random() < 0.3 then
				crush.editor.insert(text)
				return true
			end
		end)`)
	const first, count = '一', 150
	var inDialog []string
	toggled := time.Now()
	p.eachFrame = func() {
		if time.Since(toggled) < 5*time.Millisecond {
			return
		}
		toggled = time.Now()
		if p.dialog.HasDialogs() {
			p.dialog.CloseFrontDialog()
		} else {
			p.dialog.OpenDialog(keyDialog{&inDialog})
		}
	}
	p.await("typing", func() {
		for i := range count {
			p.send(keyPress(string(rune(first + i))))
			if i%7 == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	})
	p.eachFrame = nil
	p.handleKeys()
	inEditor := []rune(p.prompt.Value())
	require.Len(t, inEditor, count-len(inDialog))
	require.True(t, slices.IsSorted(inEditor), "%c", inEditor)
	require.True(t, slices.IsSorted(inDialog), "%s", inDialog)
	require.Len(t, slices.Compact(slices.Clone(inEditor)), len(inEditor))
	for _, key := range inDialog {
		require.NotContains(t, inEditor, []rune(key)[0])
	}
	require.NotEmpty(t, inDialog, "the dialog has to get some for this to test anything")
	require.NotEqual(t, count, len(inDialog))
}

// A key that Lua takes too long for is typed after all, once, and the plugin
// is reported. The following ones don't wait long for a plugin that is stuck.
func TestSlowKeyHandlerDoesNotHoldUpTyping(t *testing.T) {
	t.Parallel()
	for _, stuck := range []string{`crush.sleep(3600)`, `while true do end`, `while true do crush.editor.text() end`} {
		p := newEditorUI(t, `crush.editor.on_key(function(key)
			if key ~= "a" then `+stuck+` crush.editor.insert("LATE") return true end
		end)`)
		p.pluginEditor.keyWait = 20 * time.Millisecond
		p.typeText("axya")
		p.hasText("axya")
		p.shows("a: the key handler failed: it held up typing")
	}
}

// The time that the UI takes to answer a handler is not the handler's.
func TestKeyHandlerMayAskTheUIALot(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `crush.editor.on_key(function()
		for _ = 1, 10 do crush.editor.insert(".") crush.sleep(0.3) end
		return true
	end)`)
	// Less than it takes, but much more than a slow machine adds to a step.
	p.pluginEditor.keyWait = 2500 * time.Millisecond
	p.press("a")
	p.hasText("..........")
}

// The time a key has waited in line counts, so typing never falls further
// behind than one plugin may take for one key.
func TestStuckKeyHandlersDoNotAddUp(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `crush.editor.on_key(function() crush.sleep(3600) end)`)
	p.pluginEditor.keyWait = 0
	// One that has waited for as long as the plugin took for the one before.
	p.showInput(typedInput{msg: keyPress("x"), at: time.Now().Add(-keyWait)})
	require.Equal(t, keyWaitMin, p.pluginEditor.shown.wait)
}

// A handler that is out of time must not act on a key the editor got.
func TestRequestsOfAStoppedHandlerAreIgnored(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	answer := make(chan pluginAnswer, 1)
	p.update(pluginRequestMsg{ctx: ctx, request: lua.EditorSet{Text: "late"}, answer: answer})
	p.hasText("")
	require.ErrorIs(t, (<-answer).err, context.Canceled)
}

// keyDialog is a dialog that remembers the keys it got.
type keyDialog struct{ keys *[]string }

func (keyDialog) ID() string                               { return "keys" }
func (keyDialog) Draw(uv.Screen, uv.Rectangle) *tea.Cursor { return nil }
func (d keyDialog) HandleMsg(msg tea.Msg) dialog.Action {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		*d.keys = append(*d.keys, msg.String())
	case tea.PasteMsg:
		*d.keys = append(*d.keys, msg.Content)
	}
	return nil
}

func TestDialogsAndQuitDoNotGoThroughPlugins(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`seen = {} crush.editor.on_key(function(key) seen[#seen + 1] = key return true end)`)
	var keys []string
	p.dialog.OpenDialog(keyDialog{&keys})
	p.press("y", "enter")
	require.Equal(t, []string{"y", "enter"}, keys)
	p.dialog.CloseFrontDialog()
	p.press("a", "ctrl+c")
	p.handleKeys()
	require.True(t, p.dialog.ContainsDialog(dialog.QuitID))
	require.Equal(t, []any{"a"}, p.ask("seen"))
}

// A plugin that takes every key can still be turned off, with the palette.
func TestPaletteKeyDoesNotGoThroughPlugins(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`
		seen = ""
		crush.editor.on_key(function(key) seen = seen .. " " .. key return true end)`)
	opens := func(key string) {
		t.Helper()
		p.press(key)
		require.True(t, p.dialog.ContainsDialog(dialog.CommandsID))
		p.press("esc")
	}
	p.press("a")
	p.handleKeys()
	opens("ctrl+p")

	p.ask(`crush.keys.commands = "ctrl+k"`)
	p.until("moving the palette", func() bool { return slices.Equal(p.keyMap.Commands.Keys(), []string{"ctrl+k"}) })
	p.press("ctrl+p")
	p.handleKeys()
	opens("ctrl+k")
	require.Equal(t, " a ctrl+p", p.ask("seen"))
}

// Whatever a plugin does with esc, it stops the agent. Otherwise it is the
// plugin's.
func TestEscStopsTheAgentWhateverPluginsDo(t *testing.T) {
	t.Parallel()
	for name, does := range map[string]string{
		"nothing":         `return false`,
		"uses it":         `return true`,
		"opens a dialog":  `crush.ui.confirm("Leave?") return true`,
		"moves the focus": `crush.editor.blur() return true`,
		"hangs":           `while true do end`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newEditorUI(t, `crush.editor.on_key(function(key) `+does+` end)`)
			if name == "hangs" {
				p.pluginEditor.keyWait = 100 * time.Millisecond
			}
			p.press("esc")
			p.handleKeys()
			require.False(t, p.isCanceling)

			p = newEditorUI(t, `crush.editor.on_key(function(key) `+does+` end)`)
			if name == "hangs" {
				p.pluginEditor.keyWait = 100 * time.Millisecond
			}
			p.work()
			p.press("esc")
			p.handleKeys()
			require.True(t, p.isCanceling)
		})
	}
}

// What was typed before a dialog opened is not meant for it: a "y" for the
// prompt must not allow anything.
func TestKeysTypedBeforeADialogOpenedStayInTheEditor(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`
		go = false
		crush.editor.on_key(function(key)
			while not go do crush.sleep(0.001) end
			if key == "Q" then crush.editor.insert("q") return true end
		end)`)
	p.press("y", "Q", "n")
	p.update(tea.PasteMsg{Content: "+"})
	var keys []string
	p.dialog.OpenDialog(keyDialog{&keys})
	p.press("1")
	p.ask("go = true")
	p.hasText("yqn+")
	p.press("2")
	require.Equal(t, []string{"1", "2"}, keys)

	// Enter still sends the prompt.
	p.dialog.CloseFrontDialog()
	p.ask("go = false")
	p.press("enter")
	p.dialog.OpenDialog(keyDialog{&keys})
	p.ask("go = true")
	p.until("sending", func() bool { return slices.Equal([]string{"yqn+"}, p.ws.sent()) })
}

// A key that opens a dialog, or moves the focus, takes along what is typed
// after it.
func TestKeysTypedAfterOneThatMovesTheFocus(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `crush.editor.on_key(function() crush.sleep(0.005) end)`)
	p.press("a", "ctrl+c", "b")
	p.hasText("a")
	p.dialog.CloseDialog(dialog.QuitID)
	p.press("b", "tab", "c", "tab", "d")
	p.hasText("abd")
}

// A handler that has opened something waits for the user, and so its key is
// done.
func TestKeyHandlerThatTakesTheKeyboard(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `crush.editor.on_key(function(key)
		if key == "w" then crush.editor.blur() crush.sleep(3600) end
	end)`)
	p.press("a", "w", "tab", "b")
	p.hasText("ab")
	require.Equal(t, uiFocusEditor, p.focus)
}

// However long the user takes to answer a handler, it does not count as stuck.
func TestKeyHandlerMayWaitForTheUser(t *testing.T) {
	t.Parallel()
	for name, asks := range map[string]string{
		"dialog":            `crush.ui.confirm("Sure?")`,
		"program":           `crush.ui.run { view = function() return "Sure?" end }`,
		"program in editor": `crush.ui.run { where = "editor", view = function() return "Sure?" end }`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newEditorUI(t, evalPlugin+`
				answers = 0
				crush.editor.on_key(function(key)
					if key == "w" then `+asks+` answers = answers + 1 return true end
				end)`)
			// Running out of this once would be too much, see maxKeyDelay.
			p.pluginEditor.keyWait = 2 * time.Second
			for _, takes := range []time.Duration{p.pluginEditor.keyWait, 0} {
				p.press("w")
				p.shows("Sure?")
				p.wait(takes)
				p.shows("Sure?")
				p.press("esc")
				p.showsNo("Sure?")
			}
			p.press("a")
			p.hasText("a")
			// The handler goes on beside the editor once it has asked.
			p.until("counting both answers", func() bool { return p.ask("answers") == 2.0 })
		})
	}
}

// The rest of a shortcut is not for key handlers. A vim mode would take the "d"
// of "ctrl+x d" for its own.
func TestKeyHandlersLeaveShortcutsAlone(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`
		seen, ran = {}, 0
		crush.editor.on_key(function(key)
			table.insert(seen, key)
			return key == "d"
		end)
		crush.key("ctrl+x d", function() ran = ran + 1 end)`)
	p.press("ctrl+x", "d", "d", "a")
	p.hasText("a")
	p.until("running the shortcut", func() bool { return p.ask("ran") == 1.0 })
	require.Equal(t, []any{"ctrl+x", "d", "a"}, p.ask("seen"))
}

func TestEditorText(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin)
	state := func(text string, line, column int) {
		t.Helper()
		require.Equal(t, text, p.ask(`crush.editor.text()`))
		require.Equal(t, map[string]any{"line": float64(line), "column": float64(column)}, p.ask(`crush.editor.cursor()`))
	}
	state("", 1, 1)
	p.typeText("hi")
	state("hi", 1, 3)
	p.ask(`crush.editor.set("one\r\ntwo\nthree")`)
	state("one\ntwo\nthree", 3, 6)
	p.ask(`crush.editor.set_cursor(2, 2)`)
	p.ask(`crush.editor.insert("-é\n-")`)
	state("one\nt-é\n-wo\nthree", 3, 2)
	p.ask(`crush.editor.set("\255a\0\27[31mb\tc")`)
	state("a[31mb    c", 1, 12)

	for _, move := range []struct{ line, column, wantLine, wantColumn string }{
		{"1", "1", "1", "1"},
		{"0", "0", "1", "1"},
		{"-5", "math.huge", "1", "9"},
		{"99", "99", "3", "4"},
		{"math.huge", "-math.huge", "3", "1"},
		{"2", "99", "2", "1"},
	} {
		p.ask(`crush.editor.set("añ漢 b\n\nend")`)
		p.ask("crush.editor.set_cursor(" + move.line + ", " + move.column + ")")
		require.Equal(t, move.wantLine+","+move.wantColumn, p.ask(`(function() local c = crush.editor.cursor() return c.line .. "," .. c.column end)()`), move)
	}
	// One byte to the right or left is one character, even if it has more.
	step := `(function(by) local c = crush.editor.cursor() crush.editor.set_cursor(1, c.column + by) return crush.editor.cursor().column end)`
	p.ask(`crush.editor.set("añ漢b")`)
	for _, want := range []float64{7, 4, 2, 1, 1} {
		require.Equal(t, want, p.ask(step+`(-1)`))
	}
	for _, want := range []float64{2, 4, 7, 8, 8} {
		require.Equal(t, want, p.ask(step+`(1)`))
	}

	const full = "can't hold more than 100 KB or 1000 lines"
	require.Contains(t, p.ask(`select(2, pcall(crush.editor.set, ("x"):rep(200000)))`), full)
	require.Contains(t, p.ask(`select(2, pcall(crush.editor.set, ("\n"):rep(1000)))`), full)
	p.ask(`crush.editor.set(("x "):rep(50000))`)
	require.Contains(t, p.ask(`select(2, pcall(crush.editor.insert, ("x"):rep(9000)))`), full)
}

// Moving far takes another way than moving near, with the same result.
func TestCursorInALongText(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	u.updateLayoutAndSize()
	text := strings.Repeat("some words, 漢字 and a line that is long enough to wrap: "+strings.Repeat("word ", 40)+"\n", 60)
	u.setEditorText(text)
	for _, at := range [][2]int{{1, 1}, {60, 5}, {59, 260}, {61, 1}, {30, 16}, {31, 250}, {29, 1}, {2, 259}} {
		u.moveEditorCursor(at[0], at[1])
		u.updateTextarea(nil)
		state := u.editorState()
		require.Equal(t, at, [2]int{state.Line, state.Column})
		require.Equal(t, text, state.Text)
		row := u.prompt.Cursor().Y
		require.True(t, row >= 0 && row < u.prompt.Height(), "the cursor has to be in view")
	}
}

func TestEditorTextOfShellCommands(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin)
	p.typeText("!ls")
	require.Equal(t, "!ls", p.ask(`crush.editor.text()`))
	require.Equal(t, 4.0, p.ask(`crush.editor.cursor().column`))
	// What comes out can go in again.
	for text, want := range map[string][3]bool{
		"!ls": {true, false, false}, "!!ls": {true, true, false}, "!!!ls": {true, true, true}, "!!!!ls": {true, true, true}, "ls!": {},
	} {
		p.ask(fmt.Sprintf(`crush.editor.set(%q)`, text))
		p.ask(`crush.editor.set(crush.editor.text())`)
		require.Equal(t, text, p.ask(`crush.editor.text()`))
		require.Equal(t, want, [3]bool{p.bangMode, p.interactiveBang, p.privateBang}, text)
	}
	p.ask(`crush.editor.set("ls -a")`)
	p.ask(`crush.editor.set_cursor(1, 1)`)
	p.ask(`crush.editor.insert("!")`)
	require.Equal(t, "!ls -a", p.ask(`crush.editor.text()`))
	require.Equal(t, 2.0, p.ask(`crush.editor.cursor().column`))
	require.True(t, p.bangMode)
	p.ask(`crush.editor.set("")`)
	require.False(t, p.bangMode)
}

func TestEditorSubmitAndAttach(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`crush.editor.on_key(function(key) if key == "Z" then crush.editor.submit() return true end end)`)
	p.addFile("notes.txt", "notes")
	p.addFile("photo.png", "\x89PNG")

	p.typeText("oneZtwo")
	p.hasText("two")
	require.Equal(t, true, p.ask(`(function()
		assert(crush.editor.attach("notes.txt"))
		crush.editor.set("read this")
		crush.editor.submit()
		return crush.editor.text() == ""
	end)()`))
	p.until("sending both", func() bool { return len(p.ws.sent()) == 2 })
	require.ElementsMatch(t, []string{"one", "read this"}, p.ws.sent())
	require.Equal(t, []string{"attached notes.txt"}, p.ws.done())

	for path, want := range map[string]string{
		"missing.txt": p.path("missing.txt"),
		".":           "Cannot attach a directory",
		"photo.png":   "the current model does not support image attachments",
	} {
		require.Contains(t, p.ask(fmt.Sprintf(`select(2, crush.editor.attach(%q))`, path)), want)
	}
	// Enter in a dialog is not what submit does.
	var keys []string
	p.dialog.OpenDialog(keyDialog{&keys})
	p.ask(`(function() crush.editor.set("three") crush.editor.submit() end)()`)
	p.until("sending the third", func() bool { return len(p.ws.sent()) == 3 })
	require.Empty(t, keys)
}

func TestEditorFocus(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin)
	focus := func(want uiFocusState, typing bool) {
		t.Helper()
		require.Equal(t, want, p.focus)
		require.Equal(t, typing, p.prompt.Focused())
	}
	for range 2 {
		p.ask(`crush.editor.blur()`)
		focus(uiFocusMain, false)
	}
	p.ask(`crush.editor.set("typed from afar")`)
	for range 2 {
		p.ask(`crush.editor.focus()`)
		focus(uiFocusEditor, true)
	}
	p.focus = uiFocusTerminal
	p.prompt.Blur()
	p.ask(`crush.editor.blur()`)
	focus(uiFocusTerminal, false)
	p.ask(`crush.editor.focus()`)
	focus(uiFocusEditor, true)
	p.setState(uiLanding, uiFocusEditor)
	p.ask(`crush.editor.blur()`)
	focus(uiFocusEditor, true)
	p.hasText("typed from afar")
}

// editorRows are the rows of the editor on screen.
func (p *pluginUI) editorRows(frame string) []string {
	area := p.textareaArea()
	rows := strings.Split(frame, "\n")[area.Min.Y:area.Max.Y]
	for i, row := range rows {
		rows[i] = strings.TrimRight(ansi.Cut(row, 0, area.Max.X), " ")
	}
	return rows
}

func TestEditorPrompt(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin)
	p.typeText("hello")
	shows := func(code string, want ...string) {
		t.Helper()
		p.ask(code)
		p.until(fmt.Sprintf("%s showing %q", code, want), func() bool { return slices.Equal(want, p.editorRows(p.shown)) })
	}
	own := p.editorRows(p.screen())
	require.Len(t, own, 3)
	require.Contains(t, own[0], "> hello")

	shows(`crush.editor.prompt("N")`, "   N hello", " :::", " :::")
	shows(`crush.editor.prompt("NORMAL")`, " NORMAL hello", "    :::", "    :::")
	shows(`crush.editor.prompt(crush.ui.text(" N ", { bg = "primary" }))`, "  N  hello", " :::", " :::")
	shows(`crush.editor.prompt({ "a", "|" })`, "   a hello", "   |", "   |")
	shows(`crush.editor.prompt({ crush.ui.text("one"), "" })`, " one hello", "", "")
	shows(`(function() word = "first" crush.editor.prompt(function() return word end) end)()`, " first hello", "   :::", "   :::")
	shows(`(function() word = "2nd" end)()`, " 2nd hello", " :::", " :::")
	shows(`(function() word = nil end)()`, own...)
	shows(`crush.editor.prompt(("long"):rep(99))`, " "+strings.Repeat("long", 5)+"lon… hello", strings.Repeat(" ", 22)+":::", strings.Repeat(" ", 22)+":::")

	// The marker of a shell command says what enter does, so it stays.
	shows(`(function() crush.editor.prompt("N") crush.editor.set("!ls") end)()`, " N !  ls", "  :::", "  :::")
	shows(`crush.editor.set("hello")`, "   N hello", " :::", " :::")
	shows(`crush.editor.prompt(nil)`, own...)

	require.Equal(t, 4, p.prompt.state.promptWidth, "the text gets its room back")
	p.ask(`crush.editor.prompt("NORMAL")`)
	p.plugins.SetEnabled(t.Context(), "a", false)
	p.until("the prompt going away with its plugin", func() bool { return slices.Equal(own, p.editorRows(p.shown)) })
}

func TestEditorCursorStyle(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin)
	for style, want := range map[string]tea.CursorShape{
		`"bar"`: tea.CursorBar, `"underline"`: tea.CursorUnderline, `"block"`: tea.CursorBlock, `nil`: tea.CursorBlock,
	} {
		p.ask(`crush.editor.cursor_style(` + style + `)`)
		require.Equal(t, want, p.View().Cursor.Shape, style)
	}
}

func TestEditorHighlight(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin)
	p.ask(`crush.editor.set("a todo, 漢 rainbow and todos")`)
	plain := p.editorRows(p.screen())
	row := func() string {
		row, _, _ := strings.Cut(p.highlightEditor(p.prompt.View()), "\n")
		return row
	}
	before := row()
	p.ask(`(function()
		look = crush.editor.highlight("todo", { fg = "#010203", bold = true })
		crush.editor.highlight("rainbow", { fg = { "#0a0000", "#000a00" } })
	end)()`)
	after := row()
	require.Equal(t, plain, p.editorRows(p.screen()), "the text stays the same")
	require.Equal(t, ansi.StringWidth(before), ansi.StringWidth(after))
	require.Equal(t, 2, strings.Count(after, "38;2;1;2;3"))
	require.Equal(t, 4, strings.Count(after, "38;2;10;0;0"), "every second of seven letters")
	require.Equal(t, 3, strings.Count(after, "38;2;0;10;0"))

	p.ask(`look.set({ fg = "#040506" })`)
	require.Equal(t, 2, strings.Count(row(), "38;2;4;5;6"))
	p.prompt.SelectAll()
	require.Equal(t, p.prompt.View(), p.highlightEditor(p.prompt.View()), "a selection is not drawn over")
	p.prompt.ClearSelection()
	p.ask(`look.remove()`)
	require.NotContains(t, row(), "38;2;4;5;6")
}

// offers waits until the completions popup shows these lines, the closest to
// the cursor first. Without any it is closed or empty.
func (p *pluginUI) offers(want ...string) {
	p.t.Helper()
	p.until(fmt.Sprintf("offering %q", want), func() bool {
		var lines []string
		if _, ok := p.completionsRect(); ok {
			for _, line := range strings.Split(ansi.Strip(p.completions.Render()), "\n") {
				lines = append([]string{strings.TrimSpace(line)}, lines...)
			}
		}
		return p.pluginEditor.shown == nil && slices.Equal(want, lines)
	})
}

func TestPluginCompletions(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`
		go = false
		crush.editor.complete("#", function(query)
			asked = query
			while not go do crush.sleep(0.001) end
			return {
				{ label = "12", detail = "Fix the parser" },
				{ label = "13", detail = "Docs", insert = "issue 13", attach = "13.md" },
			}
		end)
		crush.editor.complete("gh:", function(query) return { "one", "two" } end)
	`, `
		crush.editor.complete("#", function(query) return { query .. "!" } end)
		crush.editor.complete("@", { filter = false, items = function(query) return { "reviewer" } end })
	`)
	p.addFile("13.md", "13")

	p.typeText("fix #")
	p.offers("!", "Loading…")
	p.typeText("1")
	p.offers("1!", "Loading…")
	p.ask("go = true")
	p.offers("1!", "13  Docs", "12  Fix the parser")
	p.typeText("p")
	p.offers("1p!", "12  Fix the parser")
	p.press("backspace")
	p.offers("1!", "13  Docs", "12  Fix the parser")
	p.press("up", "enter")
	p.hasText("fix issue 13 ")
	p.offers()
	p.until("attaching the file", func() bool { return len(p.attachments.List()) == 1 })

	// The start of a word only, and more than one character.
	p.typeText("a#gh:")
	p.offers()
	p.typeText(" gh:")
	p.offers("one", "two")
	p.typeText("w")
	p.offers("two")
	p.press("enter")
	p.hasText("fix issue 13 a#gh: gh:two ")

	// Esc and leaving the word close the popup, and typing on in the word
	// does not bring it back.
	for _, leave := range []string{"esc", " "} {
		p.ask(`crush.editor.set("")`)
		p.typeText("gh:")
		p.offers("one", "two")
		p.press(leave)
		p.offers()
	}
	// Also while the plugin has not answered yet.
	p.ask(`crush.editor.set("")`)
	p.ask("go = false")
	p.typeText("#")
	p.press("esc", "o")
	p.ask("go = true")
	p.hasText("#o")
	p.settle()
	p.offers()

	// In place of the trigger, before what follows it.
	p.ask(`(function() crush.editor.set("see  now") crush.editor.set_cursor(1, 5) end)()`)
	p.typeText("gh:o")
	p.offers("one", "two")
	p.press("enter", "x")
	p.hasText("see gh:one xnow")

	// Crush's own files are there too.
	p.ask(`crush.editor.set("")`)
	p.typeText("@")
	p.offers("main.go", "numbers.go", "reviewer")
	p.typeText("numb")
	p.offers("numbers.go", "reviewer")
	p.press("up", "enter")
	p.hasText("@reviewer ")
}

func TestCompletionThatDoesNotFit(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `crush.editor.complete("#", function() return {
		{ label = "long", insert = ("x"):rep(200000) },
		{ label = "photo", insert = "", attach = "photo.png" },
	} end)`)
	p.typeText("#l")
	p.offers("long")
	p.press("enter")
	p.shows("the editor can't hold more than 100 KB")
	p.hasText("#l")
	p.press("backspace", "backspace")
	p.typeText("#p")
	p.offers("photo")
	p.press("enter")
	p.shows("the current model does not support image attachments")
	p.hasText("")
}

// The popup goes away with its text, and enter doesn't wait for a plugin.
func TestCompletionsDoNotHoldUpEnter(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`
		crush.editor.complete("#", function(query)
			if query == "" then return { "one" } end
			crush.sleep(3600)
		end)`)
	p.typeText("#")
	p.offers("one")
	p.typeText("zz")
	p.offers("Loading…")
	p.press("enter")
	p.offers()
	p.hasText("")
	p.until("sending", func() bool { return slices.Equal([]string{"#zz"}, p.ws.sent()) })

	p.typeText("#")
	p.ask(`crush.editor.set("changed")`)
	p.offers()
}

// Outside of insert mode, what is typed are commands of the editor.
func TestNoCompletionsInNormalMode(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, `crush.editor.complete("#", function() return { "one", "two" } end)`)
	p.prompt.SetMode("helix")
	p.typeText("i")
	p.typeText("see #")
	p.offers("one", "two")
	p.typeText("x")
	p.press("esc")
	p.press("esc")
	p.typeText("bd")
	p.hasText("see #")
	require.False(t, p.completionsOpen)
}

// What the popup uses is not for plugins, all else is.
func TestKeysOfThePopupDoNotGoThroughPlugins(t *testing.T) {
	t.Parallel()
	p := newEditorUI(t, evalPlugin+`
		seen = {}
		crush.editor.on_key(function(key) seen[#seen + 1] = key end)
		crush.editor.complete("#", function() return { "one", "two" } end)`)
	p.press("esc")
	p.typeText("#")
	p.offers("one", "two")
	p.press("up")
	p.typeText("t")
	p.offers("two")
	p.press("esc", "esc", "backspace")
	p.typeText("w")
	p.hasText("#w")
	require.Equal(t, []any{"esc", "#", "t", "esc", "backspace", "w"}, p.ask("seen"))
}
