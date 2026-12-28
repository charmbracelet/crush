package model

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

// newProgramUI returns a UI with a plugin in which show(name, fields) opens a
// program that shows its name and what it got, and says what it returned.
func newProgramUI(t *testing.T, source string) *pluginUI {
	t.Helper()
	return newPluginUI(t, `
		function show(name, fields)
			local program = { keys = name .. ":", width = 90, height = 3 }
			function program:update(msg)
				if msg.type == "key" then self.keys = self.keys .. " " .. msg.key end
				if msg.type == "paste" then self.keys = self.keys .. " paste " .. msg.text end
				if msg.type == "focus" then self.keys = self.keys .. (msg.focused and " focus" or " blur") end
				if msg.type == "mouse" then self.keys = self.keys .. " " .. (msg.button or "") .. " " .. msg.action end
				if msg.key == "q" then self:quit(name) end
			end
			function program:view() return self.keys end
			for k, v in pairs(fields or {}) do program[k] = v end
			crush.spawn(function() crush.notify("returned " .. tostring(crush.ui.run(program))) end)
		end
		crush.on("show.program", function(ev) show(ev.name, ev.fields) end)
		`+source)
}

// open opens a program with the plugin's show function.
func (p *pluginUI) open(name string, fields map[string]any) {
	p.t.Helper()
	p.emit("show.program", lua.Event{"name": name, "fields": fields})
	p.shows(name + ":")
}

func TestPluginProgramIsModal(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	p.open("game", nil)
	p.press("x", "ctrl+p", "tab")
	p.shows("game: x ctrl+p tab")
	p.update(tea.PasteMsg{Content: "text"})
	p.click(60, 22, tea.MouseRight)
	p.shows("paste text right press right release")
	require.Equal(t, uiFocusEditor, p.focus)
	require.Empty(t, p.textarea.Value())

	// The second press of a double click that opened the program is not for it.
	click := tea.MouseClickMsg{X: 60, Y: 22, Button: tea.MouseLeft}
	p.lastActivation = activatedBy(click)
	p.update(click)
	p.update(tea.MouseClickMsg{X: 61, Y: 22, Button: tea.MouseLeft})
	p.shows("right release left press")
	require.NotContains(t, p.screen(), "left press left press")

	p.press("q")
	p.shows("returned game")
	require.False(t, p.dialog.HasDialogs())
	require.Empty(t, p.programs.open)
	p.press("y")
	require.Equal(t, "y", p.textarea.Value())
}

func TestUserLeavesAPluginProgram(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]string{"escape": "esc", "ctrl+c": "ctrl+c"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProgramUI(t, "")
			p.open("game", nil)
			p.press(leave)
			p.shows("returned nil")
			require.False(t, p.dialog.HasDialogs(), "the key was for the program, not for Crush")
		})
	}
}

// Code that hangs holds up its plugin, but not the user.
func TestCtrlCClosesAProgramThatHangs(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, `
		crush.on("hang.up", function()
			show("stuck", { escape = true, update = function(self, msg) if msg.key then while true do end end end })
		end)`)
	p.emit("hang.up", nil)
	p.shows("stuck:")
	p.press("x", "y", "esc")
	require.Contains(t, p.screen(), "stuck:")
	p.press("ctrl+c")
	p.showsNo("stuck:")
	p.shows("returned nil")
}

