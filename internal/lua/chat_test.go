package lua_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// drawn waits until the plugin has answered for d and returns the text of what
// it drew, or "nothing".
func drawn(t *testing.T, d *lua.Drawing) string {
	t.Helper()
	text := ""
	require.EventuallyWithT(t, func(c *collect) {
		node, ok := d.Answer(20)
		require.True(c, ok)
		text = "nothing"
		if node != nil {
			text = node.Text
		}
	}, 30*time.Second, time.Millisecond)
	return text
}

func draws(t *testing.T, d *lua.Drawing, want string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *collect) {
		node, ok := d.Answer(20)
		require.True(c, ok)
		if want == "nothing" {
			require.Nil(c, node)
		} else if assert.NotNil(c, node) {
			require.Equal(c, want, node.Text)
		}
	}, 30*time.Second, time.Millisecond)
}

// draw returns a drawing of s.
func draw(d *lua.Drawer, s lua.Subject) *lua.Drawing {
	drawing := d.Draw()
	drawing.Set(s)
	return drawing
}

func TestDrawersOfATool(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.ui.draw("*", function() return "any" end)
		crush.ui.draw("mcp_*_get", function() return "get" end)
		local gone = crush.ui.draw("bash", function() return "gone" end)
		crush.ui.draw("bash", function() return "bash" end, { header = false })
		gone.remove()
	`)
	texts := func(tool string) (texts []string) {
		for _, d := range m.ToolDrawers(tool) {
			texts = append(texts, drawn(t, draw(d, lua.ChatCall{Name: tool})))
		}
		return texts
	}
	require.Equal(t, []string{"bash", "any"}, texts("bash"), "the newest is asked first")
	require.Equal(t, []string{"get", "any"}, texts("mcp_linear_get"))
	require.Equal(t, []string{"any"}, texts("edit"))

	bash := m.ToolDrawers("bash")
	require.True(t, bash[0].Draw().Bare)
	require.False(t, bash[1].Draw().Bare)
	require.Equal(t, bash, m.ToolDrawers("bash"), "drawers stay the same until one is removed")

	require.True(t, m.DrawsChat())
	m.Close()
	require.False(t, m.DrawsChat())
	require.Empty(t, m.ToolDrawers("bash"))
}

func TestNoPluginsDrawNothing(t *testing.T) {
	t.Parallel()
	var none *lua.Manager
	require.Empty(t, none.ToolDrawers("bash"))
	require.Empty(t, none.CardDrawers("a/b"))
	require.Empty(t, none.Rewriters("user"))
	require.Nil(t, none.ToolExpansion())
	require.False(t, none.DrawsChat())
}

func TestDrawingATool(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.ui.draw("bash", function(call, w)
			local data = call.data and (call.data.code or call.data[1]) or "none"
			return table.concat({
				call.id, call.name, call.session, call.status, call.input.command or "?", call.output,
				tostring(data), tostring(call.expanded), call.seconds, w,
			}, "|")
		end)
	`)
	call := lua.ChatCall{ID: "1", Name: "bash", Session: "s", Status: lua.CallPending}
	d := draw(m.ToolDrawers("bash")[0], call)
	draws(t, d, "1|bash|s|pending|?||none|false|0|20")

	for _, step := range []struct {
		change func()
		want   string
	}{
		{func() { call.Input = `{"comm` }, "1|bash|s|pending|?||none|false|0|20"},
		{func() { call.Input = `{"command":"go te` }, "1|bash|s|pending|go te||none|false|0|20"},
		{func() { call.Input = `{"command":"go test"}`; call.Status = lua.CallRunning }, "1|bash|s|running|go test||none|false|0|20"},
		{func() { call.Output = "ok\xff" }, "1|bash|s|running|go test|ok\xff|none|false|0|20"},
		{func() { call.Metadata = `{"code":3,"hook":{}}`; call.Elapsed = 1500 * time.Millisecond }, "1|bash|s|running|go test|ok\xff|3|false|1.5|20"},
		{func() { call.Metadata = `{"data":["mine"],"hook":{}}` }, "1|bash|s|running|go test|ok\xff|mine|false|1.5|20"},
		{func() { call.Metadata = `{"hook":{}}` }, "1|bash|s|running|go test|ok\xff|none|false|1.5|20"},
		{func() { call.Metadata = `[1]`; call.Input = `[1]` }, "1|bash|s|running|?|ok\xff|none|false|1.5|20"},
		{func() { call.Expanded = true }, "1|bash|s|running|?|ok\xff|none|true|1.5|20"},
	} {
		step.change()
		d.Set(call)
		draws(t, d, step.want)
	}
}

