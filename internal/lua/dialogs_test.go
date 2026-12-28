package lua_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// ask runs source, the body of a function, in a plugin whose questions answer
// takes, and returns the results as a list. Nil becomes "nil", as a list
// cannot hold it.
func ask(t *testing.T, source string, answer func(request any) (any, error)) (results []any, fake *luatest.Fake) {
	t.Helper()
	fake = &luatest.Fake{Answer: func(request any) (any, error) {
		if _, ok := request.(lua.Notify); ok || answer == nil {
			return nil, nil
		}
		return answer(request)
	}}
	m := luatest.Load(t, asking(source), fake)
	ev := m.Emit(t.Context(), "test.ask", "", lua.Event{})
	require.Empty(t, fake.Messages(), "the plugin failed")
	results, ok := ev["results"].([]any)
	require.True(t, ok, "no results: %v", ev)
	return results, fake
}

func asking(source string) string {
	return `
		local ui = crush.ui
		local function body() ` + source + ` end
		local function list(...)
			local values, results = { ... }, {}
			for i = 1, select("#", ...) do
				results[i] = values[i]
				if values[i] == nil then results[i] = "nil" end
			end
			return results
		end
		crush.on("test.ask", function(ev) ev.results = list(body()) end)
	`
}

// always answers every question the same.
func always(value any) func(any) (any, error) {
	return func(any) (any, error) { return value, nil }
}

func dismiss(any) (any, error) { return nil, lua.ErrDismissed }

func TestQuestions(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]any{
		`ui.confirm("Go?")`: lua.Confirm{Plugin: "test", Question: "Go?", Default: true},
		`ui.confirm("Go?", { detail = "Now", yes = "Ja", no = "Nein", default = false, timeout = 2.5 })`: lua.Confirm{
			Plugin: "test", Question: "Go?", Detail: "Now", Yes: "Ja", No: "Nein", Timeout: 2500 * time.Millisecond,
		},
		`ui.confirm("Drop it?", { danger = true })`:                 lua.Confirm{Plugin: "test", Question: "Drop it?", Danger: true},
		`ui.confirm("Drop it?", { danger = true, default = true })`: lua.Confirm{Plugin: "test", Question: "Drop it?", Danger: true, Default: true},
		`ui.choose("City", { "Rome", { label = "Paris", detail = "France", id = 7 }, 3 }, { detail = "Any", placeholder = "Find", timeout = 1 })`: lua.Choose{
			Plugin: "test", Title: "City", Detail: "Any", Placeholder: "Find", Timeout: time.Second,
			Items: []lua.Choice{{Label: "Rome"}, {Label: "Paris", Detail: "France"}, {Label: "3"}},
		},
		`ui.input("Name", { detail = "Yours", value = "Ann", placeholder = "Who?", password = true, timeout = 1 })`: lua.Input{
			Plugin: "test", Title: "Name", Detail: "Yours", Value: "Ann", Placeholder: "Who?", Password: true, Timeout: time.Second,
		},
		`ui.write("Notes", { detail = "All", value = "a\nb", placeholder = "Go on", timeout = 1 })`: lua.Write{
			Plugin: "test", Title: "Notes", Detail: "All", Value: "a\nb", Placeholder: "Go on", Timeout: time.Second,
		},
		`ui.form("Trip", { { name = "from_city" }, false, { name = "b", label = "To", kind = "choose", required = true, items = { "x", "y" }, value = "y" },
			{ name = "c", kind = "confirm", value = false }, { name = "d", kind = "write", value = "hi" } }, { detail = "Plan", timeout = 1 })`: lua.Form{
			Plugin: "test", Title: "Trip", Detail: "Plan", Timeout: time.Second, Fields: []lua.Field{
				{Label: "From City", Ask: lua.Input{Plugin: "test"}},
				{Label: "To", Required: true, Ask: lua.Choose{Plugin: "test", Items: []lua.Choice{{Label: "x"}, {Label: "y"}}, Selected: []int{1}}},
				{Label: "C", Ask: lua.Confirm{Plugin: "test"}},
				{Label: "D", Ask: lua.Write{Plugin: "test", Value: "hi"}},
			},
		},
	} {
		results, fake := ask(t, "return "+source, dismiss)
		require.Equal(t, want, fake.Requests()[0], source)
		require.Equal(t, "nil", results[0], "a dismissed question returns nil: %s", source)
	}
}

