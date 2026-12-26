package lua_test

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// load runs a plugin with a UI that records what it shows.
func load(t *testing.T, source string) (*lua.Manager, *luatest.Fake) {
	t.Helper()
	fake := &luatest.Fake{}
	return luatest.Load(t, source, fake), fake
}

// loadFile runs the plugin in file.
func loadFile(t *testing.T, file string) (*lua.Manager, *luatest.Fake) {
	t.Helper()
	fake := &luatest.Fake{}
	return luatest.Start(t, lua.Options{Files: func() []string { return []string{file} }}, fake), fake
}

func TestNilManagerHasNoPlugins(t *testing.T) {
	t.Parallel()
	var m *lua.Manager
	m.Load(t.Context())
	m.Start()
	m.AttachUI(&luatest.Fake{})
	m.AttachHost(&luatest.Fake{})
	m.SetSession("a")
	m.OnChange(func() {})
	m.Post(lua.EventStart, "", nil)
	require.Empty(t, m.Plugins())
	require.False(t, m.HandlesEvent(lua.EventStart))
	require.Equal(t, lua.Event{"a": 1}, m.Emit(t.Context(), lua.EventStart, "", lua.Event{"a": 1}))
	m.Reload(t.Context())
	m.Close()
}

func TestFailingPluginLeavesTheOthersRunning(t *testing.T) {
	t.Parallel()
	m := luatest.LoadFiles(t, map[string]string{
		"a_broken.lua": "crush.on('x.y', function() end)\nerror('no good')",
		"b_syntax.lua": "local = 1",
		"c_good.lua":   "crush.on('ping.me', function(ev) ev.pong = true end)",
	}, lua.Options{}, nil)

	infos := m.Plugins()
	require.Len(t, infos, 3)
	require.EqualError(t, infos[0].Err, "a_broken.lua:2: no good")
	require.ErrorContains(t, infos[1].Err, `b_syntax.lua:1: syntax error near "="`)
	require.NoError(t, infos[2].Err)
	require.Equal(t, true, m.Emit(t.Context(), "ping.me", "", lua.Event{})["pong"])
	require.False(t, m.HandlesEvent("x.y"), "a plugin that failed must leave nothing behind")
}

func TestLaterPluginReplacesOneWithTheSameName(t *testing.T) {
	t.Parallel()
	global, project := t.TempDir(), t.TempDir()
	write(t, global+"/theme.lua", `
		crush.notify("the global file ran")
		crush.on("start", function() crush.notify("global") end)`)
	write(t, project+"/theme.lua", `
		crush.notify("the project's file ran")
		crush.on("start", function() crush.notify("project") end)`)
	ui := &luatest.Fake{}
	m := luatest.Start(t, lua.Options{Files: func() []string {
		return []string{global + "/theme.lua", project + "/theme.lua"}
	}}, ui)
	ui.WaitMessages(t, "the project's file ran", "project")
	require.Len(t, m.Plugins(), 1)
	require.Equal(t, project+"/theme.lua", m.Plugins()[0].File)
}

func TestInitFileIsNamedAfterItsFolder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/clock/init.lua", `require("face").show()`)
	write(t, dir+"/clock/face.lua", `return { show = function() crush.on("clock.name", function(ev) ev.name = crush.plugin.name end) end }`)
	m, _ := loadFile(t, dir+"/clock/init.lua")
	require.NoError(t, m.Plugins()[0].Err)
	require.Equal(t, "clock", m.Emit(t.Context(), "clock.name", "", lua.Event{})["name"])
}

// A handler that waits must hold up neither the plugin's other handlers nor
// its views, whatever Lua construct it waits in.
func TestWaitingLetsOtherHandlersRun(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local released = false
		crush.on("slow.one", function(ev)
			local ok, err = pcall(function()
				while not released do crush.sleep(0.001) end
				error("after waiting")
			end)
			local co = coroutine.wrap(function(n) crush.sleep(0.001) coroutine.yield(n + 1) end)
			local list = { 3, 1, 2 }
			table.sort(list, function(a, b) crush.sleep(0.001) return a < b end)
			ev.result = { ok, err, co(41), table.concat(list), (("ab"):gsub("%w", function(c) crush.sleep(0.001) return c:upper() end)) }
		end)
		crush.on("quick.one", function() released = true end)
	`)
	done := make(chan lua.Event)
	go func() { done <- m.Emit(context.Background(), "slow.one", "", lua.Event{}) }()
	time.Sleep(20 * time.Millisecond)
	m.Emit(t.Context(), "quick.one", "", lua.Event{})
	select {
	case ev := <-done:
		require.Equal(t, []any{false, "test.lua:6: after waiting", 42.0, "123", "AB"}, ev["result"])
	case <-time.After(30 * time.Second):
		t.Fatal("the waiting handler never went on")
	}
}

func TestRunawayHandlerStopsWithItsContext(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("run.away", function() while true do end end)
		crush.on("run.on", function() crush.notify("still here") end)
	`)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	m.Emit(ctx, "run.away", "", lua.Event{})
	m.Emit(t.Context(), "run.on", "", lua.Event{})
	ui.WaitMessages(t, "test: the run.away handler failed: it took too long and was stopped", "still here")
}

