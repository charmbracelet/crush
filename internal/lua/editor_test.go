package lua_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// requests returns what a plugin asked for besides showing messages.
func requests(fake *luatest.Fake) []any {
	var all []any
	for _, r := range fake.Requests() {
		if _, ok := r.(lua.Notify); !ok {
			all = append(all, r)
		}
	}
	return all
}

func TestEditorRequests(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		switch request.(type) {
		case lua.EditorRead:
			return lua.EditorState{Text: "one\ntwo", Line: 2, Column: 3}, nil
		case lua.EditorAttach:
			return nil, errors.New("no such file")
		case lua.EditorSubmit:
			return nil, errors.New("it broke")
		}
		return nil, nil
	}}
	m := luatest.LoadFiles(t, map[string]string{"test.lua": `
		crush.on("go.now", function(ev)
			local editor = crush.editor
			ev.text, ev.cursor = editor.text(), editor.cursor()
			editor.set("a")
			editor.insert(12)
			editor.set_cursor(1, 2)
			editor.set_cursor(-math.huge, math.huge)
			editor.set_cursor(0/0, 1e300)
			editor.focus()
			editor.blur()
			ev.attached = { editor.attach("a.txt") }
			ev.missing = select(2, editor.attach("~/b/../c.txt"))
			ev.failed = { pcall(editor.submit) }
		end)
	`}, lua.Options{WorkingDir: filepath.FromSlash("/project")}, fake)
	require.NoError(t, m.Plugins()[0].Err)

	ev := m.Emit(t.Context(), "go.now", "", lua.Event{})
	require.Equal(t, "one\ntwo", ev["text"])
	require.Equal(t, map[string]any{"line": 2.0, "column": 3.0}, ev["cursor"])
	require.Equal(t, "no such file", ev["missing"])
	require.Equal(t, []any{false, "test.lua:14: it broke"}, ev["failed"])
	require.Equal(t, []any{
		lua.EditorRead{},
		lua.EditorRead{},
		lua.EditorSet{Text: "a"},
		lua.EditorInsert{Text: "12"},
		lua.EditorMove{Line: 1, Column: 2},
		lua.EditorMove{Line: math.MinInt32, Column: math.MaxInt32},
		lua.EditorMove{Line: 0, Column: math.MaxInt32},
		lua.EditorFocus{Focus: true},
		lua.EditorFocus{},
		lua.EditorAttach{Path: filepath.FromSlash("/project/a.txt")},
		lua.EditorAttach{Path: filepath.Join(home.Dir(), "c.txt")},
		lua.EditorSubmit{},
	}, requests(fake))
}

// Without a UI the editor is empty and stays that way.
func TestEditorWithoutAUI(t *testing.T) {
	t.Parallel()
	m := luatest.Load(t, `
		crush.editor.on_key(function() end)
		crush.editor.prompt("x")
		crush.editor.cursor_style("bar")
		crush.editor.highlight("x", { bold = true })
		crush.editor.complete("#", function() end)
		crush.on("go.now", function(ev)
			local editor = crush.editor
			editor.set("a") editor.insert("a") editor.set_cursor(1, 1) editor.submit() editor.focus() editor.blur()
			ev.text, ev.cursor = editor.text(), editor.cursor()
			ev.attached = select(2, editor.attach("a.txt"))
		end)
	`, &luatest.Fake{NoUI: true})
	require.Equal(t, lua.Event{
		"text": "", "cursor": map[string]any{"line": 1.0, "column": 1.0}, "attached": "there is no UI",
	}, m.Emit(t.Context(), "go.now", "", lua.Event{}))
}