// A frame never waits for Lua, which may be busy with something else.
func TestDrawingDoesNotWait(t *testing.T) {
	t.Parallel()
	done := filepath.Join(t.TempDir(), "done")
	m, ui := load(t, `
		crush.on("be.busy", function()
			crush.notify("busy")
			local file
			repeat file = io.open([[`+done+`]]) until file
			file:close()
		end)
		crush.ui.draw("bash", function() return "drawn" end)
		crush.ui.rewrite("user", function(text) return "rewritten" end)
	`)
	m.Post("be.busy", "", nil)
	ui.WaitMessages(t, "busy")
	d := draw(m.ToolDrawers("bash")[0], lua.ChatCall{})
	node, ok := d.Answer(20)
	require.Nil(t, node)
	require.False(t, ok)
	rewriter := draw(m.Rewriters("user")[0], lua.ChatText{Text: "hi", Version: 1})
	_, version := rewriter.Rewritten()
	require.Zero(t, version)
	write(t, done, "")
	draws(t, d, "drawn")
	require.Eventually(t, func() bool {
		_, version := rewriter.Rewritten()
		return version == 1
	}, waitFor, tick)
}

// Whatever goes wrong in a drawing, there is nothing left of it, so that Crush
// draws the call itself.
func TestFailedDrawingShowsNothing(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.ui.draw("bash", function(call)
			if call.output == "fail" then error("oops") end
			if call.output == "wait" then crush.sleep(1) end
			if call.output == "wrong" then return { io.stdin } end
			if call.output == "leave" then return nil end
			return call.output
		end)
	`)
	d := draw(m.ToolDrawers("bash")[0], lua.ChatCall{Output: "fine"})
	draws(t, d, "fine")
	for _, output := range []string{"fail", "wait", "wrong", "leave"} {
		d.Set(lua.ChatCall{Output: output})
		draws(t, d, "nothing")
		d.Set(lua.ChatCall{Output: "fine"})
		draws(t, d, "fine")
	}
	require.Eventually(t, func() bool { return len(ui.Messages()) == 3 }, waitFor, tick)
	messages := ui.Messages()
	require.Equal(t, `test: the drawing of "bash" calls failed: test.lua:3: oops`, messages[0])
	require.Contains(t, messages[1], "a view can't do")
	require.Contains(t, messages[2], "not userdata")
}

// Only drawings on show follow the plugin's state.
func TestHiddenDrawingCostsNothing(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local drawings = 0
		crush.ui.draw("bash", function() drawings = drawings + 1 return "x" .. drawings end)
		crush.on("tick.tock", function() end)
	`)
	d := draw(m.ToolDrawers("bash")[0], lua.ChatCall{})
	draws(t, d, "x1")
	tick := func() { m.Emit(t.Context(), "tick.tock", "", lua.Event{}) }
	tick()
	time.Sleep(20 * time.Millisecond)
	draws(t, d, "x1")

	d.Show()
	draws(t, d, "x2")
	tick()
	draws(t, d, "x3")

	d.Hide()
	tick()
	time.Sleep(20 * time.Millisecond)
	draws(t, d, "x3")
}

func TestRewriters(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.ui.rewrite("assistant", function(text, message)
			if text == "fail" then error("oops") end
			if text == "wrong" then return {} end
			if text == "same" then return nil end
			if text == "none" then return "" end
			return text .. message.role .. message.id .. message.session .. tostring(message.done)
		end)
		crush.ui.rewrite("assistant", function(text) return 12 end)
		crush.ui.rewrite("user", function(text) return "you: " .. text end)
	`)
	require.Empty(t, m.Rewriters("thinking"))
	require.Len(t, m.Rewriters("user"), 1)
	rewriters := m.Rewriters("assistant")
	require.Len(t, rewriters, 2)

	text := lua.ChatText{Text: "hi ", Version: 1, Role: "assistant", ID: "m", Session: "s", Done: true}
	first := draw(rewriters[0], text)
	for i, step := range []struct{ text, want string }{
		{"hi ", "hi assistantmstrue"},
		{"same", "same"},
		{"none", ""},
		{"fail", "fail"},
		{"wrong", "wrong"},
	} {
		text.Text, text.Version = step.text, i+1
		first.Set(text)
		require.EventuallyWithT(t, func(c *collect) {
			rewritten, version := first.Rewritten()
			require.Equal(c, i+1, version)
			require.Equal(c, step.want, rewritten)
		}, 30*time.Second, time.Millisecond)
	}
	second := draw(rewriters[1], text)
	require.EventuallyWithT(t, func(c *collect) {
		rewritten, _ := second.Rewritten()
		require.Equal(c, "12", rewritten)
	}, 30*time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return len(ui.Messages()) == 2 }, waitFor, tick)
	messages := ui.Messages()
	require.Equal(t, "test: the rewriting of assistant text failed: test.lua:3: oops", messages[0])
	require.Contains(t, messages[1], "it must return the text to show, not a table")
}

func TestToolExpansion(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.ui.expand_tools(true)
		crush.on("expand.tools", function(ev) crush.ui.expand_tools(ev.expand) end)
	`)
	first := m.ToolExpansion()
	require.True(t, *first)
	require.Same(t, first, m.ToolExpansion())
	m.Emit(t.Context(), "expand.tools", "", lua.Event{"expand": true})
	again := m.ToolExpansion()
	require.True(t, *again)
	require.NotSame(t, first, again, "each call counts, also with the same value")
	m.Emit(t.Context(), "expand.tools", "", lua.Event{"expand": false})
	require.False(t, *m.ToolExpansion())
	m.Close()
	require.Nil(t, m.ToolExpansion())
}

