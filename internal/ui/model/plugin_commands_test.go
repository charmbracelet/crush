package model

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func (w *pluginWorkspace) SetConfigField(_ config.Scope, key string, value any) error {
	w.logf("set %s to %#v", key, value)
	return nil
}

// says waits until the status bar shows text.
func (p *pluginUI) says(text string) {
	p.t.Helper()
	p.until(fmt.Sprintf("saying %q", text), func() bool { return p.status.msg.Msg == text })
}

func TestEveryActionHasABinding(t *testing.T) {
	t.Parallel()
	km := DefaultKeyMap()
	actions := km.actions()
	require.ElementsMatch(t, slices.Collect(maps.Keys(lua.KeyActions)), slices.Collect(maps.Keys(actions)))
	seen := make(map[any]string)
	for name, b := range actions {
		require.Empty(t, seen[b], "%s has the binding of another action", name)
		seen[b] = name
		require.True(t, b.Enabled(), name)
		if name == "cancel" || name == "quit" {
			continue
		}
		// Plugins can write down every key as crush.keys() shows it.
		var keys []string
		for _, k := range b.Keys() {
			if k != " " { // Not what Bubble Tea calls it, so it never matches.
				keys = append(keys, `"`+k+`"`)
			}
		}
		m := luatest.LoadFiles(t, map[string]string{"a.lua": "crush.keys." + name + " = { " + strings.Join(keys, ", ") + " }"}, lua.Options{}, nil)
		require.NoError(t, m.Plugins()[0].Err)
		require.Len(t, m.Bindings()[name], len(keys))
	}
}

func TestPluginKeys(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		local mine = true
		crush.key("f5", function() crush.notify("five") end)
		crush.key("ctrl+p", { when = function() return mine end, run = function() crush.notify("mine") end })
		crush.key("f6", function() mine = not mine end)
		crush.key("tab", function() crush.notify("tab") end)
	`)
	p.press("f5")
	p.says("five")
	p.press("tab")
	p.says("tab")
	require.Equal(t, uiFocusEditor, p.focus)
	p.focus = uiFocusMain
	p.press("f5")
	p.says("five")

	// A plugin's key wins over Crush's, for as long as it applies.
	p.until("taking ctrl+p", func() bool { return !p.keyMap.Commands.Enabled() })
	require.Empty(t, p.commandsHelp().Help().Key)
	p.press("ctrl+p")
	p.says("mine")
	require.False(t, p.dialog.HasDialogs())
	p.press("f6")
	p.until("giving ctrl+p back", func() bool { return p.keyMap.Commands.Enabled() })
	p.press("ctrl+p")
	require.True(t, p.dialog.ContainsDialog(dialog.CommandsID))

	// Dialogs get their keys, and so does the popup for files.
	p.press("tab", "f5")
	p.settle()
	require.Equal(t, "mine", p.status.msg.Msg)
	p.press("esc")
	p.completionsOpen = true
	p.press("f5")
	p.completionsOpen = false
	p.settle()
	require.Equal(t, "mine", p.status.msg.Msg)

	p.press("ctrl+c")
	require.True(t, p.dialog.ContainsDialog(dialog.QuitID))
}

func TestPluginKeySequence(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.key("ctrl+x d", { description = "Deploy", run = function() crush.notify("deployed") end })
		crush.command("restart", { key = "ctrl+x r", run = function() crush.notify("restarted") end })
		crush.key("ctrl+x n", function() end)
	`)
	p.press("ctrl+x")
	require.Equal(t, "ctrl+x … d Deploy • r • n", p.status.msg.Msg)
	p.typeText("n")
	require.Empty(t, p.status.msg.Msg, "there is nothing left to press")
	p.press("ctrl+x")
	p.typeText("d")
	p.says("deployed")
	p.press("ctrl+x")
	p.typeText("r")
	p.says("restarted")
	p.press("ctrl+x")
	p.typeText("q")
	p.says("ctrl+x q does nothing")
	require.Empty(t, p.textarea.Value())
	p.typeText("d")
	require.Equal(t, "d", p.textarea.Value(), "it is over after a key that does not belong to it")

	// After a while it is taken for forgotten.
	p.press("ctrl+x")
	p.pluginCommands.sequenceAt = time.Now().Add(-time.Minute)
	p.typeText("d")
	require.Equal(t, "dd", p.textarea.Value())
}

