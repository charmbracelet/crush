package lua_test

import (
	"context"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// within fails the test if fn takes longer than anything should.
func within(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(waitFor):
		t.Fatal("it hangs")
	}
}

// The agent must get its answer from a plugin that is reloaded while it is
// thinking, and the reload must not wait for that.
func TestReloadLetsRunningCallsFinish(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/guard.lua"
	write(t, file, `
		local decided = false
		crush.on("tool.check", function(ev)
			crush.notify("checking")
			while not decided do crush.sleep(0.001) end
			ev.by = "old"
			crush.command("leftover", print)
		end)
		crush.on("stop", function() crush.after(0.01, print) decided = true end)`)
	m, ui := loadFile(t, file)
	answer := make(chan lua.Event, 1)
	go func() { answer <- m.Emit(context.Background(), "tool.check", "", lua.Event{}) }()
	ui.WaitMessages(t, "checking")

	write(t, file, `crush.on("tool.check", function(ev) ev.by = "new" end)`)
	within(t, func() { m.Reload(t.Context()) })
	require.Equal(t, "new", m.Emit(t.Context(), "tool.check", "", lua.Event{})["by"])
	within(t, func() { require.Equal(t, "old", (<-answer)["by"]) })
	require.Empty(t, m.Commands(), "code that outlives its plugin must not add anything")
}

// A command that such a call runs is part of it.
func TestReloadLetsRunningCommandsFinish(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("run.it", function(ev)
			crush.notify("running")
			ev.out = crush.sh("sleep 0.3; echo done").stdout
		end)`)
	answer := make(chan lua.Event, 1)
	go func() { answer <- m.Emit(context.Background(), "run.it", "", lua.Event{}) }()
	ui.WaitMessages(t, "running")
	within(t, func() { m.Reload(t.Context()) })
	within(t, func() { require.Equal(t, "done", (<-answer)["out"]) })
}

func TestSettleWaitsForAReload(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.notify("loading") crush.sleep(1) crush.command("a", print)`)
	m.Settle(t.Context())
	go m.Reload(context.Background())
	ui.WaitMessages(t, "loading", "loading")
	require.Empty(t, m.Commands())
	m.Settle(t.Context())
	require.Equal(t, []string{"a"}, names(m.Commands()))
}

// Who reads what plugins add finds all of it, however close a reload is.
func TestSteady(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/go", "")
	write(t, dir+"/a.lua", `
		crush.notify("loading")
		while not crush.fs.stat(crush.plugin.dir .. "/go") do crush.sleep(0.001) end
		crush.command("a", function() end)`)
	m, ui := loadFile(t, dir+"/a.lua")
	require.NoError(t, os.Remove(dir+"/go"))
	reloaded := make(chan struct{})
	m.Steady(func() {
		go func() {
			defer close(reloaded)
			m.Reload(context.Background())
		}()
		for range 50 {
			require.Equal(t, []string{"a"}, names(m.Commands()))
			time.Sleep(tick)
		}
	})
	ui.WaitMessages(t, "loading", "loading")
	m.Steady(func() { t.Error("read what is only there in part") })
	write(t, dir+"/go", "")
	<-reloaded
	read := false
	m.Steady(func() { read = true })
	require.True(t, read)

	read = false
	(*lua.Manager)(nil).Steady(func() { read = true })
	require.True(t, read, "there is nothing to wait for without plugins")
}

// Code that a reload waits for must not wait for the reload.
func TestSettleDuringAStop(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	var m *lua.Manager
	settled := make(chan bool, 1)
	host := hostFunc(func(ctx context.Context, _ any) (any, error) {
		m.Settle(ctx)
		settled <- m.Reloading()
		return "", nil
	})
	m = luatest.Load(t, `crush.on("stop", function() crush.llm("bye") end)`, ui)
	m.AttachHost(host)
	within(t, func() { m.Reload(t.Context()) })
	require.True(t, <-settled)
}

// Whoever misses something can wait for the start handlers, but not for those
// of a plugin that is gone.
func TestAwaitStart(t *testing.T) {
	t.Parallel()
	(*lua.Manager)(nil).AwaitStart(t.Context())
	m, _ := load(t, `
		crush.on("start", function() crush.sleep(0.05) crush.command("late", print) end)
		crush.on("start", function() crush.sleep(0.01) error("no") end)`)
	m.AwaitStart(t.Context())
	require.Equal(t, []string{"late"}, names(m.Commands()))
	within(t, func() { m.AwaitStart(t.Context()) })

	m, ui := load(t, `crush.on("start", function() crush.notify("starting") while true do crush.sleep(1) end end)`)
	ui.WaitMessages(t, "starting")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	within(t, func() { m.AwaitStart(ctx) })
	require.Error(t, ctx.Err())
	time.AfterFunc(20*time.Millisecond, m.Close)
	within(t, func() { m.AwaitStart(context.Background()) })
}