func TestAnswers(t *testing.T) {
	t.Parallel()
	for source, tt := range map[string]struct {
		answer any
		want   []any
	}{
		`ui.confirm("Go?")`: {true, []any{true}},
		`ui.confirm("No?")`: {false, []any{false}},
		`ui.input("Name")`:  {"", []any{""}},
		`ui.write("Notes")`: {"a\nb", []any{"a\nb"}},
		// The item comes back as it was given, with the index it has there.
		`ui.choose("City", { nil, false, "Rome", { label = "Paris", id = 7 } })`:              {[]int{1}, []any{map[string]any{"label": "Paris", "id": 7.0}, 4.0}},
		`ui.choose("City", { "Rome", "Oslo", "Bonn" }, { multiple = true })`:                  {[]int{0, 2}, []any{[]any{"Rome", "Bonn"}, "nil"}},
		`#ui.choose("City", { "Rome", "Oslo" }, { multiple = true })`:                         {[]int{}, []any{0.0}},
		`ui.choose("City", { "Rome" })`:                                                       {[]int{5}, []any{"nil", "nil"}},
		`ui.choose("City", { "Rome", "Oslo" }, { selected = 2 }) == "Oslo"`:                   {[]int{1}, []any{true}},
		`(function() local a = { label = "A" } return ui.choose("x", { a, "b" }) == a end)()`: {[]int{0}, []any{true}},
		`ui.form("Trip", { { name = "to", kind = "choose", items = { "Rome", "Oslo" } }, { name = "all", kind = "choose", multiple = true, items = { "a", "b" } },
			{ name = "note" }, { name = "sure", kind = "confirm" } })`: {
			[]any{[]int{1}, []int{0, 1}, "hi", false},
			[]any{map[string]any{"to": "Oslo", "all": []any{"a", "b"}, "note": "hi", "sure": false}},
		},
		// Nonsense from the UI is no answer.
		`ui.form("Trip", { { name = "a" }, { name = "b" } })`: {[]any{"only one"}, []any{"nil"}},
	} {
		results, _ := ask(t, "return "+source, always(tt.answer))
		require.Equal(t, tt.want, results, source)
	}
}

// A plugin can tell whether the user answered or the clock did.
func TestAnswersThatCameTooLate(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]any{
		`ui.confirm("Go?", { timeout = 1 })`:                    true,
		`ui.choose("City", { "Rome" }, { timeout = 1 })`:        "nil",
		`ui.input("Name", { timeout = 1 })`:                     "nil",
		`ui.write("Notes", { timeout = 1 })`:                    "nil",
		`ui.form("Trip", { { name = "to" } }, { timeout = 1 })`: "nil",
	} {
		results, _ := ask(t, "return "+source, func(request any) (any, error) {
			if ask, ok := request.(lua.Confirm); ok {
				return ask.Default, lua.ErrTimeout
			}
			return nil, lua.ErrTimeout
		})
		require.Equal(t, []any{want, "timeout"}, results, source)
	}
}