func TestEditorErrorsNameWhatIsWrong(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.editor.text()`:                                      `do this in crush.on("start"`,
		`crush.editor.set("x")`:                                    `do this in crush.on("start"`,
		`crush.editor.set({})`:                                     `string expected, got table`,
		`crush.editor.set_cursor(1)`:                               `number expected, got nil`,
		`crush.editor.on_key("x")`:                                 `function expected, got string`,
		`crush.editor.prompt(true)`:                                `not a boolean`,
		`crush.editor.cursor_style("beam")`:                        `there is no cursor style "beam"; the styles are block, bar and underline`,
		`crush.editor.highlight({ "a", 1 }, {})`:                   `item 2 is a number`,
		`crush.editor.highlight("a")`:                              `the style must be a table, not nothing`,
		`crush.editor.highlight("a", { color = "red" })`:           `unknown field "color"`,
		`crush.editor.highlight("a", { fg = { 1, print } })`:       `fg: expected a color, got a function`,
		`crush.editor.highlight("a", { bg = true })`:               `bg: expected a color, got a boolean`,
		`crush.editor.highlight("a", { bold = "yes" })`:            `bold must be true or false`,
		`crush.editor.complete("", print)`:                         `"" can't open a popup`,
		`crush.editor.complete("a b", print)`:                      `without spaces`,
		`crush.editor.complete("\27", print)`:                      `can't open a popup`,
		`crush.editor.complete("#")`:                               `needs a function that returns what to offer, not nothing`,
		`crush.editor.complete("#", {})`:                           `items is missing`,
		`crush.editor.complete("#", { items = print, sort = 1 })`:  `unknown field "sort"; the fields are filter and items`,
		`crush.editor.complete("#", { items = print, filter = 1})`: `filter must be true or false`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}
}

func TestKeyHandlers(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		local first
		first = crush.editor.on_key(function(key, text)
			crush.notify("first " .. key .. "/" .. text)
			if key == "q" then first.remove() end
			if key == "e" then error("oops") end
			return key == "a"
		end)
		crush.editor.on_key(function(key)
			crush.notify("second " .. key)
			return key == "b" and "yes" or nil
		end)
	`)
	require.True(t, m.HandlesKeys())
	key := func(key, text string) bool { return m.EditorKey(t.Context(), key, text) }
	require.True(t, key("a", "a"))
	require.True(t, key("b", "b"))
	require.False(t, key("space", " "))
	require.False(t, key("e", "e"), "a handler that fails has not handled the key")
	require.False(t, key("q", "q"))
	require.False(t, key("a", "a"), "the handler was removed")
	ui.WaitMessages(t, "first a/a", "first b/b", "second b", "first space/ ", "second space",
		"first e/e", "test: the key handler failed: test.lua:6: oops", "second e", "first q/q", "second q", "second a")

	m.Close()
	require.False(t, m.HandlesKeys())
	require.False(t, key("b", "b"))
}

func TestSlowKeyHandlerRunsOutOfTime(t *testing.T) {
	t.Parallel()
	for name, source := range map[string]string{
		"waiting": `crush.sleep(60)`,
		"busy":    `while true do end`,
		"locked":  `crush.emit("never.sent") while true do pcall(function() while true do end end) end`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, ui := load(t, `
				crush.editor.on_key(function(key) if key == "x" then `+source+` end return true end)
				crush.editor.on_key(function() crush.notify("not reached") return true end)
			`)
			ctx, cancel := context.WithTimeoutCause(t.Context(), 30*time.Millisecond, context.DeadlineExceeded)
			defer cancel()
			start := time.Now()
			require.False(t, m.EditorKey(ctx, "x", "x"))
			require.Less(t, time.Since(start), 30*time.Second)
			ui.WaitMessages(t, "test: the key handler failed: it held up typing and was stopped; use crush.spawn for what takes time")
			require.True(t, m.EditorKey(t.Context(), "y", "y"), "the plugin must be usable again")
		})
	}
}

// A handler that keeps hanging would hold up typing forever, so it gets no more
// keys until its plugin is loaded again. Others go on.
func TestStuckKeyHandlerGetsNoMoreKeys(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `crush.editor.on_key(function(key) if key == "x" then while true do end end return key == "a" end)`,
		"b.lua": `crush.editor.on_key(function(key) crush.notify("b got " .. key) end)`,
	}, lua.Options{}, ui)
	hang := func(wait time.Duration) {
		ctx, cancel := context.WithTimeoutCause(t.Context(), wait, context.DeadlineExceeded)
		defer cancel()
		require.False(t, m.EditorKey(ctx, "x", "x"))
	}
	press := func(key string) bool { return m.EditorKey(t.Context(), key, key) }
	for range 4 {
		hang(200 * time.Millisecond)
		require.True(t, press("a"), "it has worked since it hung before, which was not for long")
	}
	for range 2 {
		hang(500 * time.Millisecond)
	}
	said := func(want ...string) {
		t.Helper()
		require.EventuallyWithT(t, func(c *collect) { require.Subset(c, ui.Messages(), want) }, waitFor, tick)
	}
	said(
		"a: the key handler failed: it held up typing and was stopped; use crush.spawn for what takes time",
		"a: the key handler failed: it keeps holding up typing, so it gets no more keys until you load the plugin again in Plugins",
	)
	require.False(t, press("a"))
	require.False(t, press("x"))
	said("b got a", "b got x")

	m.Reload(t.Context())
	require.True(t, press("a"))
}

// A handler that has done its work when the time is up has handled the key,
// so the editor must not get it too.
func TestKeyHandlerThatIsJustInTime(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		cancel(context.DeadlineExceeded)
		return nil, nil
	}}
	m := luatest.Load(t, `crush.editor.on_key(function() local ok = pcall(crush.editor.set, "x") return true end)`, fake)
	if m.EditorKey(ctx, "x", "x") {
		time.Sleep(20 * time.Millisecond)
		require.Empty(t, fake.Messages(), "it handled the key")
		return
	}
	require.Eventually(t, func() bool { return len(fake.Messages()) == 1 }, 30*time.Second, time.Millisecond, "it was stopped")
}

func TestEditorLook(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local h = crush.editor.highlight({ "todo", "", "fixme" }, { fg = "warning", bold = true, italic = false })
		crush.editor.highlight("rainbow", { fg = { "#ff0000", "#00ff00" }, bg = "bg_base" })
		crush.editor.prompt("old")
		crush.editor.prompt({ "N", "|" })
		crush.editor.cursor_style("bar")
		crush.editor.cursor_style("underline")
		crush.on("look.plain", function()
			crush.editor.prompt(nil)
			crush.editor.cursor_style(nil)
			h.set({ fg = "error" })
			h:set({ fg = 3 })
		end)
		crush.on("look.removed", function() h.remove() h.set({ fg = "error" }) end)
	`)
	bold := map[string]any{"bold": true}
	rainbow := lua.Highlight{Text: "rainbow", Style: map[string]any{"bg": "bg_base"}, Colors: []string{"#ff0000", "#00ff00"}}
	require.Equal(t, []lua.Highlight{
		{Text: "todo", Style: bold, Colors: []string{"warning"}},
		{Text: "fixme", Style: bold, Colors: []string{"warning"}},
		rainbow,
	}, m.EditorHighlights())
	require.Len(t, m.EditorPrompt().Node(9, 2).Children, 2)
	require.Equal(t, lua.CursorUnderline, m.EditorCursor())

	m.Emit(t.Context(), "look.plain", "", lua.Event{})
	require.Nil(t, m.EditorPrompt())
	require.Empty(t, m.EditorCursor())
	require.Equal(t, []string{"3"}, m.EditorHighlights()[0].Colors)
	m.Emit(t.Context(), "look.removed", "", lua.Event{})
	require.Equal(t, []lua.Highlight{rainbow}, m.EditorHighlights())

	m.Close()
	require.Empty(t, m.EditorHighlights())
}