func TestCards(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		switch request := request.(type) {
		case lua.AddCard:
			if request.Session == "gone" {
				return "", errors.New("there is no session \"gone\"")
			}
			return "card-1", nil
		case lua.RemoveCard:
			return nil, errors.New("this plugin has no card with that id")
		}
		return nil, nil
	}}
	m := luatest.Load(t, `
		crush.chat.card("deploy", function(data, w, card)
			return data.name .. w .. card.id .. card.session .. tostring(card.expanded)
		end)
		crush.on("card.add", function(ev)
			ev.id, ev.err = crush.chat.add("deploy", { name = "web", steps = { 1 } }, { tell = "deployed" })
		end)
		crush.on("card.gone", function(ev) ev.id, ev.err = crush.chat.add("deploy", nil, { session = "gone" }) end)
		crush.on("card.update", function(ev) ev.ok = crush.chat.update("card-1", { name = "api" }) end)
		crush.on("card.remove", function(ev) ev.ok, ev.err = crush.chat.remove("card-1") end)
	`, fake)

	ev := m.Emit(t.Context(), "card.add", "", lua.Event{})
	require.Equal(t, lua.Event{"err": "no session is open to add the card to"}, ev)
	m.SetSession("s")
	require.Equal(t, lua.Event{"id": "card-1"}, m.Emit(t.Context(), "card.add", "", lua.Event{}))
	require.Equal(t, lua.Event{"err": `there is no session "gone"`}, m.Emit(t.Context(), "card.gone", "", lua.Event{}))
	require.Equal(t, lua.Event{"ok": true}, m.Emit(t.Context(), "card.update", "", lua.Event{}))
	require.Equal(t, lua.Event{"err": "this plugin has no card with that id"}, m.Emit(t.Context(), "card.remove", "", lua.Event{}))

	requests := fake.Requests()
	require.Len(t, requests, 4)
	require.Equal(t, lua.AddCard{Session: "s", Kind: "test/deploy", Data: json.RawMessage(`{"name":"web","steps":[1]}`), Tell: "deployed"}, requests[0])
	require.Equal(t, lua.AddCard{Session: "gone", Kind: "test/deploy", Data: json.RawMessage(`null`)}, requests[1])
	require.Equal(t, lua.UpdateCard{Plugin: "test", ID: "card-1", Data: json.RawMessage(`{"name":"api"}`)}, requests[2])
	require.Equal(t, lua.RemoveCard{Plugin: "test", ID: "card-1"}, requests[3])

	require.Empty(t, m.CardDrawers("other/deploy"), "kinds belong to a plugin")
	d := draw(m.CardDrawers("test/deploy")[0], lua.ChatCard{ID: "1", Session: "s", Data: `{"name":"web"}`, Expanded: true})
	draws(t, d, "web201strue")
}

func TestChatMisuse(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.ui.draw("[", print)`:                                            `"[" is not a valid pattern`,
		`crush.ui.draw("bash")`:                                                `function expected`,
		`crush.ui.draw("bash", print, "no")`:                                   `table expected`,
		`crush.ui.draw("bash", print, { head = false })`:                       `unknown field "head"; the fields are header`,
		`crush.ui.draw("bash", print, { header = 1 })`:                         `header must be true or false, not a number`,
		`crush.ui.rewrite("asistant", print)`:                                  `there is no "asistant" text (did you mean "assistant"?); the roles are user, assistant and thinking`,
		`crush.ui.expand_tools("yes")`:                                         `boolean expected`,
		`crush.chat.card("", print)`:                                           `a card needs a kind`,
		`crush.chat.add("deploy", {})`:                                         `say how "deploy" cards look with crush.chat.card first`,
		`crush.chat.card("deploy", print) crush.chat.add("deplo", {})`:         `there is no "deplo" card (did you mean "deploy"?); the kinds are deploy`,
		`crush.chat.card("deploy", print) crush.chat.add("deploy", print)`:     `can't use a function as a value`,
		`crush.chat.card("deploy", print) crush.chat.add("deploy", 0/0)`:       `NaN`,
		`crush.chat.card("deploy", print) crush.chat.add("deploy", 1, {id=1})`: `unknown field "id"; the fields are session and tell`,
		`crush.chat.card("deploy", print) crush.chat.update("1", 1)`:           `Crush is still starting`,
		`local t = {} t.t = t crush.chat.update("1", t)`:                       `nests too deeply or contains itself`,
		`crush.chat.remove()`:                                                  `string expected`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, &luatest.Fake{})
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}
}