func TestPreselectedItems(t *testing.T) {
	t.Parallel()
	for selected, want := range map[string][]int{
		`2`:                                {1},
		`"Oslo"`:                           {1},
		`" Oslo "`:                         {1},
		`{ "Bonn", 1, "Bonn", "Nowhere" }`: {0, 2},
		`items[3]`:                         {2},
		`{ label = "Bonn", id = 9 }`:       {2},
		`{ items[3], "Rome" }`:             {0, 2},
		// What is not there may have been, when the plugin remembered it.
		`"Paris"`: nil,
		`0`:       nil,
		`1e300`:   nil,
		`-1`:      nil,
		`{}`:      nil,
	} {
		_, fake := ask(t, `local items = { "Rome", "Oslo", { label = "Bonn" } } return ui.choose("City", items, { selected = `+selected+` })`, dismiss)
		require.Equal(t, want, fake.Requests()[0].(lua.Choose).Selected, selected)
	}
}

// The user gets what they saw, even if the plugin changes its list meanwhile.
func TestItemsChangeWhileTheUserChooses(t *testing.T) {
	t.Parallel()
	var m *lua.Manager
	m = luatest.Load(t, `
		local cities = { "Rome", "Oslo", "Bonn" }
		crush.on("test.ask", function(ev) ev.city = crush.ui.choose("City", cities) end)
		crush.on("test.more", function() table.remove(cities, 1) end)
	`, &luatest.Fake{Answer: func(any) (any, error) {
		m.Emit(context.Background(), "test.more", "", lua.Event{})
		return []int{1}, nil
	}})
	require.Equal(t, "Oslo", m.Emit(t.Context(), "test.ask", "", lua.Event{})["city"])
}

func TestNothingToChooseFrom(t *testing.T) {
	t.Parallel()
	results, fake := ask(t, `return ui.choose("City", {})`, nil)
	require.Equal(t, []any{"nil", "nothing to choose from"}, results)
	require.Empty(t, fake.Requests())
	results, _ = ask(t, `return ui.choose("City", { false, nil })`, nil)
	require.Equal(t, []any{"nil", "nothing to choose from"}, results)
	results, fake = ask(t, `return ui.form("Trip", { { name = "city", kind = "choose", items = {} } })`, nil)
	require.Equal(t, []any{"nil", "city: nothing to choose from"}, results)
	require.Empty(t, fake.Requests())
}

func TestMisusedQuestions(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`ui.confirm()`:                                                                           "string expected",
		`ui.confirm("x", "danger")`:                                                              "expected a table of options, not a string",
		`ui.confirm("x", { dangerous = true })`:                                                  `unknown field "dangerous"; the fields are danger, default, detail, no, timeout and yes`,
		`ui.confirm("x", { yes = 1 })`:                                                           "yes must be a string, not a number",
		`ui.confirm("x", { timeout = -1 })`:                                                      "timeout must be a number of seconds from 0 up",
		`ui.confirm("x", { timeout = 0/0 })`:                                                     "timeout must be a number of seconds from 0 up",
		`ui.confirm("x", { timeout = "1" })`:                                                     "timeout must be a number, not a string",
		`ui.choose("x", "y")`:                                                                    "table expected, got string",
		`ui.choose("x", { a = 1 })`:                                                              "expected a list, not a table with named fields",
		`ui.choose("x", { "a", print })`:                                                         "item 2 must be a string or a table with a label, not a function",
		`ui.choose("x", { { name = "a" } })`:                                                     "item 1: label must be a string, not nothing",
		`ui.choose("x", { { label = "a", detail = 1 } })`:                                        "item 1: detail must be a string, not a number",
		`ui.choose("x", { "a" }, { selected = true })`:                                           "selected must be an index, a label or a list of those, not a boolean",
		`ui.choose("x", { "a" }, { selected = { print } })`:                                      "selected must be an index, a label or a list of those, not a function",
		`local t = {} t[1] = t ui.choose("x", { "a" }, { selected = t })`:                        "selected must be an index, a label or a list of those, not a table",
		`ui.input("x", { value = ("y"):rep(2^20) })`:                                             "value is too long to edit; the limit is 256 KiB",
		`local many = {} for i = 1, 100001 do many[i] = "a" end ui.choose("x", many)`:            "100001 items are too many to choose from",
		`local many = {} for i = 1, 101 do many[i] = { name = "a" .. i } end ui.form("x", many)`: "101 fields are too many for a form",
		`ui.input("x", { validate = "y" })`:                                                      "validate must be a function, not a string",
		`ui.form("x", {})`:                                                                       "expected a list of fields",
		`ui.form("x", { "name" })`:                                                               "field 1: expected a table",
		`ui.form("x", { {} })`:                                                                   "field 1: it needs a name",
		`ui.form("x", { { name = "a" }, { name = "a" } })`:                                       `field 2: there already is a field called "a"`,
		`ui.form("x", { { name = "a", kind = "chose" } })`:                                       `field 1: there is no kind "chose" (did you mean "choose"?); the kinds are choose, confirm, input and write`,
		`ui.form("x", { { name = "a", kind = "choose" } })`:                                      "field 1: items must be a list",
		`ui.form("x", { { name = "a", items = { "b" } } })`:                                      `field 1: unknown field "items"`,
		`ui.form("x", { { name = "a", timeout = 1 } })`:                                          `field 1: unknown field "timeout"`,
		`ui.form("x", { { name = "a", kind = "confirm", value = "yes" } })`:                      "field 1: value must be true or false, not a string",
		`ui.pager("x")`: "value expected",
		`ui.pager("x", print, 1) ui.pager("x", 1 == 1)`: "a view shows strings and what crush.ui returns, not a boolean",
		`ui.spin("x")`: "function expected",
	} {
		results, _ := ask(t, `local ok, err = pcall(function() `+source+` end) return ok, err`, dismiss)
		require.Equal(t, false, results[0], source)
		require.Contains(t, results[1], want, source)
	}
}