// Keys that always work and pastes do not get to handlePluginKey, but what
// the user types after them is still not the rest of a shortcut.
func TestAnyInputEndsASequence(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `crush.key("ctrl+x d", function() crush.notify("deployed") end)`)
	p.press("ctrl+x", "ctrl+c")
	require.True(t, p.dialog.ContainsDialog(dialog.QuitID))
	p.press("esc")
	require.False(t, p.dialog.HasDialogs())
	p.typeText("d")
	p.press("ctrl+x")
	p.update(tea.PasteMsg{Content: "pasted"})
	p.typeText("d")
	p.settle()
	require.Equal(t, "dpastedd", p.textarea.Value())
	require.Empty(t, p.status.msg.Msg)
}

func TestPluginKeysInTheHelp(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.key("f5", { description = "Deploy the branch to production", run = print })
		crush.command("standup", { key = "f6", run = print })
		crush.key("f7", print)
	`)
	p.press("ctrl+g")
	screen := p.screen()
	require.Contains(t, screen, "f5 Deploy the branch to pr…")
	require.Contains(t, screen, "f6 standup")
	require.Contains(t, screen, "f7 test")
	p.width, p.height = 80, 24
	for _, focus := range []uiFocusState{uiFocusMain, uiFocusEditor} {
		p.focus = focus
		p.updateLayoutAndSize()
		require.Contains(t, p.screen(), "f6 standup", "at 80 by 24 too")
	}
	p.state, p.session = uiLanding, nil
	p.updateLayoutAndSize()
	require.Contains(t, p.screen(), "f6 standup")
}

func TestRebinding(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.keys.commands = "ctrl+k"
		crush.keys.help = false
		crush.keys.send, crush.keys.newline = "ctrl+x", "enter"
		crush.keys.scroll_up = "f5"
		crush.keys.copy_message = "c"
		crush.keys.quit = "f7"
		crush.key("f6", function() crush.keys.commands = nil end)
	`)
	p.width = 240
	p.update(tea.KeyboardEnhancementsMsg{Flags: 1})
	km := &p.keyMap
	require.Equal(t, "ctrl+m", km.Models.Help().Key, "what the terminal supports still counts")
	require.Equal(t, "enter", km.Editor.Newline.Help().Key)
	require.Equal(t, "/ or ctrl+k", p.commandsHelp().Help().Key)
	require.Equal(t, "f5/↓", km.Chat.UpDown.Help().Key)
	require.Equal(t, []string{"f7", "ctrl+c"}, km.Quit.Keys())
	help := p.screen()
	require.Contains(t, help, "/ or ctrl+k commands")
	require.NotContains(t, help, "ctrl+g")
	require.Contains(t, help, "f7 quit")

	// The new key works everywhere, even where another action had it.
	for _, focus := range []uiFocusState{uiFocusEditor, uiFocusMain} {
		p.focus = focus
		p.press("ctrl+p")
		require.False(t, p.dialog.HasDialogs())
		p.press("ctrl+k")
		require.True(t, p.dialog.ContainsDialog(dialog.CommandsID))
		require.NotContains(t, p.screen(), "ctrl+g", "the palette shows the keys as well")
		require.Regexp(t, `Quit +f7`, func() string { p.typeText("quit"); return p.screen() }())
		p.press("esc")
	}
	p.focus = uiFocusEditor
	p.typeText("a")
	p.press("enter")
	p.typeText("b")
	require.Equal(t, "a\nb", p.textarea.Value())
	require.Empty(t, p.ws.sent())
	p.press("ctrl+x")
	p.until("sending", func() bool { return slices.Equal(p.ws.sent(), []string{"a\nb"}) })

	p.press("f7")
	require.True(t, p.dialog.ContainsDialog(dialog.QuitID))
	p.press("esc")

	// It goes away with the plugin, or when the plugin takes it back.
	p.press("f6")
	p.until("ctrl+p coming back", func() bool { return slices.Equal(p.keyMap.Commands.Keys(), []string{"ctrl+p"}) })
	p.plugins.SetEnabled(t.Context(), "test", false)
	p.until("all of it going away", func() bool { return p.keyMap.Help.Enabled() })
	want := DefaultKeyMap()
	want.Models.SetHelp("ctrl+m", "models")
	want.Editor.Newline.SetHelp("shift+enter", "newline")
	require.Equal(t, want, p.keyMap)
}

