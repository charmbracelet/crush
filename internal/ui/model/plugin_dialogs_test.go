package model

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

func (w *pluginWorkspace) PermissionGrant(r permission.PermissionRequest) bool {
	w.logf("allowed %s", r.ID)
	return true
}

// recordNotifications returns where the desktop notifications go.
func (p *pluginUI) recordNotifications() *recordingNotifier {
	notifier := &recordingNotifier{}
	p.notifyBackend, p.caps.ReportFocusEvents = notifier, true
	return notifier
}

func (p *pluginUI) closed() {
	p.t.Helper()
	p.until("the dialogs closing", func() bool { return !p.dialog.HasDialogs() })
}

func TestPluginAsksTheUser(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev)
			ev.sure = crush.ui.confirm("Really?")
			ev.name = crush.ui.input("Name?", { validate = function(text) if text == "" then return "Nobody has no name." end end })
			local city, index = crush.ui.choose("Where?", { "Rome", { label = "Oslo", id = 7 } })
			ev.city, ev.index = city, index
			ev.gone = crush.ui.write("Notes?") == nil
			ev.form = crush.ui.form("More", { { name = "a" }, { name = "b", kind = "confirm" } })
		end)`)
	notifier := p.recordNotifications()
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Really?")
	p.typeText("y")
	p.shows("Name?")
	p.press("enter")
	p.shows("Nobody has no name.")
	p.typeText("Ann")
	p.press("enter")
	p.shows("Where?")
	p.press("down", "enter")
	p.shows("Notes?")
	p.press("esc")
	p.shows("More")
	p.typeText("x")
	p.press("enter", "enter")
	require.Equal(t, lua.Event{
		"sure": true, "name": "Ann", "city": map[string]any{"label": "Oslo", "id": 7.0}, "index": 2.0, "gone": true,
		"form": map[string]any{"a": "x", "b": true},
	}, p.result(done))
	p.closed()
	require.Empty(t, notifier.sent, "the user is looking")
}

func TestPluginQuestionTimesOut(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev) ev.sure, ev.why = crush.ui.confirm("Go on?", { timeout = 0.05 }) end)`)
	require.Equal(t, lua.Event{"sure": true, "why": "timeout"}, p.result(p.fire(t.Context(), "test.ask", nil)))
	p.closed()
}

// The questions of a plugin follow each other without a pause, so that nobody
// has to wait before they can type the next answer.
func TestPluginDialogsFollowEachOther(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev) ev.answer = crush.ui.input("First?") .. "/" .. crush.ui.input("Second?") end)`)
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("First?")
	p.typeText("one")
	p.press("enter")
	p.until("the second question", func() bool { return strings.Contains(p.shown, "Second?") })
	p.typeText("two")
	p.press("enter")
	require.Equal(t, "one/two", p.result(done)["answer"])
}

func TestPluginsTakeTurnsToAsk(t *testing.T) {
	t.Parallel()
	source := func(name string) string {
		return `crush.on("ask.` + name + `", function(ev) ev.answer = crush.ui.input("I am ` + name + `") end)`
	}
	p := newPluginsUI(t, luatest.LoadFiles(t, map[string]string{"ann.lua": source("ann"), "bob.lua": source("bob"), "cid.lua": source("cid")}, lua.Options{}, &luatest.Fake{}))
	ann := p.fire(t.Context(), "ask.ann", nil)
	p.shows("I am ann")
	p.typeText("hel")
	bob := p.fire(t.Context(), "ask.bob", nil)
	p.until("bob asking", func() bool { return len(p.pluginQueue) == 1 })
	impatient, giveUp := context.WithCancel(t.Context())
	cid := p.fire(impatient, "ask.cid", nil)
	p.until("cid asking", func() bool { return len(p.pluginQueue) == 2 })

	// What the user is typing goes where they see it go.
	p.typeText("lo")
	require.Contains(t, p.screen(), "> hello")
	require.NotContains(t, p.screen(), "I am bob")
	giveUp()
	require.Nil(t, p.result(cid)["answer"])
	p.press("enter")
	require.Equal(t, "hello", p.result(ann)["answer"])

	// The next one is a surprise, so there is a moment to notice it.
	p.until("bob's turn", func() bool { return strings.Contains(p.shown, "I am bob") })
	p.press("enter")
	p.shows("I am bob")
	p.typeText("bye")
	p.press("enter")
	require.Equal(t, "bye", p.result(bob)["answer"])
	p.closed()
	p.until("forgetting cid", func() bool { return len(p.pluginQueue) == 0 })
}

// Whatever is asked while the plugin looks at an answer may be about that
// answer, so it can't wait for it.
func TestValidatorAsksTheUser(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev)
			ev.name = crush.ui.input("Branch?", { validate = function(text)
				if not crush.ui.confirm(text .. " exists. Overwrite it?") then return "Pick another." end
			end })
		end)`)
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Branch?")
	p.typeText("main")
	p.press("enter")
	p.shows("main exists. Overwrite it?")
	p.typeText("n")
	p.shows("Pick another.")
	require.Contains(t, p.screen(), "> main")
	p.typeText("2")
	p.press("enter")
	p.shows("main2 exists. Overwrite it?")
	p.typeText("y")
	require.Equal(t, "main2", p.result(done)["name"])
	p.closed()
}