// Whatever a plugin puts into a text must not garble the screen or hold up
// the UI.
func TestTextsAreClean(t *testing.T) {
	t.Parallel()
	_, fake := ask(t, `return ui.choose("\27[31mPick\27[0m\7\n one\r\n", {
		{ label = "a\tb\27]0;title\7", detail = "x\n\ny\194\155z" }, "\255bad", ("long "):rep(1000),
	}, { detail = "one\r\ntwo\27[2J\8\n\tthree", placeholder = "a\nb" })`, dismiss)
	request := fake.Requests()[0].(lua.Choose)
	require.Equal(t, "Pick one", request.Title)
	require.Equal(t, "one\ntwo\n    three", request.Detail)
	require.Equal(t, "a b", request.Placeholder)
	require.Equal(t, lua.Choice{Label: "a b", Detail: "x yz"}, request.Items[0])
	require.Equal(t, "\uFFFDbad", request.Items[1].Label)
	require.LessOrEqual(t, len(request.Items[2].Label), 510)

	_, fake = ask(t, `return ui.confirm("x", { detail = ("€"):rep(1e6), timeout = 1e300 })`, dismiss)
	confirm := fake.Requests()[0].(lua.Confirm)
	require.LessOrEqual(t, len(confirm.Detail), 33<<10)
	require.True(t, strings.HasSuffix(confirm.Detail, "…"))
	require.Greater(t, confirm.Timeout, 24*time.Hour)

	_, fake = ask(t, `return ui.input("x", { timeout = `+"math.huge"+` })`, dismiss)
	require.Greater(t, fake.Requests()[0].(lua.Input).Timeout, 24*time.Hour)
	require.False(t, math.Signbit(fake.Requests()[0].(lua.Input).Timeout.Seconds()))
}