func TestKeyMapWithPlugins(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		bindings  map[string][]string
		shortcuts []string
		allKeys   bool // the terminal says that it reports every key
		check     func(t *testing.T, km KeyMap)
	}{
		"a bound key is taken from others in the same place": {
			bindings: map[string][]string{"commands": {"ctrl+k"}, "newline": {"ctrl+j"}},
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, []string{"up", "k"}, km.Chat.Up.Keys())
				require.Equal(t, "↑", km.Chat.Up.Help().Key)
				require.Equal(t, []string{"down", "ctrl+j", "j"}, km.Chat.Down.Keys(), "newline is only in the editor")
				require.Equal(t, "↑↓", km.Chat.UpDown.Help().Key)
			},
		},
		"an action without keys has no help": {
			bindings: map[string][]string{"toggle_sidebar": nil, "scroll_up": nil, "scroll_down": nil},
			check: func(t *testing.T, km KeyMap) {
				require.False(t, km.Chat.ToggleSidebar.Enabled())
				require.Empty(t, km.Chat.ToggleSidebar.Help().Key)
				require.False(t, km.Chat.UpDown.Enabled())
			},
		},
		"enter keeps sending": {
			bindings: map[string][]string{"newline": {"enter"}},
			allKeys:  true,
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, []string{"enter"}, km.Editor.SendMessage.Keys())
				require.Equal(t, DefaultKeyMap().Editor.Newline.Keys(), km.Editor.Newline.Keys())
			},
		},
		"enter keeps sending where the other key does not arrive": {
			bindings: map[string][]string{"send": {"ctrl+enter"}, "newline": {"enter", "alt+j"}},
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, []string{"enter", "ctrl+enter"}, km.Editor.SendMessage.Keys())
				require.Equal(t, "enter", km.Editor.SendMessage.Help().Key)
				require.Equal(t, []string{"alt+j"}, km.Editor.Newline.Keys())
			},
		},
		"enter starts a line where the other key arrives": {
			bindings: map[string][]string{"send": {"ctrl+enter"}, "newline": {"enter"}},
			allKeys:  true,
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, []string{"ctrl+enter"}, km.Editor.SendMessage.Keys())
				require.Equal(t, []string{"enter"}, km.Editor.Newline.Keys())
			},
		},
		"enter starts a line if any terminal can send": {
			bindings: map[string][]string{"send": {"ctrl+enter", "ctrl+s"}, "newline": {"enter"}},
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, []string{"ctrl+enter", "ctrl+s"}, km.Editor.SendMessage.Keys())
				require.Equal(t, []string{"enter"}, km.Editor.Newline.Keys())
			},
		},
		"prompts can be sent even if a shortcut takes the key for that": {
			bindings:  map[string][]string{"send": {"ctrl+x"}},
			shortcuts: []string{"ctrl+x"},
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, []string{"enter"}, km.Editor.SendMessage.Keys())
			},
		},
		"arrows are shown as such": {
			bindings: map[string][]string{"previous_message": {"ctrl+up"}, "next_tasks": {"alt+right"}, "previous_attachment": {"h"}},
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, "ctrl+↑", km.Chat.UpOneItem.Help().Key)
				require.Equal(t, "ctrl+↑/shift+↓", km.Chat.UpDownOneItem.Help().Key)
				require.Equal(t, "←/alt+→", km.Chat.PillLeft.Help().Key)
				require.Equal(t, "h/→", km.Editor.AttachmentLeft.Help().Key)
			},
		},
		"the help shows a key that is left": {
			shortcuts: []string{"ctrl+l", "ctrl+x d", "ctrl+t", "down"},
			check: func(t *testing.T, km KeyMap) {
				require.Equal(t, "ctrl+m", km.Models.Help().Key)
				require.Equal(t, "ctrl+space", km.Chat.TogglePills.Help().Key)
				require.Equal(t, "ctrl+j", km.Chat.Down.Help().Key)
				require.Equal(t, "↑/ctrl+j", km.Chat.UpDown.Help().Key)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var shortcuts []lua.Shortcut
			for _, k := range tt.shortcuts {
				shortcuts = append(shortcuts, lua.Shortcut{Key: k})
			}
			km := DefaultKeyMap()
			km.applyPlugins(tt.bindings, shortcuts, tt.allKeys)
			tt.check(t, km)
		})
	}
}