func TestCompletions(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.editor.complete("#", function(query)
			return {
				query,
				{ label = "12", detail = "Fix it", attach = "docs/12.md" },
				{ label = "13", insert = "issue 13" },
				{ label = "#14" },
			}
		end)
		local many = {}
		for i = 1, 12000 do many[i] = "x" end
		local bad = { ["many"] = many, ["nil"] = nil, ["empty"] = {}, ["text"] = "x", ["item"] = { "a", 1 }, ["field"] = { { lable = "x" } }, ["label"] = { {} } }
		crush.editor.complete("gh:", { filter = false, items = function(query) return bad[query] end })
	`)
	require.Empty(t, m.Completers("@"))
	require.Len(t, m.Completers("#"), 1)
	numbers := m.Completers("#")[0]
	require.False(t, numbers.Search)
	found := numbers.Complete(t.Context(), "ab")
	require.Equal(t, []lua.Completion{
		{Label: "ab", Insert: "#ab"},
		{Label: "12", Detail: "Fix it", Insert: "#12", Attach: found[1].Attach},
		{Label: "13", Insert: "issue 13"},
		{Label: "#14", Insert: "#14"},
	}, found)
	require.True(t, filepath.IsAbs(found[1].Attach))

	long := numbers.Complete(t.Context(), strings.Repeat("x", 5000))
	require.Len(t, long[0].Label, 1000, "more can't be shown")
	require.Len(t, long[0].Insert, 5001)

	broken := m.Completers("gh:")[0]
	require.True(t, broken.Search)
	require.Len(t, broken.Complete(t.Context(), "many"), 10000)
	for _, query := range []string{"nil", "empty", "text", "item", "field", "label"} {
		require.Empty(t, broken.Complete(t.Context(), query), query)
	}
	failed := `test: the completion of "gh:" failed: `
	ui.WaitMessages(t,
		failed+"it must return a list, not a string",
		failed+"item 2 must be a string or a table, not a number",
		failed+`item 1: unknown field "lable"; the fields are attach, detail, insert and label`,
		failed+"item 1 has no label")
}

// While a search runs, only the last one asked for waits for its turn, and a
// search goes on when nobody waits for it any more.
func TestCompletionSearchesRunOneAtATime(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		local running, cache, done = 0, nil, false
		crush.editor.complete("#", function(query)
			running = running + 1
			if not cache then
				crush.notify("searching")
				while not done do crush.sleep(0.001) end
				cache = "cached"
			end
			local at_once = running
			running = running - 1
			return { query .. at_once .. cache }
		end)
		crush.on("search.end", function() done = true end)
	`)
	c := m.Completers("#")[0]
	var answers [3]atomic.Pointer[[]lua.Completion]
	ask := func(ctx context.Context, i int) {
		found := c.Complete(ctx, fmt.Sprint("q", i))
		answers[i].Store(&found)
	}
	first, giveUp := context.WithCancel(t.Context())
	go ask(first, 0)
	ui.WaitMessages(t, "searching")
	second, skip := context.WithCancel(t.Context())
	go ask(second, 1)
	giveUp()
	skip()
	go ask(t.Context(), 2)
	require.Eventually(t, func() bool { return answers[1].Load() != nil }, 30*time.Second, time.Millisecond)
	require.Empty(t, *answers[1].Load())
	require.Nil(t, answers[0].Load())
	m.Emit(t.Context(), "search.end", "", lua.Event{})
	require.Eventually(t, func() bool { return answers[2].Load() != nil }, 30*time.Second, time.Millisecond)
	require.Equal(t, "q21cached", (*answers[2].Load())[0].Label)
	require.Equal(t, "q01cached", (*answers[0].Load())[0].Label)
}

func TestNilManagerChangesNothingInTheEditor(t *testing.T) {
	t.Parallel()
	var m *lua.Manager
	require.False(t, m.HandlesKeys())
	require.False(t, m.EditorKey(t.Context(), "a", "a"))
	require.Nil(t, m.EditorPrompt())
	require.Empty(t, m.EditorCursor())
	require.Empty(t, m.EditorHighlights())
	require.Empty(t, m.Completers("#"))
	require.Empty(t, m.Themes())
	m.SetTheme("x", nil)
}