// A plugin that opens its program again as soon as it is closed must not keep
// the user from quitting.
func TestCtrlCTwiceLeavesAProgramThatReopens(t *testing.T) {
	t.Parallel()
	for _, where := range []string{"overlay", "full", "editor"} {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			p := newProgramUI(t, `
				crush.on("loop.on", function(ev)
					crush.spawn(function()
						while true do crush.ui.run { where = ev.where, view = function() return "again" end } end
					end)
				end)`)
			p.emit("loop.on", lua.Event{"where": where})
			p.shows("again")
			reopens := func(key string) {
				t.Helper()
				before := p.programWithKeyboard()
				require.NotNil(t, before)
				p.press(key)
				p.until("opening it again", func() bool { now := p.programWithKeyboard(); return now != nil && now != before })
				require.False(t, p.dialog.ContainsDialog(dialog.QuitID))
			}
			reopens("esc")
			reopens("ctrl+c")
			p.programs.interruptedAt = time.Now().Add(-interruptPause)
			reopens("ctrl+c")
			p.press("ctrl+c")
			require.IsType(t, &dialog.Quit{}, p.dialog.DialogLast())

			// It stays in front of what opens now, and has the keyboard.
			p.emit("show.program", lua.Event{"name": "late"})
			p.until("opening another one", func() bool { return len(p.programs.open) == 2 })
			require.IsType(t, &dialog.Quit{}, p.dialog.DialogLast())
			p.press("ctrl+c")
			require.True(t, p.quitting)
		})
	}
}

func TestPluginProgramEndsWithItsPlugin(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	p.open("overlay", nil)
	p.open("inline", map[string]any{"where": "editor"})
	p.plugins.Close()
	p.until("closing the programs", func() bool { return len(p.programs.open) == 0 })
	require.False(t, p.dialog.HasDialogs())
	require.Nil(t, p.activeInline)
	require.True(t, p.textarea.Focused())
}

// Parts of the UI close whatever dialog is in front.
func TestPluginProgramEndsWithItsDialog(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	p.open("game", nil)
	p.dialog.CloseFrontDialog()
	p.update(nil)
	p.shows("returned nil")
	require.Empty(t, p.programs.open)
}

func TestPromptsStayInFrontOfPluginPrograms(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	p.open("first", nil)
	p.openPermissionsDialog(permission.PermissionRequest{ID: "a", ToolName: "bash"})
	p.update(nil)
	require.IsType(t, &dialog.Permissions{}, p.dialog.DialogLast())

	// Not even a program that opens after the prompt gets its keys.
	p.emit("show.program", lua.Event{"name": "second"})
	p.until("opening the second program", func() bool { return len(p.programs.open) == 2 })
	require.IsType(t, &dialog.Permissions{}, p.dialog.DialogLast())
	p.press("z")

	p.dialog.CloseDialog(dialog.PermissionsID)
	p.press("q")
	p.shows("returned second")
	p.shows("first: blur focus")
	require.NotContains(t, p.screen(), "z")
}

// A program that opens by itself must not take keys that were meant for the
// editor.
func TestPluginProgramOpensWhileTheUserTypes(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	now := time.Now() // Unlike p.now, it stands still when the program shows.
	p.dialog.SetClock(func() time.Time { return now })
	p.press("h")
	p.programs.typedAt = p.programs.typedAt.Add(time.Hour) // However long it takes to open.
	p.open("popup", nil)
	p.press("i")
	now = now.Add(time.Second)
	p.press("j")
	p.shows("popup: j")
	p.press("esc")
	p.showsNo("popup")

	p.press("h", "f2")
	p.open("asked for", nil)
	p.press("i")
	p.shows("asked for: i")
}

func TestPluginProgramInTheEditor(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	p.press("d")
	p.open("inline", map[string]any{"where": "editor", "help": []any{[]any{"q", "quit it"}}})
	require.Equal(t, 4, p.layout.editor.Dy())
	require.Contains(t, p.screen(), "quit it")
	p.press("x")
	p.update(tea.PasteMsg{Content: "text"})
	p.shows("inline: x paste text")

	// Crush's own shortcuts still work.
	p.press("ctrl+g")
	require.True(t, p.status.ShowingAll())
	p.press("ctrl+g", "tab")
	require.Equal(t, uiFocusMain, p.focus)
	p.press("u")
	p.shows("paste text blur")

	// The mouse is the program's only where that is.
	p.click(5, 5, tea.MouseLeft)
	p.update(tea.MouseClickMsg{X: 5, Y: p.layout.editor.Min.Y, Button: tea.MouseLeft})
	require.Equal(t, uiFocusEditor, p.focus)
	p.shows("blur left press focus")

	p.press("ctrl+c")
	p.shows("returned nil")
	require.False(t, p.dialog.HasDialogs())
	require.Equal(t, "d", p.textarea.Value(), "the draft is still there")
	require.True(t, p.textarea.Focused())
}