func TestPlainKeys(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"enter", "alt+enter", "tab", "f5", "f12", "ctrl+s", "ctrl+j", "ctrl+alt+x", "alt+x", "ctrl+space", "pgdown"} {
		require.True(t, plainKey.MatchString(k), k)
	}
	// These arrive as another key or not at all.
	for _, k := range []string{"ctrl+enter", "shift+enter", "ctrl+shift+s", "ctrl+m", "ctrl+i", "ctrl+1", "ctrl+tab", "super+s", "f33", "menu"} {
		require.False(t, plainKey.MatchString(k), k)
	}
}

// A chat app's enter only starts a line if there is another way to send. The
// terminal can say so at any time.
func TestSendInAPlainTerminal(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `crush.keys.send, crush.keys.newline = "ctrl+enter", "enter"`)
	p.typeText("one")
	p.press("enter")
	p.until("sending", func() bool { return slices.Equal(p.ws.sent(), []string{"one"}) })
	require.Equal(t, "ctrl+j", p.keyMap.Editor.Newline.Help().Key)

	p.update(tea.KeyboardEnhancementsMsg{Flags: 1})
	p.typeText("two")
	p.press("enter")
	p.typeText("lines")
	require.Equal(t, "two\nlines", p.textarea.Value())
	p.update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
	p.until("sending", func() bool { return slices.Equal(p.ws.sent(), []string{"one", "two\nlines"}) })
}

// Hints that are not part of the help show the keys as well.
func TestHintsFollowTheKeys(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.keys.toggle_details = "f6"
		crush.keys.toggle_tasks = "f7"
		crush.keys.commands = "ctrl+k"
		crush.key("f5", function() crush.keys.toggle_details, crush.keys.toggle_tasks, crush.keys.commands = false, false, false end)
	`)
	p.session.Todos = []session.Todo{{Content: "a", Status: session.TodoStatusPending}}
	p.width = 100
	p.updateLayoutAndSize()
	require.Contains(t, p.screen(), "f6 open", "in the header")
	require.Regexp(t, `To-Do 0/1 +│ +f7 open`, p.screen())
	p.ws.cfg.Options.InitializeAs = "AGENTS.md"
	require.Contains(t, ansi.Strip(p.initializeView()), "initialize anytime via ctrl+k.")

	p.press("f5")
	p.until("the hints going away", func() bool { return !strings.Contains(p.shown, " open") && !p.keyMap.Commands.Enabled() })
	require.Contains(t, ansi.Strip(p.initializeView()), "initialize anytime via /.")
	require.Contains(t, p.screen(), " / commands ")
}

// Chat items look for their default keys themselves.
func TestRebindingChatItems(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `crush.keys.copy_message = "ctrl+k" crush.keys.scroll_left = false`)
	require.Equal(t, "c", p.chatItemKey(keyPress("ctrl+k")).String())
	require.Empty(t, p.chatItemKey(tea.KeyPressMsg{Code: 'c', Text: "c"}).Text)
	require.Empty(t, p.chatItemKey(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModShift}).Mod)
	require.Equal(t, "shift+right", p.chatItemKey(tea.KeyPressMsg{Code: 'l', ShiftedCode: 'L', Mod: tea.ModShift, Text: "L"}).String())
	require.Equal(t, "x", p.chatItemKey(tea.KeyPressMsg{Code: 'x', Text: "x"}).String())
}

func TestPluginCommandsInThePalette(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		local extra
		crush.command("deploy", { description = "Ship it", run = function(args) crush.notify("deployed " .. args.text) end })
		crush.command("more", function() extra = crush.command("depart", function() end) end)
	`)
	// "/" opens the palette in an empty editor, and what follows is a
	// command with its arguments all the same.
	p.typeText("/deploy to staging")
	p.shows("Ship it")
	p.press("enter")
	p.says("deployed to staging")
	require.False(t, p.dialog.HasDialogs())

	p.typeText("/dep")
	require.NotContains(t, p.screen(), "depart")
	p.plugins.RunCommand("more", "", nil)
	p.shows("depart")
	require.Contains(t, p.screen(), "> dep", "what was typed stays")
}

