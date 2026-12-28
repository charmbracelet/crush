package lua_test

import (
	"testing"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
	glua "github.com/yuin/gopher-lua"
)

// Plugins are written for Lua as its manual describes it, wherever the
// interpreter falls short of that.
func TestThreadsWorkAsInTheManual(t *testing.T) {
	t.Parallel()
	for name, source := range map[string]string{
		"a caught error leaves shared variables alone": `
			local n = 0
			local function inc() n = n + 1 end
			inc()
			assert(not pcall(error, "x"))
			inc()
			assert(not xpcall(function() error("x") end, function(e) return e end))
			inc()
			assert(n == 3, n)`,
		"what a failed function shared is still there": `
			local get
			local function raise() local v = "inner" get = function() return v end error("x") end
			local function lose() local v = "inner" get = function() return v end coroutine.wrap(function() error("x") end)() end
			local function overflow() local v = "inner" get = function() return v end return 1 + overflow() end
			for name, fail in pairs { raise = raise, lose = lose, overflow = overflow } do
				assert(not pcall(fail))
				assert(get() == "inner", name)
				assert(not xpcall(fail, function() return "handled" end))
				assert(get() == "inner", name)
			end`,
		"an error ends a coroutine": `
			local t
			local steps = coroutine.wrap(function() local x = t.field coroutine.yield("went on") end)
			assert(not pcall(steps))
			local ok, err = pcall(steps)
			assert(not ok and err:find("dead", 1, true), err)`,
		"pcall returns all there is": `
			local function count(...) return select("#", ...) end
			assert(count(pcall(function(...) return ... end, 1, nil, 3, nil)) == 5)
			local ok, a, b = pcall(function() return "a", nil end)
			assert(ok and a == "a" and b == nil)
			local ok, err = pcall(error, { code = 4 })
			assert(not ok and err.code == 4)
			local ok, err = pcall(nil)
			assert(not ok and err == "attempt to call a nil value", err)
			assert(select(2, pcall(setmetatable({}, { __call = function(_, x) return x end }), "called")) == "called")`,
		"errors say where they are from": `
			local ok, err = pcall(function() error("boom") end)
			assert(err:match("^test.lua:%d+: boom$"), err)
			local ok, err = pcall(error, "boom")
			assert(err:match("^test.lua:%d+: boom$"), err)
			local ok, err = pcall(error, "boom", 0)
			assert(err == "boom", err)
			local ok, err = pcall(string.rep)
			assert(err:match("^test.lua:%d+: bad argument #1 %(string expected"), err)`,
		"xpcall's handler sees where it went wrong": `
			local function broken() error("boom") end
			local ok, trace = xpcall(function() broken() end, debug.traceback)
			assert(not ok and trace:find("boom", 1, true) and trace:find("broken", 1, true), trace)
			local ok, value = xpcall(function() return 1, 2 end, print)
			assert(ok and value == 1)
			local ok, err = xpcall(function() error("a") end, function() error("b") end)
			assert(not ok)`,
		"pcall in a coroutine": `
			local seen = {}
			local co = coroutine.wrap(function(a)
				local ok = pcall(error, "x")
				local b = coroutine.yield(a + 1)
				pcall(function() seen[#seen + 1] = coroutine.running() end)
				return b * 2
			end)
			assert(co(1) == 2 and co(5) == 10)
			assert(type(seen[1]) == "thread")`,
		"no end of threads": `
			local depth = 0
			local function nest() depth = depth + 1 return pcall(nest) end
			nest()
			assert(depth > 100, depth)
			local function wrap() depth = depth + 1 return coroutine.wrap(wrap)() end
			depth = 0
			local ok, err = pcall(wrap)
			assert(not ok and err:find("stack overflow", 1, true) and depth > 100, err)
			local function resume() depth = depth + 1 return coroutine.resume(coroutine.create(resume)) end
			resume()
			depth = 0
			assert(pcall(function() end), "the depth is counted down again")
			nest()
			assert(depth > 100, depth)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := luatest.Load(t, source, nil)
			require.NoError(t, m.Plugins()[0].Err)
		})
	}
}

func TestFailedHandlerLeavesItsVariablesBehind(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local get
		crush.on("test.fail", function()
			local text = "kept"
			get = function() return text end
			coroutine.wrap(function() error("lost") end)()
		end)
		crush.on("test.get", function(ev) ev.text = get() end)`)
	m.Emit(t.Context(), "test.fail", "", lua.Event{})
	require.Equal(t, "kept", m.Emit(t.Context(), "test.get", "", lua.Event{})["text"])
}

// The interpreter has bugs too. What it does then must not end Crush.
func TestPanicIsAnError(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.on("test.run", function(ev) ev[broken()] = true end)`)
	m.AddFunction("test", "broken", func(L *glua.LState) int { L.Push(nil); return 1 })
	m.Emit(t.Context(), "test.run", "", lua.Event{})
	ui.WaitMessages(t, "test: the test.run handler failed: runtime error: invalid memory address or nil pointer dereference")
}

// A coroutine is a handy way to keep the state of something that goes on
// from call to call, such as an animation.
func TestCoroutineOutlivesTheCallThatStartedIt(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	m := luatest.Load(t, `
		local steps
		crush.on("test.start", function()
			steps = coroutine.wrap(function() for i = 1, 3 do crush.sleep(0.001) coroutine.yield(i) end end)
			crush.notify("start " .. steps())
		end)
		crush.on("test.next", function() crush.notify("next " .. steps()) end)`, ui)
	m.Emit(t.Context(), "test.start", "", nil)
	m.Emit(t.Context(), "test.next", "", nil)
	m.Emit(t.Context(), "test.next", "", nil)
	ui.WaitMessages(t, "start 1", "next 2", "next 3")
}