// What happens during a reload is for the new plugins, or a tool call could
// slip past one that guards it.
func TestReloadHoldsBackEvents(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/guard.lua"
	source := `
		crush.on("tool.check", function(ev) ev.version = VERSION end)
		crush.on("turn.end", function(ev) crush.notify(VERSION .. " heard " .. ev.n) end)
		crush.on("start", function() crush.notify(VERSION .. " starts") end)
		local function always() return true end
		crush.command("run", { when = always, run = function() crush.notify(VERSION .. " runs") end })
		crush.key("f5", { when = always, run = function() crush.notify(VERSION .. " pressed") end })`
	write(t, file, `VERSION = "old" `+source)
	m, ui := loadFile(t, file)
	ui.WaitMessages(t, "old starts")

	var changes atomic.Int32
	m.OnChange(func() { changes.Add(1) })
	write(t, file, `
		VERSION = "new"
		crush.emit("tool.check")
		crush.notify("loading")
		crush.sleep(1)`+source)
	reloaded := make(chan struct{})
	go func() {
		defer close(reloaded)
		m.Reload(context.Background())
	}()
	ui.WaitMessages(t, "old starts", "loading")
	require.True(t, m.Reloading())
	require.True(t, m.HandlesEvent("tool.check"))
	m.Post("turn.end", "", lua.Event{"n": 1})
	m.RunCommand("run", "", nil)
	m.PressKey("f5")
	require.Equal(t, "new", m.Emit(t.Context(), "tool.check", "", lua.Event{})["version"])
	require.False(t, m.Reloading())
	ui.WaitMessages(t, "old starts", "loading", "new starts", "new heard 1", "new runs", "new pressed")
	<-reloaded
	require.EqualValues(t, 1, changes.Load(), "one reload is one change")

	// Whoever fired an event can give up on it.
	ctx, cancel := context.WithCancel(t.Context())
	go m.Reload(context.Background())
	require.Eventually(t, m.Reloading, waitFor, tick)
	cancel()
	within(t, func() { require.Empty(t, m.Emit(ctx, "tool.check", "", lua.Event{})) })
}

// What happens right after a reload must not overtake what waited for its end.
func TestReloadKeepsEventsInOrder(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/order.lua"
	write(t, file, `
		local seen = {}
		crush.on("number.next", function(ev) table.insert(seen, ev.n) end)
		crush.on("number.all", function(ev) ev.seen = seen end)`)
	loading := func() {}
	m := luatest.Start(t, lua.Options{Files: func() []string {
		loading()
		return []string{file}
	}}, nil)
	for range 20 {
		var want []any
		post := func() {
			m.Post("number.next", "", lua.Event{"n": len(want)})
			want = append(want, float64(len(want)))
		}
		posted := make(chan struct{})
		loading = func() {
			for range 200 {
				post()
			}
			close(posted)
		}
		go m.Reload(context.Background())
		<-posted
		for m.Reloading() {
			runtime.Gosched()
		}
		post()
		require.Equal(t, want, m.Emit(t.Context(), "number.all", "", lua.Event{})["seen"])
	}
}

func TestPluginsReloadThemselves(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/self.lua"
	write(t, file, `
		local function again()
			pcall(crush.reload)
			crush.notify("must not get here")
		end
		crush.command("again", again)
		crush.on("reload.now", again)
		crush.command("reload", crush.reload)`)
	m, ui := loadFile(t, file)
	m.RunCommand("again", "", nil)
	ui.WaitMessages(t, "Plugins reloaded")
	within(t, func() { m.Emit(t.Context(), "reload.now", "", lua.Event{}) })
	ui.WaitMessages(t, "Plugins reloaded", "Plugins reloaded")
	write(t, file, `crush.command("new", print)`)
	m.RunCommand("reload", "", nil)
	ui.WaitMessages(t, "Plugins reloaded", "Plugins reloaded", "Plugins reloaded")
	require.Equal(t, []string{"new"}, names(m.Commands()))
}

func TestReloadInALoopIsSlow(t *testing.T) {
	t.Parallel()
	begin := time.Now()
	_, ui := load(t, `crush.on("start", function() crush.notify("start") crush.reload() end)`)
	require.Eventually(t, func() bool { return starts(ui) > 0 }, waitFor, tick)
	time.Sleep(500 * time.Millisecond)
	n := starts(ui)
	require.LessOrEqual(t, n, 1+int(time.Since(begin)/time.Second))
}

// starts is how often a plugin has said "start".
func starts(ui *luatest.Fake) (n int) {
	for _, message := range ui.Messages() {
		if message == "start" {
			n++
		}
	}
	return n
}