func TestValidate(t *testing.T) {
	t.Parallel()
	validate := func(source string) (func(context.Context, string) string, *luatest.Fake) {
		_, fake := ask(t, `return ui.input("x", { validate = `+source+` })`, dismiss)
		return fake.Requests()[0].(lua.Input).Validate, fake
	}
	check, _ := validate(`function(text) crush.sleep(0.001) if #text < 3 then return "Too\27[31m short." end end`)
	require.Empty(t, check(t.Context(), "long"))
	require.Equal(t, "Too short.", check(t.Context(), "no"))

	// A check that fails has not found the text to be fine.
	check, _ = validate(`function(text) return text.x.y end`)
	require.Contains(t, check(t.Context(), "a"), "attempt to index")
	check, _ = validate(`function(text) return false end`)
	require.Equal(t, "validate must return nil or what is wrong with the text, not a boolean", check(t.Context(), "a"))

	// The validator can ask the user something itself.
	check, fake := validate(`function(text) if ui.confirm("Really?") == nil then return "Think again." end end`)
	require.Equal(t, "Think again.", check(t.Context(), "a"))
	require.Equal(t, "Really?", fake.Requests()[1].(lua.Confirm).Question)

	ctx, cancel := context.WithCancel(t.Context())
	check, _ = validate(`function() crush.sleep(60) end`)
	time.AfterFunc(10*time.Millisecond, cancel)
	start := time.Now()
	check(ctx, "a")
	require.Less(t, time.Since(start), 30*time.Second)
}

func TestQuestionsWithoutAUI(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{NoUI: true}
	m := luatest.Load(t, asking(`
		local spun = { ui.spin("Working", function(...) crush.sleep(0.2) return "done", 2 end) }
		return ui.confirm("a") == nil, ui.choose("a", { "b" }) == nil, ui.input("a") == nil, ui.write("a") == nil,
			ui.form("a", { { name = "b" } }) == nil, ui.pager("a", "b") == nil, spun[1], spun[2]
	`), fake)
	ev := m.Emit(t.Context(), "test.ask", "", lua.Event{})
	require.Equal(t, []any{true, true, true, true, true, true, "done", 2.0}, ev["results"])
	require.Empty(t, fake.Requests())
}

// When Crush quits, its UI ends before the plugins do. A plugin that asks
// something then still gets to save its things.
func TestQuestionsWhileQuitting(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "saved")
	m := luatest.Load(t, fmt.Sprintf(`
		crush.on("stop", function()
			local sure = crush.ui.confirm("Really?")
			local file = io.open(%q, "w")
			file:write(tostring(sure))
			file:close()
		end)`, file), &luatest.Fake{Answer: always(true)})
	m.DetachUI()
	m.Close()
	saved, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "nil", string(saved))

	var none *lua.Manager
	none.DetachUI()
}

func TestQuestionsBeforeTheStart(t *testing.T) {
	t.Parallel()
	for _, source := range []string{`crush.ui.confirm("x")`, `crush.ui.pager("x", "y")`, `crush.ui.spin("x", function() end)`} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, &luatest.Fake{})
		require.ErrorContains(t, m.Plugins()[0].Err, `do this in crush.on("start"`, source)
	}
}

func TestQuestionsInAView(t *testing.T) {
	t.Parallel()
	for _, source := range []string{`crush.ui.confirm("x")`, `crush.ui.spin("x", function() end)`} {
		m, ui := load(t, "")
		view, err := m.NewTestView("test", `function() `+source+` return "never" end`)
		require.NoError(t, err)
		require.Nil(t, view.Node(1, 1))
		require.Eventually(t, func() bool { return len(ui.Messages()) == 1 }, 30*time.Second, time.Millisecond)
		require.Contains(t, ui.Messages()[0], "a view can't do", source)
	}
}

func TestSpin(t *testing.T) {
	t.Parallel()
	results, fake := ask(t, `return ui.spin("Working", function() return 1, nil, "three" end)`, nil)
	require.Equal(t, []any{1.0, "nil", "three"}, results)
	require.Empty(t, fake.Requests(), "what is quick must not flash a dialog")

	results, fake = ask(t, `return "a", ui.spin("Working\n", function() crush.sleep(1) return "b" end)`, nil)
	require.Equal(t, []any{"a", "b"}, results)
	require.Equal(t, lua.Spin{Plugin: "test", Title: "Working"}, fake.Requests()[0])
}

