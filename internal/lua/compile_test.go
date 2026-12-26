package lua_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/lua"
)

// The wanted results are those of Lua 5.1. By itself, the interpreter gets all
// but the last of these wrong or never gets to an end.
func TestLuaMeansWhatItSays(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ source, want string }{
		{`local a, b = 1, 2; a, b = b, a; return a, b`, "2 1"},
		{`local t, a = {}, 1; t.x, a = a, 2; return t.x, a`, "1 2"},
		{`local t, u = {}, {}; t, t[1], u[1] = u, 5, 6; return t[1]`, "6"},
		{`local a, b, c = 1, 2, 3; a, b, c = one(c), a; return a, b, c`, "3 1 nil"},
		{`local a = 1; a = no() and 2; return a`, "false"},
		{`local a = {}; a = a.x and a.x.y; return a`, "nil"},
		{`local n = 0; for w in one({ x = "a b" }).x:gmatch("%a") do n = n + 1 end; return n`, "2"},
		{`for _ in ipairs { 1, 2 } do if false then local a end end; return "end"`, "end"},
		{`local n = 0; if n then n = 0 end; while true do if false then n = 9 end; n = n + 1; if n > 2 then break end end; return n`, "3"},
		{`local n = 0; if n then n = 0 end; repeat if false then n = 9 end; n = n + 1 until n > 2; return n`, "3"},
		{`local n = 0; if n then n = 0 end; ::again:: if false then n = 9 end; n = n + 1; if n < 3 then goto again end; return n`, "3"},
		{`local n = 0; local function add() n = n + 1 end; for i = 1, 3 do if i == 2 then goto on end; add() ::on:: end; return n`, "2"},
		{`do goto done; local a; ::done:: ::really:: end; return "end"`, "end"},
	} {
		m, ui := load(t, `
			local function no() return false end
			local function one(value) return value end
			local function run() `+test.source+` end
			crush.on("test.run", function(ev)
				local function text(first, ...)
					return select("#", ...) == 0 and tostring(first) or tostring(first) .. " " .. text(...)
				end
				ev.results = text(run())
			end)`)
		require.Equal(t, test.want, m.Emit(t.Context(), "test.run", "", lua.Event{})["results"], test.source)
		require.Empty(t, ui.Messages(), test.source)
	}
}

func TestAllWaysToLoadCode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const swap = "#!/usr/bin/env lua\nlocal a, b = 1, 2\na, b = b, a\nreturn a .. b"
	write(t, dir+"/swap.lua", swap)
	write(t, dir+"/empty.lua", "")
	write(t, dir+"/broken.lua", "local a = 1\na = = 2")
	write(t, dir+"/test.lua", `
		local path = crush.plugin.dir .. "/swap.lua"
		local source = "local a, b = 1, 2\na, b = b, a\nreturn a .. b"
		crush.on("test.run", function(ev)
			local parts = { "return ", "1", " + 1" }
			ev.results = {
				require("swap"), dofile(path), loadfile(path)(), loadstring(source)(),
				load(function() return table.remove(parts, 1) end)() == 2,
				loadfile(crush.plugin.dir .. "/empty.lua") ~= nil,
				select(2, load(function() return true end)),
			}
			ev.missing = select(2, loadfile("/not/there"))
			ev.unknown = select(2, pcall(require, "nope"))
			ev.broken = { module = select(2, pcall(require, "broken")), text = select(2, loadstring("a = = 2", "it")) }
			ev.line = select(2, pcall(loadstring("local a, b = 1\na, b =\nb.x, 2", "it")))
		end)`)
	m, ui := loadFile(t, dir+"/test.lua")
	require.NoError(t, m.Plugins()[0].Err)
	ev := m.Emit(t.Context(), "test.run", "", lua.Event{})
	require.Empty(t, ui.Messages())
	require.Equal(t, []any{"21", "21", "21", "21", true, true, "reader function must return a string"}, ev["results"])
	require.Contains(t, ev["missing"], "/not/there")
	require.Contains(t, ev["unknown"], "module nope not found")
	require.Contains(t, ev["broken"].(map[string]any)["module"], "broken.lua line:2")
	require.Contains(t, ev["broken"].(map[string]any)["text"], "it line:1")
	require.Contains(t, ev["line"], "it:3:")
}