// What does not fit is not drawn, but what is selected shows wherever it is.
func TestPluginProgramWithALongList(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, `
		local items = {}
		for i = 1, 10000 do items[i] = "item number " .. i end
		crush.on("list.show", function(ev)
			crush.spawn(function()
				local program = { where = ev.where, selected = 5000 }
				function program:update(msg) if msg.key == "down" then self.selected = self.selected + 1 end end
				function program:view() return crush.ui.list(items, { selected = self.selected }) end
				crush.ui.run(program)
			end)
		end)`)
	for where, rows := range map[string]int{"overlay": p.height, "editor": p.height / 2} {
		p.emit("list.show", lua.Event{"where": where})
		p.shows("item number 5000")
		p.press("down")
		screen := p.shows("item number 5001")
		require.InDelta(t, rows, strings.Count(screen, "item number"), 5, "as tall as it can be")
		p.press("esc")
		p.showsNo("item number")
	}
}

// Whatever else needs the editor's place gets it, and the program returns
// afterwards.
func TestPluginProgramsShareTheEditor(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	p.open("first", map[string]any{"where": "editor"})
	p.open("second", map[string]any{"where": "editor"})
	require.NotContains(t, p.screen(), "first:")

	p.openBatchFormDialog(question.Request{ID: "b", Questions: []question.Question{{ID: "q", Type: question.TypeYesNo, Text: "Shall we?"}}})
	p.update(nil)
	require.Contains(t, p.screen(), "Shall we?")
	p.emit("show.program", lua.Event{"name": "third", "fields": map[string]any{"where": "editor"}})
	p.until("opening the third program", func() bool { return len(p.programs.open) == 3 })
	require.Contains(t, p.screen(), "Shall we?")

	p.handleQuestionNotification(question.Notification{BatchID: "b"})
	p.update(nil)
	p.shows("third:")
	p.press("q")
	p.shows("second: blur focus")
	p.press("q")
	p.shows("first: blur focus")
	p.press("q")
	p.showsNo("first:")
	require.Nil(t, p.activeInline)
	require.True(t, p.textarea.Focused())
}

// Programs that nobody can see do not tick.
func TestHiddenPluginProgramsDoNotTick(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, `
		ticks = 0
		crush.on("tick.on", function()
			show("inline", { where = "editor", tick = 0.01, update = function(_, msg) if msg.type == "tick" then ticks = ticks + 1 end end })
		end)
		crush.on("tick.count", function(ev) ev.ticks = ticks end)`)
	count := func() float64 { return p.emit("tick.count", nil)["ticks"].(float64) }
	p.emit("tick.on", nil)
	p.shows("inline:")
	p.until("ticking", func() bool { return count() > 3 })

	p.open("above", map[string]any{"where": "full"})
	p.wait(50 * time.Millisecond) // One may have been on its way.
	before := count()
	p.wait(50 * time.Millisecond)
	require.Equal(t, before, count())
	p.press("esc")
	p.until("ticking after it was covered", func() bool { return count() > before })
}

func TestPluginProgramFocusAndReleases(t *testing.T) {
	t.Parallel()
	p := newProgramUI(t, "")
	p.open("plain", nil)
	require.False(t, p.View().KeyboardEnhancements.ReportEventTypes)
	p.update(tea.BlurMsg{})
	p.update(tea.FocusMsg{})
	p.update(tea.KeyReleaseMsg{Code: 'x', Text: "x"})
	p.shows("plain: blur focus ")
	require.NotContains(t, p.screen(), "focus x")

	p.open("game", map[string]any{"releases": true})
	require.True(t, p.View().KeyboardEnhancements.ReportEventTypes)
	p.update(tea.KeyReleaseMsg{Code: 'x', Text: "x"})
	p.shows("game: x")
	p.openPermissionsDialog(permission.PermissionRequest{ID: "a", ToolName: "bash"})
	require.False(t, p.View().KeyboardEnhancements.ReportEventTypes)
}