func TestTypedPluginCommand(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.command("deploy", {
			args = { { name = "env", required = true, choices = { "staging", "production" } }, { name = "note" } },
			run = function(args) crush.notify(args.env .. ":" .. tostring(args.note) .. ":" .. args.text) end,
		})
		crush.command("hidden", { when = function() return false end, run = print })
	`)
	send := func(text string) {
		p.textarea.SetValue(text)
		p.press("enter")
	}
	send("/deploy staging in  time ")
	p.says("staging:in  time:staging in  time")
	require.Empty(t, p.textarea.Value())
	send("/deploy\nproduction")
	p.says("production:nil:production")

	// Asks for what is missing or wrong.
	send("/deploy stag")
	require.True(t, p.dialog.ContainsDialog(dialog.ArgumentsID))
	p.press("enter", "enter")
	p.says("staging:nil:staging")
	require.False(t, p.dialog.HasDialogs())
	send("/deploy")
	require.Contains(t, p.screen(), "production")
	p.press("esc")

	send("/hidden")
	p.says("/hidden is not available right now")
	require.Empty(t, p.ws.sent())

	// Anything else that starts with a slash is a prompt.
	for i, text := range []string{"/deployment", "/ deploy", "/usr/bin/env is missing", "//deploy"} {
		send(text)
		p.until("sending "+text, func() bool { return len(p.ws.sent()) == i+1 })
		require.Equal(t, text, p.ws.sent()[i])
	}
}

func TestPluginCommandAsksForArguments(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.command("branch", {
			key = "f5",
			args = { { name = "name", choices = function(typed) return { typed .. "-one", typed .. "-two" } end } },
			run = function(args) crush.notify("on " .. tostring(args.name)) end,
		})
	`)
	p.press("f5")
	p.shows("-one")
	p.typeText("fix")
	p.shows("fix-two")
	p.press("down", "down", "enter")
	p.says("on fix-two")
	p.press("f5")
	p.shows("-one")
	p.press("enter")
	p.says("on nil")
}