// Nothing cancels a timer, so an endless loop in one must end by itself.
func TestEndlessLoopIsStopped(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/loop.lua"
	write(t, file, `
		crush.on("start", function() while true do pcall(function() while true do end end) end end)
		crush.on("work.long", function(ev)
			-- Waiting does not count, however long all of it takes.
			for _ = 1, 20 do crush.sleep(0.05) end
			ev.done = true
		end)`)
	ui := &luatest.Fake{}
	m := lua.NewManager(lua.Options{Files: func() []string { return []string{file} }, Interactive: true})
	m.SetBusyLimit(500 * time.Millisecond)
	m.Load(t.Context())
	t.Cleanup(m.Close)
	m.AttachUI(ui)
	m.Start()
	ui.WaitMessages(t, "loop: the start handler failed: it ran for too long without a pause and was stopped")
	require.Equal(t, true, m.Emit(t.Context(), "work.long", "", lua.Event{})["done"])
}

func TestCanceledCallDoesNotWaitForABusyPlugin(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.on("busy.now", function() while true do end end)
		crush.on("quick.one", function() end)
	`)
	busy, stop := context.WithCancel(t.Context())
	defer stop()
	go m.Emit(busy, "busy.now", "", lua.Event{})
	time.Sleep(20 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	m.Emit(ctx, "quick.one", "", lua.Event{})
	require.Less(t, time.Since(start), 8*time.Second)
}

func TestDeepRecursionIsAnError(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.on("go.deep", function(ev)
			local function depth(n) if n == 0 then return 0 end return 1 + depth(n - 1) end
			ev.fine = depth(1500)
			local function forever() return 1 + forever() end
			ev.ok = pcall(forever)
			ev.after = depth(1500)
		end)
	`)
	ev := m.Emit(t.Context(), "go.deep", "", lua.Event{})
	require.Equal(t, lua.Event{"fine": 1500.0, "ok": false, "after": 1500.0}, ev)
}

func TestMessagesKeepTheirOrder(t *testing.T) {
	t.Parallel()
	_, ui := load(t, `for i = 1, 20 do crush.notify("message " .. i) end`)
	var want []string
	for i := range 20 {
		want = append(want, fmt.Sprintf("message %d", i+1))
	}
	ui.WaitMessages(t, want...)
}

// What a loop says must not keep the UI busy long after it.
func TestOnlyTheLastMessagesWait(t *testing.T) {
	t.Parallel()
	shown := make(chan struct{})
	ui := &luatest.Fake{Answer: func(any) (any, error) { <-shown; return nil, nil }}
	luatest.Load(t, `for i = 1, 1000 do crush.notify(i) end`, ui)
	close(shown)
	require.Eventually(t, func() bool { return strings.HasSuffix(strings.Join(ui.Messages(), " "), " 1000") }, 30*time.Second, time.Millisecond)
	// The first was on its way already.
	require.LessOrEqual(t, len(ui.Messages()), 101)
}

// Handlers that send the event they are for would never come to an end.
func TestEmitsWithinEachOther(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("count.up", function(ev)
			if ev.n < 10 then ev.n = crush.emit("count.up", { n = ev.n + 1 }).n end
		end)
		for _ = 1, 2 do
			crush.on("go.round", function() crush.emit("go.round") end)
		end`)
	require.Equal(t, 10.0, m.Emit(t.Context(), "count.up", "", lua.Event{"n": 0})["n"])
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	m.Emit(ctx, "go.round", "", lua.Event{})
	require.NoError(t, ctx.Err())
	ui.WaitMessages(t, "test: the go.round handler failed: test.lua:6: too many calls of crush.emit within each other; a handler must not send an event that leads back to it")
}

func TestSessionChange(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.on("session_change", function(ev) crush.notify(ev.previous .. ">" .. ev.session) end)`)
	require.Empty(t, m.Session())
	m.SetSession("a")
	m.SetSession("a")
	m.SetSession("b")
	require.Equal(t, "b", m.Session())
	ui.WaitMessages(t, ">a", "a>b")
}