func TestPluginAsksDuringAPermissionPrompt(t *testing.T) {
	t.Setenv("CRUSH_PERMISSIONS_PIPED", "")
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev) ev.answer = crush.ui.confirm("Deploy?", { default = false }) end)`)
	p.update(permissionEvent("before"))
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Deploy?")
	require.Equal(t, tea.ProgramStatusKindPermission, p.programStatus().Kind)
	p.update(permissionEvent("after"))
	p.shows("Permission Required")

	// The same key means something else in the dialog beneath, which must
	// not get it from someone who presses it twice.
	p.press("enter", "enter")
	p.until("allowing it", func() bool { return slices.Equal(p.ws.done(), []string{"allowed after"}) })
	p.shows("Deploy?")
	p.typeText("y")
	require.Equal(t, true, p.result(done)["answer"])
	p.closed()
}

// Someone who presses enter twice on the question of a plugin has not looked at
// the permission prompt beneath it.
func TestDoubleEnterDoesNotAllowWhatIsBeneath(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev) ev.answer = crush.ui.confirm("Time for a break?") end)`)
	p.update(permissionEvent("call"))
	p.shows("Permission Required")
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Time for a break?")
	p.press("enter")
	p.now = p.now.Add(50 * time.Millisecond)
	p.press("enter")
	require.Equal(t, true, p.result(done)["answer"])
	p.settle()
	require.Empty(t, p.ws.done())

	p.shows("Permission Required")
	p.press("enter")
	p.until("allowing it", func() bool { return slices.Equal(p.ws.done(), []string{"allowed call"}) })
}

// The dialog of a plugin that no longer waits for it closes by itself.
func TestPluginDialogClosesWithItsTurn(t *testing.T) {
	t.Parallel()
	p := newPluginsUI(t, luatest.LoadFiles(t, map[string]string{
		"a.lua": `crush.on("ask.a", function(ev) crush.ui.input("I am a") ev.went_on = true end)`,
		"b.lua": `crush.on("ask.b", function(ev) ev.answer = crush.ui.confirm("I am b") end)`,
	}, lua.Options{}, &luatest.Fake{}))
	turn, cancel := context.WithCancel(t.Context())
	a := p.fire(turn, "ask.a", nil)
	p.shows("I am a")
	b := p.fire(t.Context(), "ask.b", nil)
	p.until("b asking", func() bool { return len(p.pluginQueue) == 1 })
	cancel()
	require.Nil(t, p.result(a)["went_on"])
	p.shows("I am b")
	p.typeText("y")
	require.Equal(t, true, p.result(b)["answer"])
	p.closed()
}

// What a plugin asks by itself goes when the plugin is reloaded. A question
// that someone waits for, such as whether a tool may run, stays until it has an
// answer.
func TestPluginDialogsOnReload(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.command("spin", function() crush.ui.spin("Working on it", function() crush.sleep(60) end) end)
		crush.command("ask", function() crush.ui.confirm("Still there?") end)
		crush.on("test.ask", function(ev) ev.answer = crush.ui.confirm("Allow it?") end)`)
	reload := func() {
		p.await("loading the plugins again", func() { p.plugins.Reload(context.Background()) })
	}
	p.plugins.RunCommand("spin", "", nil)
	p.shows("Working on it")
	p.plugins.RunCommand("ask", "", nil)
	p.shows("Still there?")
	reload()
	p.closed()

	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Allow it?")
	reload()
	p.typeText("y")
	require.Equal(t, true, p.result(done)["answer"])
	p.closed()
}

// Something else in Crush may close the front dialog.
func TestPluginHearsOfAnyClosedDialog(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev) ev.closed = crush.ui.confirm("Really?") == nil end)`)
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Really?")
	p.dialog.CloseFrontDialog()
	require.Equal(t, true, p.result(done)["closed"])
}

// slowPromptWorkspace has an MCP server that answers once loaded is closed.
type slowPromptWorkspace struct {
	*pluginWorkspace
	loaded chan struct{}
}

func (w slowPromptWorkspace) GetMCPPrompt(string, string, map[string]string) (string, error) {
	<-w.loaded
	return "", nil
}

