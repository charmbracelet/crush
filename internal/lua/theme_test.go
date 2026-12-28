package lua_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a theme may contain is tested where themes are known, in
// internal/ui/styles.
func TestAddedThemes(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local handle = crush.theme.add("Harbor", { base = "Dracula", primary = "#123456", accent = 62, replace = true })
		crush.on("theme.again", function() crush.theme.add("harbor", { primary = "#654321" }) end)
		crush.on("theme.remove", function() handle.remove() end)
	`)
	require.Equal(t, []*lua.Theme{{
		Name: "harbor", Base: "dracula", Replace: true,
		Colors: map[string]string{"primary": "#123456", "accent": "62"},
	}}, m.Themes())

	m.Emit(t.Context(), "theme.again", "", lua.Event{})
	again := []*lua.Theme{{Name: "harbor", Colors: map[string]string{"primary": "#654321"}}}
	require.Equal(t, again, m.Themes(), "adding it again changes it")
	m.Emit(t.Context(), "theme.remove", "", lua.Event{})
	require.Equal(t, again, m.Themes(), "the first handle is for the first theme")
	m.Close()
	require.Empty(t, m.Themes())
}

func TestThemeOnScreen(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		switch request := request.(type) {
		case lua.ThemeList:
			return []string{"a", "b"}, nil
		case lua.ThemeUse:
			if request.Name == "nope" {
				return nil, errors.New("there is no theme")
			}
		}
		return nil, nil
	}}
	m := luatest.Load(t, `
		crush.on("theme.ask", function(ev)
			ev.names, ev.current, ev.primary = crush.theme.list(), crush.theme.current(), crush.theme.color("primary")
			ev.wrong = select(2, pcall(crush.theme.color, "primry"))
			crush.theme.use("b")
			ev.missing = select(2, pcall(crush.theme.use, "nope"))
		end)
	`, fake)
	m.SetTheme("dark", map[string]string{"primary": "#010203", "accent": "#040506"})
	ev := m.Emit(t.Context(), "theme.ask", "", lua.Event{})
	require.Equal(t, []any{"a", "b"}, ev["names"])
	require.Equal(t, "dark", ev["current"])
	require.Equal(t, "#010203", ev["primary"])
	require.Contains(t, ev["wrong"], `there is no color "primry" (did you mean "primary"?); the colors are accent and primary`)
	require.Contains(t, ev["missing"], "there is no theme")

	var used context.Context
	for _, r := range fake.Requests() {
		if use, ok := r.(lua.ThemeUse); ok && use.Name == "b" {
			used = use.Plugin
		}
	}
	require.NoError(t, used.Err())
	changed := make(chan struct{}, 10)
	m.OnChange(func() { changed <- struct{}{} })
	m.SetEnabled(t.Context(), "test", false)
	require.Error(t, used.Err(), "the UI has to see that the plugin is gone")
	require.NotEmpty(t, changed, "and hear of it")
}

// A plugin that starts before the UI is there waits to know the theme.
func TestThemeIsWaitedFor(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/early.lua"
	write(t, file, `crush.on("start", function() crush.notify(crush.theme.current() .. crush.theme.color("primary")) end)`)
	m := lua.NewManager(lua.Options{Files: func() []string { return []string{file} }, Interactive: true})
	m.Load(t.Context())
	t.Cleanup(m.Close)
	m.Start()
	time.Sleep(20 * time.Millisecond)
	ui := &luatest.Fake{}
	m.SetTheme("dark", map[string]string{"primary": "#010203"})
	m.AttachUI(ui)
	ui.WaitMessages(t, "dark#010203")
}

func TestThemeWithoutAUI(t *testing.T) {
	t.Parallel()
	m := luatest.Load(t, `
		crush.theme.add("harbor", {})
		crush.on("theme.ask", function(ev)
			crush.theme.use("harbor")
			ev.names, ev.current, ev.color = #crush.theme.list(), crush.theme.current(), crush.theme.color("primary")
		end)
	`, &luatest.Fake{NoUI: true})
	require.Equal(t, lua.Event{"names": 0.0}, m.Emit(t.Context(), "theme.ask", "", lua.Event{}))
	require.Len(t, m.Themes(), 1)
}

// Views are drawn again in the new colors.
func TestViewsFollowTheTheme(t *testing.T) {
	t.Parallel()
	m, _ := load(t, "")
	m.SetTheme("dark", map[string]string{"primary": "#000000"})
	view, err := m.NewTestView("test", `function() return crush.theme.color("primary") end`)
	require.NoError(t, err)
	shows := func(want string) {
		t.Helper()
		require.EventuallyWithT(t, func(c *collect) {
			if node := view.Node(9, 1); assert.NotNil(c, node) {
				assert.Equal(c, want, node.Text)
			}
		}, 30*time.Second, time.Millisecond)
	}
	shows("#000000")
	m.SetTheme("light", map[string]string{"primary": "#ffffff"})
	shows("#ffffff")
}

func TestThemeErrorsNameWhatIsWrong(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.theme.add("x")`:                    `table expected, got nil`,
		`crush.theme.add("x", { primary = {} })`:  `primary must be a color, not a table`,
		`crush.theme.add("x", { base = 1 })`:      `base must be a string, not a number`,
		`crush.theme.add("x", { replace = "x" })`: `replace must be true or false`,
		`crush.theme.use()`:                       `string expected, got nil`,
		`crush.theme.use("x")`:                    `do this in crush.on("start"`,
		`crush.theme.current()`:                   `do this in crush.on("start"`,
		`crush.theme.color("primary")`:            `do this in crush.on("start"`,
		`crush.theme.list()`:                      `do this in crush.on("start"`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}
}