// Not all of Lua's library can be interrupted. Whoever waits for a plugin that
// is stuck in there has to get away from it, above all the user who quits.
func TestStuckPluginIsLeftBehind(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/bad.lua", `
		crush.on("get.stuck", function(ev) ev.late = true stuck() end)
		crush.on("stop", function() stuck() end)`)
	write(t, dir+"/good.lua", `crush.on("say.hi", function(ev) ev.hi = true end)`)
	m := luatest.Start(t, lua.Options{Files: func() []string {
		return []string{dir + "/bad.lua", dir + "/good.lua"}
	}}, &luatest.Fake{})
	until := make(chan struct{})
	defer close(until)
	m.AddStuck("bad", until)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	require.Equal(t, lua.Event{}, m.Emit(ctx, "get.stuck", "", lua.Event{}))
	require.Less(t, time.Since(start), 8*time.Second)
	require.Equal(t, true, m.Emit(t.Context(), "say.hi", "", lua.Event{})["hi"])

	start = time.Now()
	m.Close()
	require.Less(t, time.Since(start), 30*time.Second)
}

func TestFilesThatAreNotLua(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		"local a = 1\nlocal b = = 2":       `test.lua:2: syntax error near "="`,
		"local a = 1\nlocal b = a | 2":     `test.lua:2: invalid token near "|"`,
		"crush.on('start', function()\n\n": "test.lua ends too early: an end or a closing bracket is missing",
	} {
		file := t.TempDir() + "/test.lua"
		write(t, file, source)
		m := luatest.Start(t, lua.Options{Files: func() []string { return []string{file} }}, &luatest.Fake{})
		require.EqualError(t, m.Plugins()[0].Err, want)
	}
}

// Nothing can end some functions of Lua's library. A plugin that hangs in one
// is given up on, so that nobody waits for it anymore. A new instance takes its
// place, unless that hangs soon as well.
func TestStuckPluginIsTurnedOff(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("tool.check", function(ev)
			if ev.command == "stick" then stuck() end
			ev.denied = true
		end)`)
	until := make(chan struct{})
	t.Cleanup(func() { close(until) })
	m.SetBusyLimit(500 * time.Millisecond)
	denied := func(command string) bool {
		var ev lua.Event
		within(t, func() { ev = m.Emit(context.Background(), "tool.check", "", lua.Event{"command": command}) })
		return ev["denied"] == true
	}
	hang := func(message string) {
		t.Helper()
		m.AddStuck("test", until)
		require.True(t, denied("ls"))
		require.False(t, denied("stick"))
		require.Eventually(t, func() bool { return slices.Contains(ui.Messages(), message) }, 30*time.Second, time.Millisecond)
	}

	hang("Plugin test hung, so Crush loaded it again")
	require.Eventually(t, func() bool { return denied("ls") }, 30*time.Second, time.Millisecond)
	require.NoError(t, m.Plugins()[0].Err)

	hang("Plugin test hung again, so Crush turned it off. Load it again in Plugins")
	require.Eventually(t, func() bool { return !m.HandlesEvent("tool.check") }, 30*time.Second, time.Millisecond)
	require.Error(t, m.Plugins()[0].Err)
	require.False(t, denied("ls"))

	m.Reload(t.Context())
	require.NoError(t, m.Plugins()[0].Err)
	require.True(t, denied("ls"))
	within(t, m.Close)
}