// Who asks during a reload waits as long, from its end on.
func TestReloadAskedForDuringAReloadIsSlow(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("start", function() crush.notify("start") end)
		crush.on("stop", function() crush.reload() end)`)
	ui.WaitMessages(t, "start")
	time.Sleep(time.Second) // Since the last one, a new one could begin at once.
	begin := time.Now()
	m.Reload(t.Context())
	time.Sleep(500 * time.Millisecond)
	n := starts(ui) - 1
	require.LessOrEqual(t, n, 1+int(time.Since(begin)/time.Second))
}

func TestReloadsAtTheSameTime(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.sleep(0.005) crush.command("a", print) crush.key("f5", print)`)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { m.Reload(context.Background()) })
		wg.Go(func() { m.SetEnabled(context.Background(), "test", true) })
	}
	within(t, wg.Wait)
	require.Len(t, m.Plugins(), 1)
	require.Equal(t, map[string]int{"command": 1, "key": 1}, m.Plugins()[0].Added)
}

func TestSetEnabled(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	source := `
		local name = crush.plugin.name
		crush.on("start", function(ev) crush.notify(name .. " starts " .. tostring(ev.reload)) end)
		crush.on("stop", function() crush.notify(name .. " stops") end)
		crush.command(name, print)`
	m := luatest.LoadFiles(t, map[string]string{"a.lua": source, "b.lua": "crush.sleep(0.001)\n" + source}, lua.Options{}, ui)
	require.Eventually(t, func() bool { return len(ui.Messages()) == 2 }, waitFor, tick)
	before := ui.Messages()

	m.SetEnabled(t.Context(), "a", false)
	want := append(before, "a stops")
	ui.WaitMessages(t, want...)
	infos := m.Plugins()
	require.Len(t, infos, 2)
	require.Equal(t, lua.Info{Name: "a", File: infos[0].File, Disabled: true, Added: map[string]int{}}, infos[0])
	require.Equal(t, map[string]int{"command": 1, "event handler": 2}, infos[1].Added)
	require.Equal(t, []string{"b"}, names(m.Commands()))

	// It stays off when the others are reloaded.
	m.Reload(t.Context())
	want = append(want, "b stops", "b starts true")
	ui.WaitMessages(t, want...)
	require.Equal(t, []string{"b"}, names(m.Commands()))

	m.SetEnabled(t.Context(), "a", true)
	ui.WaitMessages(t, append(want, "a starts true")...)
	require.Equal(t, []string{"b", "a"}, names(m.Commands()))
	require.False(t, m.Plugins()[0].Disabled)
	m.SetEnabled(t.Context(), "nope", false)
	require.Len(t, m.Plugins(), 2)
}

// A plugin hears of everything that happened before it stops.
func TestStopComesLast(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("turn.end", function(ev)
			local stop = os.clock() + 0.002
			while os.clock() < stop do end
			crush.notify("turn " .. ev.n)
		end)
		crush.on("stop", function() crush.sleep(0.01) crush.notify("stop") end)`)
	for i := range 3 {
		m.Post("turn.end", "", lua.Event{"n": i})
	}
	m.Close()
	ui.WaitMessages(t, "turn 0", "turn 1", "turn 2", "stop")
}

func TestCloseDoesNotWaitForPlugins(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/stuck.lua"
	write(t, file, `crush.on("wait.forever", function() crush.notify("waiting") while true do crush.sleep(1) end end)`)
	m, ui := loadFile(t, file)
	canceled := make(chan struct{})
	go func() {
		m.Emit(context.Background(), "wait.forever", "", lua.Event{})
		close(canceled)
	}()
	ui.WaitMessages(t, "waiting")

	// Crush quits while a plugin that never finishes loading is reloaded.
	write(t, file, `crush.notify("loading") crush.command("late", print) while true do crush.sleep(1) end`)
	go m.Reload(context.Background())
	ui.WaitMessages(t, "waiting", "loading")
	within(t, m.Close)

	write(t, file, `crush.command("late", print)`)
	m.Reload(context.Background())
	require.Empty(t, m.Commands(), "nothing loads once Crush is closing")
	require.Empty(t, m.Plugins())
}

func TestFailuresAreShown(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	luatest.LoadFiles(t, map[string]string{"a.lua": `error("no good")`, "b.lua": ``}, lua.Options{}, ui)
	ui.WaitMessages(t, `Plugin a did not load, see Plugins in the palette: a.lua:1: no good`)
	require.Equal(t, lua.LevelError, ui.Requests()[0].(lua.Notify).Level)

	ui = &luatest.Fake{}
	luatest.LoadFiles(t, map[string]string{"a.lua": `error("no good")`, "b.lua": `x =`, "c.lua": `x()`}, lua.Options{}, ui)
	ui.WaitMessages(t, `Plugins a, b and c did not load, see Plugins in the palette`)

	// The clients of a server hear of it when they connect, and right away if
	// it happens after that.
	host := &luatest.Fake{NoUI: true}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": `error("no good")`}, lua.Options{}, host)
	n, failed := m.Failure()
	require.True(t, failed)
	require.Equal(t, "Plugin a did not load, see crush plugin check: a.lua:1: no good", n.Text)
	m.Reload(t.Context())
	host.WaitMessages(t, n.Text)

	_, failed = luatest.Load(t, ``, nil).Failure()
	require.False(t, failed)
	_, failed = (*lua.Manager)(nil).Failure()
	require.False(t, failed)
}