func TestSpinPassesErrorsOn(t *testing.T) {
	t.Parallel()
	results, _ := ask(t, `return pcall(ui.spin, "Working", function() crush.sleep(0.001) error("boom") end)`, nil)
	require.Equal(t, []any{false, "test.lua:3: boom"}, results)
	results, _ = ask(t, `return pcall(ui.spin, "Working", function() error({ code = 7 }) end)`, nil)
	require.Equal(t, []any{false, map[string]any{"code": 7.0}}, results)
	// The plugin is as usable as before.
	results, _ = ask(t, `pcall(ui.spin, "Working", function() error("boom") end) crush.sleep(0.001) return "fine"`, nil)
	require.Equal(t, []any{"fine"}, results)
}

// The user can cancel whatever the function is doing, and the caller goes on.
func TestCanceledSpin(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`crush.sleep(60)`,
		`while true do end`,
		`pcall(function() crush.sleep(60) end) crush.sleep(60)`,
		`coroutine.wrap(function() crush.sleep(60) end)()`,
		`ui.confirm("never answered")`,
	} {
		spinning := make(chan struct{})
		results, _ := ask(t, `
			local n = 0
			local function count() n = n + 1 end
			count()
			local a, b = ui.spin("Working", function() `+body+` return "not canceled" end)
			crush.sleep(0.001)
			count()
			return a, b, n`, func(request any) (any, error) {
			if _, ok := request.(lua.Spin); ok {
				close(spinning)
				return nil, lua.ErrDismissed
			}
			<-spinning
			time.Sleep(300 * time.Millisecond)
			return true, nil
		})
		require.Equal(t, []any{"nil", "canceled", 2.0}, results, body)
	}
}

// Canceling the turn is not the user canceling the spinner: the handler ends.
func TestSpinEndsWithItsHandler(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{}
	m := luatest.Load(t, asking(`ui.spin("Working", function() crush.sleep(60) end) crush.notify("went on") return 1`), fake)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	require.Nil(t, m.Emit(ctx, "test.ask", "", lua.Event{})["results"])
	require.Less(t, time.Since(start), 30*time.Second)
	require.NotContains(t, fake.Messages(), "went on")
}

func TestPager(t *testing.T) {
	t.Parallel()
	pager := func(content string) *lua.View {
		_, fake := ask(t, `ui.pager("Log", `+content+`) return 1`, always(nil))
		request := fake.Requests()[0].(lua.Pager)
		require.Equal(t, "Log", request.Title)
		return request.Content
	}
	require.Equal(t, "a\nb", pager(`"a\nb"`).Node(10, 0).Text)
	require.Equal(t, "box", pager(`ui.box("a")`).Node(10, 0).Kind)
	require.Len(t, pager(`{ "a", "b" }`).Node(10, 0).Children, 2)
}

// A pager with a function shows the state of the plugin as it changes.
func TestLivePager(t *testing.T) {
	t.Parallel()
	pagers := make(chan *lua.View, 1)
	closed := make(chan struct{})
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		if pager, ok := request.(lua.Pager); ok {
			pagers <- pager.Content
			<-closed
		}
		return nil, nil
	}}
	m := luatest.Load(t, `
		local n = 0
		crush.on("test.ask", function() crush.ui.pager("Log", function(w) return "line " .. n .. " of " .. w end) end)
		crush.on("test.more", function() n = n + 1 end)
	`, fake)
	go m.Emit(context.Background(), "test.ask", "", lua.Event{})
	view := <-pagers
	shows := func(want string) {
		t.Helper()
		require.Eventually(t, func() bool {
			node := view.Node(30, 0)
			return node != nil && node.Text == want
		}, 30*time.Second, time.Millisecond)
	}
	shows("line 0 of 30")
	m.Emit(t.Context(), "test.more", "", lua.Event{})
	shows("line 1 of 30")
	close(closed)
}