func TestPostedEventsKeepTheirOrder(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local seen = {}
		crush.on("number.next", function(ev) seen[#seen + 1] = ev.n end)
		crush.on("number.all", function(ev) ev.seen = seen end)
	`)
	var want []any
	for i := range 50 {
		m.Post("number.next", "", lua.Event{"n": i})
		want = append(want, float64(i))
	}
	require.EventuallyWithT(t, func(c *collect) {
		require.Equal(c, want, m.Emit(t.Context(), "number.all", "", lua.Event{})["seen"])
	}, 30*time.Second, 5*time.Millisecond)
}

func TestPostLatestSkipsWhatAPluginMissed(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local seen, last = 0, nil
		crush.on("tick.tock", function(ev)
			local stop = os.clock() + 0.02
			while os.clock() < stop do end
			seen, last = seen + 1, ev.n
		end)
		crush.on("tick.count", function(ev) ev.seen, ev.last = seen, last end)
	`)
	for i := range 200 {
		m.PostLatest("same", "tick.tock", "", lua.Event{"n": i})
	}
	require.EventuallyWithT(t, func(c *collect) {
		require.Equal(c, 199.0, m.Emit(t.Context(), "tick.count", "", lua.Event{})["last"])
	}, 30*time.Second, 5*time.Millisecond)
	require.Less(t, m.Emit(t.Context(), "tick.count", "", lua.Event{})["seen"], 20.0)
}

func TestTimers(t *testing.T) {
	t.Parallel()
	_, ui := load(t, `
		crush.after(0.01, function() crush.notify("after") end)
		local n, timer = 0, nil
		timer = crush.every(0.01, function()
			n = n + 1
			crush.notify("every " .. n)
			if n == 3 then timer.remove() end
		end)
		local gone = crush.after(0.01, function() crush.notify("removed") end)
		gone.remove()
		crush.spawn(function() crush.sleep(0.01) crush.notify("spawned") end)
	`)
	want := []string{"after", "every 1", "every 2", "every 3", "spawned"}
	require.Eventually(t, func() bool { return len(ui.Messages()) == len(want) }, 30*time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	require.ElementsMatch(t, want, ui.Messages())
}

func TestStopASpawnedFunction(t *testing.T) {
	t.Parallel()
	_, ui := load(t, `
		local asleep = crush.spawn(function() pcall(crush.sleep, 600) crush.notify("it went on") end)
		local waiting = crush.spawn(function() crush.notify("it was never to start") end)
		waiting.stop()
		crush.on("start", function()
			crush.sleep(0.02)
			asleep.stop()
			asleep.stop()
			local over
			local done = crush.spawn(function() crush.notify("done") over = true end)
			while not over do crush.sleep(0.001) end
			done.stop()
			crush.notify("stopped")
		end)
	`)
	ui.WaitMessages(t, "done", "stopped")
}

// Timers that come due while the plugin is busy each keep their own place.
func TestTimersDoNotReplaceEachOther(t *testing.T) {
	t.Parallel()
	_, ui := load(t, `
		crush.spawn(function()
			local stop = os.clock() + 0.1
			while os.clock() < stop do end
		end)
		for i = 1, 3 do crush.after(0.01, function() crush.notify("timer " .. i) end) end
	`)
	require.Eventually(t, func() bool { return len(ui.Messages()) == 3 }, 30*time.Second, time.Millisecond)
	require.ElementsMatch(t, []string{"timer 1", "timer 2", "timer 3"}, ui.Messages())
}

func TestReloadStartsOver(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/note.lua"
	write(t, file, `
		crush.on("start", function() crush.notify("one") end)
		crush.on("stop", function() crush.notify("bye one") end)
		crush.every(0.01, function() crush.emit("old.timer") end)`)
	m, ui := loadFile(t, file)
	ui.WaitMessages(t, "one")
	write(t, file, `
		crush.on("start", function() crush.notify("two") end)
		crush.on("old.timer", function() crush.notify("the old plugin still runs") end)`)
	m.Reload(t.Context())
	ui.WaitMessages(t, "one", "bye one", "two")
	time.Sleep(50 * time.Millisecond)
	ui.WaitMessages(t, "one", "bye one", "two")
}

func TestLibraryKeepsAwayFromTheTerminal(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.on("lib.check", function(ev)
			io.write("must not reach the screen")
			io.stdout:write("nor this")
			print("nor this", { }, nil)
			ev.exit = { pcall(os.exit) }
			ev.home = os.getenv("PLUGIN_TEST")
			ev.missing = tostring(os.getenv("PLUGIN_TEST_MISSING"))
		end)
	`)
	ev := m.Emit(t.Context(), "lib.check", "", lua.Event{})
	require.Equal(t, "nil", ev["missing"])
	require.Contains(t, ev["exit"].([]any)[1], "crush.quit()")
}

func TestErrorsNameWhatIsWrong(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.on("starts", print)`:                          `there is no event "starts" (did you mean "start"?)`,
		`crush.on("start:bash", print)`:                      `start events can't be narrowed with ":"`,
		`crush.on("start")`:                                  `function expected`,
		`crush.emit("done")`:                                 `needs a dot, such as "test.done"`,
		`crush.notify("x", { color = "red" })`:               `unknown field "color"; the fields are desktop, level and seconds`,
		`crush.notify("x", "loud")`:                          `there is no level "loud"`,
		`local t = {} t.t = t crush.emit("a.b", t)`:          `nests too deeply or contains itself`,
		`crush.emit("a.b", { f = print })`:                   `can't use a function as a value`,
		`crush.on("a.b", function(ev) end) crush.notfy("x")`: `test.lua:1: there is no crush.notfy (did you mean "notify"?)`,
		`crush.log.loud("x")`:                                `there is no crush.log.loud; there is debug, error, info and warn`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}
}

func TestUIRequestsWithoutAUI(t *testing.T) {
	t.Parallel()
	// Nobody could answer a question. But a message goes to the host, which on
	// a server has clients to show it, even one from before the host was there.
	fake := &luatest.Fake{NoUI: true}
	m := luatest.Load(t, `
		crush.notify("loading")
		crush.on("start", function() crush.notify("hello") end)
		crush.on("a.b", function(ev) ev.interactive, ev.sure = crush.interactive, tostring(crush.ui.confirm("Sure?")) end)`, fake)
	require.Equal(t, lua.Event{"interactive": false, "sure": "nil"}, m.Emit(t.Context(), "a.b", "", lua.Event{}))
	fake.WaitMessages(t, "loading", "hello")
	require.Len(t, fake.Requests(), 2)
}

// Everything at once: events from many goroutines, handlers that wait, call
// each other's plugins and fail, views, and reloads in between.
func TestReloadUnderLoad(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"one", "two"} {
		write(t, dir+"/"+name+".lua", `
			local n = 0
			crush.every(0.01, function() n = n + 1 end)
			crush.on("load.ping", function(ev)
				if ev.depth < 3 then
					crush.sleep(0.001)
					ev.depth = crush.emit("load.ping", { depth = ev.depth + 1 }).depth
				end
				if ev.fail then error("on purpose") end
			end)
			crush.on("stop", function() crush.sleep(0.001) end)`)
	}
	m := luatest.Start(t, lua.Options{Files: func() []string {
		return []string{dir + "/one.lua", dir + "/two.lua"}
	}}, &luatest.Fake{})

	ctx, stop := context.WithTimeout(t.Context(), 700*time.Millisecond)
	defer stop()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for ctx.Err() == nil {
				m.Emit(ctx, "load.ping", "", lua.Event{"depth": 0, "fail": i == 0})
				m.Post("load.ping", "", lua.Event{"depth": 2})
				m.PostLatest("key", "load.ping", "", lua.Event{"depth": 3})
			}
		})
	}
	wg.Go(func() {
		for ctx.Err() == nil {
			if view, err := m.NewTestView("one", `function(w) return tostring(w) end`); err == nil {
				view.Node(10, 1)
				view.Invalidate()
			}
		}
	})
	for ctx.Err() == nil {
		m.Reload(t.Context())
		time.Sleep(20 * time.Millisecond)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("deadlock")
	}
	m.Reload(t.Context())
	require.Equal(t, 3.0, m.Emit(t.Context(), "load.ping", "", lua.Event{"depth": 0})["depth"])
}

// logBuffer is a log that can be read while others write to it.
type logBuffer struct {
	mu  sync.Mutex
	log strings.Builder
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.log.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.log.String()
}

// Crush opens its log after the plugins have loaded, so what they print until
// then has to wait for it, that of a plugin that fails included. This changes
// the process's log, so it is not parallel.
func TestEarlyPrintsReachTheLog(t *testing.T) {
	file := t.TempDir() + "/early.lua"
	write(t, file, `print("first", 1) crush.log.warn("second") error("oops")`)
	m := lua.NewManager(lua.Options{Files: func() []string { return []string{file} }})
	m.Load(t.Context())
	t.Cleanup(m.Close)

	log := &logBuffer{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	m.Start()
	require.Regexp(t, `(?s)level=INFO msg="Plugin log" plugin=early message="first\\t1".*level=WARN msg="Plugin log" plugin=early message=second.*level=ERROR msg="Failed to load plugin" plugin=early .*oops`, log.String())
}