// A dialog of Crush that closes once its work is done leaves a question alone
// that came up in front of it meanwhile.
func TestPluginAsksWhileAPromptLoads(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev) ev.answer = crush.ui.confirm("Really?") end)`)
	loaded := make(chan struct{})
	p.com.Workspace = slowPromptWorkspace{p.ws, loaded}
	p.dialog.OpenDialog(dialog.NewArguments(p.com, "Review", "", []commands.Argument{{ID: "pr", Title: "PR"}}, dialog.ActionRunMCPPrompt{}))
	p.press("enter")
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Really?")
	close(loaded)
	p.until("the prompt loading", func() bool { return !p.dialog.ContainsDialog(dialog.ArgumentsID) })
	p.typeText("y")
	require.Equal(t, true, p.result(done)["answer"])
	p.closed()
}

func TestPluginSpinner(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.quick", function(ev) ev.result = crush.ui.spin("Quick", function() crush.sleep(0.01) return "done" end) end)
		crush.on("test.slow", function(ev)
			ev.result = crush.ui.spin("Slow", function() crush.sleep(1.5) return "done" end)
		end)
		crush.on("test.stuck", function(ev)
			local _, message = crush.ui.spin("Stuck", function() crush.sleep(60) end)
			ev.result = message
		end)
		crush.on("test.asking", function(ev)
			ev.result = crush.ui.spin("Asking", function()
				local sure = crush.ui.confirm("Sure?")
				crush.sleep(1.5)
				return sure
			end)
		end)`)
	require.Equal(t, "done", p.result(p.fire(t.Context(), "test.quick", nil))["result"])
	p.settle()
	require.False(t, p.dialog.HasDialogs())

	done := p.fire(t.Context(), "test.slow", nil)
	p.shows("Slow")
	require.Equal(t, tea.ProgramStateIdle, p.programStatus().State)
	require.Equal(t, "done", p.result(done)["result"])
	p.closed()

	done = p.fire(t.Context(), "test.stuck", nil)
	p.shows("Stuck")
	p.press("esc")
	require.Equal(t, "canceled", p.result(done)["result"])
	p.closed()

	// A question of the function is in front of the spinner, whichever
	// comes first.
	done = p.fire(t.Context(), "test.asking", nil)
	p.shows("Sure?")
	p.wait(500 * time.Millisecond)
	p.typeText("y")
	p.shows("Asking")
	require.Equal(t, true, p.result(done)["result"])
	p.closed()
}

func TestPluginQuestionWhileUnfocused(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function() crush.ui.choose("Which one?", { "a", "b" }) end)
		crush.on("test.untitled", function() crush.ui.confirm("") end)
		crush.on("test.show", function() crush.ui.pager("The report", "All is well.") end)`)
	notifier := p.recordNotifications()
	p.notifyWindowFocused = false
	require.Equal(t, tea.ProgramStateIdle, p.programStatus().State)
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Which one?")
	require.Equal(t, &tea.ProgramStatus{
		State: tea.ProgramStateBlocked, App: "crush",
		Kind: tea.ProgramStatusKindQuestion, Message: "Which one?",
	}, p.programStatus())
	require.Len(t, notifier.sent, 1)
	require.Equal(t, "Crush is waiting...", notifier.sent[0].Title)
	require.Equal(t, "Which one?", notifier.sent[0].Message)
	p.press("esc")
	p.result(done)
	require.Equal(t, tea.ProgramStateIdle, p.programStatus().State)

	done = p.fire(t.Context(), "test.untitled", nil)
	p.shows("Yes")
	require.Equal(t, "A plugin needs your input", p.programStatus().Message)
	require.Equal(t, "A plugin needs your input", notifier.sent[1].Message)
	p.press("esc")
	p.result(done)

	// There is nothing to answer, but something to see.
	done = p.fire(t.Context(), "test.show", nil)
	p.shows("All is well.")
	require.Equal(t, tea.ProgramStateIdle, p.programStatus().State)
	require.Equal(t, "The report", notifier.sent[2].Message)
	p.press("esc")
	p.result(done)
	p.closed()
}

func TestPluginTextFromTheEditor(t *testing.T) {
	t.Parallel()
	p := newPluginUI(t, `
		crush.on("test.ask", function(ev) ev.text = crush.ui.write("Notes?") end)`)
	done := p.fire(t.Context(), "test.ask", nil)
	p.shows("Notes?")
	p.typeText("draft")
	p.update(dialog.PluginDialogMsg{ID: p.dialog.DialogLast().ID(), Msg: dialog.PluginTextMsg("one\ntwo")})
	require.Contains(t, p.screen(), "┃ two")
	require.Empty(t, p.textarea.Value(), "the prompt must stay as it is")
	p.press("enter")
	require.Equal(t, "one\ntwo", p.result(done)["text"])
}