func TestPluginsDialogTurnsPluginsOff(t *testing.T) {
	t.Parallel()
	p := newPluginsUI(t, luatest.LoadFiles(t, map[string]string{
		"good.lua":   `crush.command("hello", print) crush.key("f5", print)`,
		"broken.lua": `crush.key("x", print)`,
	}, lua.Options{}, &luatest.Fake{}))
	p.typeText("/plugins")
	require.Regexp(t, `Plugins +1 failed`, p.screen())
	p.press("enter")
	require.Contains(t, p.screen(), "did not load")
	require.Contains(t, p.screen(), `"x" could no longer be typed`)
	p.press("down")
	require.Regexp(t, `good +1 command, 1 key`, p.screen())
	require.Equal(t, []string{"f5"}, []string{p.pluginCommands.shortcuts[0].Key})

	p.press("enter")
	p.shows("enter turn on")
	require.Regexp(t, `good +off`, p.screen())
	require.Equal(t, []string{"set plugins.good.disabled to true"}, p.ws.done())
	p.until("losing its keys", func() bool { return len(p.pluginCommands.commands)+len(p.pluginCommands.shortcuts) == 0 })
	p.showsNo("Loading…") // Until then, the dialog takes no keys.
	p.press("enter")
	p.shows("enter turn off")
	require.Equal(t, "set plugins.good.disabled to false", p.ws.done()[1])
	p.until("getting its command back", func() bool { return len(p.pluginCommands.commands) == 1 })
	p.showsNo("Loading…")
	p.typeText("r")
	require.Contains(t, p.screen(), "Loading…")
	p.showsNo("Loading…")
}

// A reload must not take commands and keys away for a moment, or what the
// user types goes elsewhere.
func TestKeysAndCommandsStayDuringAReload(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.sleep(0.05)
		crush.command("hello", function(args) crush.notify("hello " .. args.text) end)
		crush.key("f5", function() crush.notify("five") end)
		crush.keys.commands = "ctrl+k"`)
	p.press("f5")
	p.says("five")
	reload := func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			p.plugins.Reload(t.Context())
		}()
		require.Eventually(t, p.plugins.Reloading, 30*time.Second, time.Millisecond)
		p.syncPluginCommands()
		p.update(pluginRedrawMsg{})
		require.Equal(t, []string{"ctrl+k"}, p.keyMap.Commands.Keys())
		t.Cleanup(func() { <-done })
	}
	reload()
	p.textarea.SetValue("/hello you")
	p.press("enter")
	p.says("hello you")
	require.Empty(t, p.ws.sent())
	reload()
	p.press("f5")
	p.says("five")
}

func TestPluginWindowTitle(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.key("f5", function() crush.ui.title("Building…") end)
		crush.key("f6", function() crush.ui.title(nil) end)`)
	require.Equal(t, "crush /tmp/crush-test", p.View().WindowTitle)
	p.press("f5")
	p.until("the title", func() bool { return p.frame.WindowTitle == "Building…" })
	p.press("f6")
	p.until("the old title", func() bool { return p.frame.WindowTitle == "crush /tmp/crush-test" })
}

func TestPluginQuits(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `crush.key("f5", crush.quit)`)
	p.press("f5")
	for !p.quitting {
		p.update(<-p.msgs)
	}
	for msg := range p.msgs {
		if _, ok := msg.(tea.QuitMsg); ok {
			break
		}
	}
}

func TestWithoutPlugins(t *testing.T) {
	t.Parallel()
	p := newPluginsUI(t, nil)
	p.typeText("/plugins")
	require.Contains(t, p.screen(), "No matches.", "a client of a server has no list of plugins")
	p.press("esc")
	require.Nil(t, p.openDialog(dialog.PluginsID))
	require.False(t, p.dialog.HasDialogs())
	p.textarea.SetValue("/hello")
	p.press("enter")
	p.until("sending", func() bool { return len(p.ws.sent()) == 1 })
	require.Equal(t, "crush /tmp/crush-test", p.View().WindowTitle)
	require.Equal(t, DefaultKeyMap(), p.keyMap)
}

// Both show up while Crush starts.
func TestErrorStaysWhenAnUpdateIsAvailable(t *testing.T) {
	t.Parallel()
	p := newPluginsUI(t, nil)
	p.status.Show(util.InfoMsg{Type: util.InfoTypeError, Msg: "did not load"})
	p.status.Show(util.InfoMsg{Type: util.InfoTypeUpdate, Msg: "update"})
	require.Equal(t, "did not load", p.status.msg.Msg)
	p.status.ClearInfoMsg(p.status.msgSeq)
	p.status.Show(util.InfoMsg{Type: util.InfoTypeUpdate, Msg: "update"})
	require.Equal(t, "update", p.status.msg.Msg)
}
