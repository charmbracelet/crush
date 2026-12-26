package lua_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	glua "github.com/yuin/gopher-lua"
)

// inStores returns options that keep stores below dir.
func inStores(dir string) lua.Options {
	return lua.Options{DataDir: filepath.Join(dir, "project"), GlobalDataDir: filepath.Join(dir, "global")}
}

// waitForFile waits until a file has the content want, as JSON.
func waitForFile(t *testing.T, want string, path ...string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *collect) {
		data, err := os.ReadFile(filepath.Join(path...))
		if assert.NoError(c, err) {
			assert.JSONEq(c, want, string(data))
		}
	}, 30*time.Second, 5*time.Millisecond)
}

func TestStoreOutlivesCrush(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	counter := `
		local store = crush.store()
		store.count = (store.count or 0) + 1
		crush.on("test.run", function(ev) ev.count = store.count end)`
	for start := range 3 {
		m, ui := loadIn(t, inStores(dir), counter)
		require.Equal(t, float64(start+1), m.Emit(t.Context(), "test.run", "", lua.Event{})["count"])
		m.Close()
		require.Empty(t, ui.Messages())
	}
	require.Equal(t, "{\n  \"count\": 3\n}\n", read(t, dir, "global", "test.json"))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "global", "test.json"))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode(), "others must not read what a plugin keeps")
	}
}

// A store is a plain table, and everything in it has to come back the way it
// was, including what JSON alone would change.
func TestStoreKeepsTablesAsTheyAre(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, ui := loadIn(t, inStores(dir), `
		local store = crush.store("project")
		table.insert(store, "first")
		table.insert(store, "second")
		store.list = { "a", { b = "c" }, crush.json.null, false }
		store.seen = { [4570] = true, ["4570"] = "text", [1.5] = "half", [-1] = "minus", [true] = "yes" }
		store.mixed = { "one", "two", name = "mixed" }
		store["[1]"] = "looks like a number"
		store[""] = "no name"
		store.bytes = "\0\255"
		store["\255"] = "bytes as a key"
		store.empty = { list = crush.json.array({}), map = {} }
		store.text = "ünï <&>\n"
		store.number = 0.1 + 0.2`)
	m.Close()
	require.Empty(t, ui.Messages())

	m, _ = loadIn(t, inStores(dir), `crush.on("test.run", function(ev)
		local s = crush.store("project")
		assert(#s == 2 and s[1] == "first" and table.concat(s, " ") == "first second")
		assert(#s.list == 4 and s.list[2].b == "c" and s.list[3] == crush.json.null and s.list[4] == false)
		assert(s.seen[4570] == true and s.seen["4570"] == "text" and s.seen[1.5] == "half")
		assert(s.seen[-1] == "minus" and s.seen[true] == "yes")
		assert(#s.mixed == 2 and s.mixed[2] == "two" and s.mixed.name == "mixed")
		assert(s["[1]"] == "looks like a number" and s[""] == "no name")
		assert(s.bytes == "\0\255" and s["\255"] == "bytes as a key")
		assert(crush.json.encode(s.empty) == '{"list":[],"map":{}}')
		assert(s.text == "ünï <&>\n" and s.number == 0.1 + 0.2)
		local n = 0
		for _ in pairs(s) do n = n + 1 end
		ev.keys = n
	end)`)
	require.Equal(t, 12.0, m.Emit(t.Context(), "test.run", "", lua.Event{})["keys"])
}

func TestStoreIsSavedWhilePluginsRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := loadIn(t, inStores(dir), `
		crush.on("test.run", function(ev)
			local store = crush.store("project")
			assert(store == crush.store("project"), "the same table every time")
			store.nested = store.nested or {}
			store.nested.n = ev.n
			if ev.n == 3 then store.nested = nil end
		end)
		crush.on("test.loop", function()
			-- What never returns is saved whenever it waits.
			while true do
				crush.store().ticks = (crush.store().ticks or 0) + 1
				crush.sleep(0.01)
			end
		end)`)
	file := filepath.Join(dir, "project", "test.json")
	m.Emit(t.Context(), "test.run", "", lua.Event{"n": 1})
	waitForFile(t, `{"nested": {"n": 1}}`, file)
	m.Emit(t.Context(), "test.run", "", lua.Event{"n": 2})
	waitForFile(t, `{"nested": {"n": 2}}`, file)
	m.Emit(t.Context(), "test.run", "", lua.Event{"n": 3})
	waitForFile(t, `{}`, file)

	m.Post("test.loop", "", lua.Event{})
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "global", "test.json"))
		return err == nil
	}, 30*time.Second, 5*time.Millisecond)
}

func TestStoreIsWrittenAFewTimesASecondAtMost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := loadIn(t, inStores(dir), `
		local store = crush.store()
		crush.on("test.run", function(ev) store.n = ev.n end)`)
	file := filepath.Join(dir, "global", "test.json")
	writes, last := 0, time.Time{}
	start := time.Now()
	n := 0
	for time.Since(start) < time.Second {
		n++
		m.Emit(t.Context(), "test.run", "", lua.Event{"n": n})
		if info, err := os.Stat(file); err == nil && info.ModTime() != last {
			writes, last = writes+1, info.ModTime()
		}
	}
	require.LessOrEqual(t, writes, 1+int(time.Since(start)/(250*time.Millisecond)))
	m.Close()
	waitForFile(t, `{"n": `+toJSON(t, n)+`}`, file)
	// Nothing new, nothing written.
	before, err := os.Stat(file)
	require.NoError(t, err)
	time.Sleep(300 * time.Millisecond)
	after, err := os.Stat(file)
	require.NoError(t, err)
	require.Equal(t, before.ModTime(), after.ModTime())
}

func TestStoreReportsWhatCannotBeSavedOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, ui := loadIn(t, inStores(dir), `
		local store = crush.store()
		crush.on("test.run", function(ev)
			store.n = ev.n
			store.button = { label = "OK", on_click = print }
			store.odd = { [{}] = "a table as a key", 1 / 0, "fine" }
			-- One more every time is still the same problem.
			store.buttons = store.buttons or {}
			table.insert(store.buttons, { on_click = print })
		end)`)
	file := filepath.Join(dir, "global", "test.json")
	for n := range 3 {
		m.Emit(t.Context(), "test.run", "", lua.Event{"n": n})
		waitForFile(t, `{"n": `+toJSON(t, n)+`, "button": {"label": "OK"}, "odd": {"[2]": "fine"},
			"buttons": `+toJSON(t, make([]struct{}, n+1))+`}`, file)
	}
	ui.WaitMessages(t, "test: saving its store failed: store.button.on_click is a function, which can't be kept on disk (and 2 more like it)")
}

// Tables that refer to each other lead from one to the next in more ways
// than there is time for.
func TestStoreGivesUpOnTablesThatContainThemselves(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, ui := loadIn(t, inStores(dir), `
		local store = crush.store()
		store.map = { rooms = 100 }
		store.item = { name = "lamp" }
		store.held = store.item
		crush.on("test.run", function()
			local rooms = {}
			for i = 1, 100 do rooms[i] = { doors = {} } end
			for i = 1, 100 do
				for _, step in ipairs { 1, 10, -1, -10 } do table.insert(rooms[i].doors, rooms[i + step]) end
			end
			store.map, store.after = rooms, true
		end)`)
	file := filepath.Join(dir, "global", "test.json")
	waitForFile(t, `{"map": {"rooms": 100}, "item": {"name": "lamp"}, "held": {"name": "lamp"}}`, file)
	start := time.Now()
	m.Emit(t.Context(), "test.run", "", lua.Event{})
	// What was saved of it is better than nothing.
	waitForFile(t, `{"map": {"rooms": 100}, "item": {"name": "lamp"}, "held": {"name": "lamp"}, "after": true}`, file)
	require.Less(t, time.Since(start), 30*time.Second)
	require.Eventually(t, func() bool { return len(ui.Messages()) == 1 }, 30*time.Second, 5*time.Millisecond)
	require.Regexp(t, `^test: saving its store failed: store\.map\.[.\w]+ contains itself or nests too deeply, which can't be kept on disk$`, ui.Messages()[0])
}

// Stores are saved outside of a call, where a panic would end Crush.
func TestStoreWithAValueThatGotLost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := loadIn(t, inStores(dir), `
		crush.on("test.run", function()
			local store = crush.store()
			store.fine, store.lost, store[lost()] = true, lost(), true
		end)`)
	m.AddFunction("test", "lost", func(L *glua.LState) int { L.Push(nil); return 1 })
	m.Emit(t.Context(), "test.run", "", lua.Event{})
	waitForFile(t, `{"fine": true}`, dir, "global", "test.json")
}

func TestBrokenStoreIsKeptAside(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/global/test.json", `{"count": 41, `)
	write(t, dir+"/project/test.json", `["not", "a", "table"]`)
	m, ui := loadIn(t, inStores(dir), `
		crush.store().count = (crush.store().count or 0) + 1
		crush.store("project").fine = true`)
	m.Close()
	require.Eventually(t, func() bool { return len(ui.Messages()) == 2 }, 30*time.Second, 5*time.Millisecond)
	require.Contains(t, ui.Messages()[0], "test: reading its store failed: the file is broken (unexpected end of JSON input)")
	require.Contains(t, ui.Messages()[1], "it does not hold an object")
	waitForFile(t, `{"count": 1}`, dir, "global", "test.json")
	waitForFile(t, `{"fine": true}`, dir, "project", "test.json")
	aside, err := filepath.Glob(dir + "/global/test.json.broken-*")
	require.NoError(t, err)
	require.Len(t, aside, 1)
	require.Equal(t, `{"count": 41, `, read(t, aside[0]))
}

// What can't be read must not be overwritten either, not even once it can be:
// the plugin has started without it.
func TestUnreadableStoreIsLeftAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := dir + "/global/test.json"
	require.NoError(t, os.MkdirAll(file, 0o755))
	m, ui := loadIn(t, inStores(dir), `
		local store = crush.store()
		store.list = store.list or {}
		crush.on("test.run", function(ev) table.insert(store.list, ev.item) end)`)
	require.Eventually(t, func() bool { return len(ui.Messages()) == 1 }, 30*time.Second, 5*time.Millisecond)
	require.Contains(t, ui.Messages()[0], "test: reading its store failed")
	require.Contains(t, ui.Messages()[0], "nothing is saved there until the plugin is loaded again")
	require.DirExists(t, file)

	require.NoError(t, os.Remove(file))
	write(t, file, `{"list": [1, 2, 3]}`)
	m.Emit(t.Context(), "test.run", "", lua.Event{"item": 4})
	m.Reload(t.Context())
	require.Equal(t, `{"list": [1, 2, 3]}`, read(t, file))
	m.Emit(t.Context(), "test.run", "", lua.Event{"item": 4})
	waitForFile(t, `{"list": [1, 2, 3, 4]}`, file)
	require.Len(t, ui.Messages(), 1)
}

func TestTwoCrushesShareTheGlobalStore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/global/test.json", `{"shared": 0, "stale": "old", "removed": true}`)
	set := `
		local store = crush.store()
		crush.on("test.run", function(ev) store[ev.key] = ev.value end)`
	one, _ := loadIn(t, inStores(dir), set)
	two, _ := loadIn(t, inStores(dir), set)
	file := filepath.Join(dir, "global", "test.json")

	one.Emit(t.Context(), "test.run", "", lua.Event{"key": "one", "value": 1})
	waitForFile(t, `{"shared": 0, "stale": "old", "removed": true, "one": 1}`, file)
	two.Emit(t.Context(), "test.run", "", lua.Event{"key": "stale", "value": "new"})
	waitForFile(t, `{"shared": 0, "stale": "new", "removed": true, "one": 1}`, file)
	two.Emit(t.Context(), "test.run", "", lua.Event{"key": "removed", "value": nil})
	waitForFile(t, `{"shared": 0, "stale": "new", "one": 1}`, file)
	// The first never saw the changes of the second and must not undo them.
	one.Emit(t.Context(), "test.run", "", lua.Event{"key": "one", "value": 2})
	waitForFile(t, `{"shared": 0, "stale": "new", "one": 2}`, file)

	// Someone who removes the file while Crush runs gets all of it again.
	require.NoError(t, os.Remove(file))
	one.Emit(t.Context(), "test.run", "", lua.Event{"key": "one", "value": 3})
	waitForFile(t, `{"shared": 0, "stale": "old", "removed": true, "one": 3}`, file)
}

func TestSessionStores(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := loadIn(t, inStores(dir), `
		local function count()
			local store = crush.store("session")
			store.n = (store.n or 0) + 1
			return store.n
		end
		crush.on("test.run", function(ev) ev.n = count() end)
		crush.on("turn_end", count)`)
	run := func() any { return m.Emit(t.Context(), "test.run", "", lua.Event{})["n"] }
	m.SetSession("a")
	require.Equal(t, 1.0, run())
	require.Equal(t, 2.0, run())
	m.SetSession("b/../c")
	require.Equal(t, 1.0, run())
	m.SetSession("a")
	require.Equal(t, 3.0, run())
	// What happens in a session counts for that one, wherever the user is.
	m.Emit(t.Context(), lua.EventTurnEnd, "", lua.Event{"session": "b/../c"})
	require.Equal(t, 4.0, run())
	m.Close()
	waitForFile(t, `{"n": 4}`, dir, "project", "test", "a.json")
	waitForFile(t, `{"n": 2}`, dir, "project", "test", "b%2F..%2Fc.json")
	require.NoDirExists(t, dir+"/global")

	m.ForgetSession("a")
	require.NoFileExists(t, dir+"/project/test/a.json")
	require.FileExists(t, dir+"/project/test/b%2F..%2Fc.json")
	m.ForgetSession("never there")
	var none *lua.Manager
	none.ForgetSession("a")
}

// A plugin's file runs before there is a session. The table it gets then
// goes on as the one of the first session.
func TestStoreMovesToTheFirstSession(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	source := `
		local store = crush.store("session")
		store.count = store.count or 0
		store.loaded = true
		crush.on("test.run", function(ev)
			store.count = store.count + 1
			ev.count, ev.same = store.count, store == crush.store("session")
		end)
		crush.on("session_change", function(ev) crush.notify(ev.session .. " has " .. store.count) end)`
	m, ui := loadIn(t, inStores(dir), source)
	require.Equal(t, lua.Event{"count": 1.0, "same": true}, m.Emit(t.Context(), "test.run", "", lua.Event{}))
	m.SetSession("new")
	ui.WaitMessages(t, "new has 1")
	require.Equal(t, lua.Event{"count": 2.0, "same": true}, m.Emit(t.Context(), "test.run", "", lua.Event{}))
	m.SetSession("other")
	ui.WaitMessages(t, "new has 1", "other has 2")
	require.Equal(t, lua.Event{"count": 3.0, "same": false}, m.Emit(t.Context(), "test.run", "", lua.Event{}))
	m.Close()
	waitForFile(t, `{"count": 3, "loaded": true}`, dir, "project", "test", "new.json")

	// Going on with a session, its count beats the 0 the plugin starts with.
	m, ui = loadIn(t, inStores(dir), source)
	m.SetSession("new")
	ui.WaitMessages(t, "new has 3")
	require.Equal(t, lua.Event{"count": 4.0, "same": true}, m.Emit(t.Context(), "test.run", "", lua.Event{}))
}

func TestStoreInAView(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/project/test/a.json", `{"n": 1}`)
	write(t, dir+"/project/test/b.json", `{"n": 2}`)
	m, ui := loadIn(t, inStores(dir), `crush.on("test.run", function(ev) crush.store("session").n = ev.n end)`)
	view, err := m.NewTestView("test", `function() return "n is " .. (crush.store("session").n or "unknown") end`)
	require.NoError(t, err)
	waitForText(t, view, "n is unknown")
	m.SetSession("a")
	waitForText(t, view, "n is 1")
	m.Emit(t.Context(), "test.run", "", lua.Event{"n": 5})
	waitForText(t, view, "n is 5")
	m.SetSession("b")
	waitForText(t, view, "n is 2")
	m.SetSession("")
	waitForText(t, view, "n is unknown")
	require.Empty(t, ui.Messages())
}

func TestStoreWithoutAPlaceLastsAsLongAsTheProcess(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "test.lua")
	write(t, file, `
		crush.store().n = 1
		crush.on("test.run", function(ev) ev.n = crush.store().n end)`)
	ui := &luatest.Fake{}
	m := luatest.Start(t, lua.Options{Files: func() []string { return []string{file} }}, ui)
	require.Equal(t, 1.0, m.Emit(t.Context(), "test.run", "", lua.Event{})["n"])
	m.Close()
	require.Empty(t, ui.Messages())
}

func TestStoreSurvivesAReload(t *testing.T) {
	t.Parallel()
	m, ui := loadIn(t, inStores(t.TempDir()), `
		local store = crush.store()
		store.loads = (store.loads or 0) + 1
		crush.on("start", function() crush.notify("load " .. store.loads .. " after " .. tostring(store.last)) end)
		crush.on("stop", function() store.last = store.loads end)`)
	ui.WaitMessages(t, "load 1 after nil")
	m.Reload(t.Context())
	ui.WaitMessages(t, "load 1 after nil", "load 2 after 1")
}

// Nobody waits for a plugin that is stuck, but if it goes on after all, what
// it kept is not lost.
func TestStoreOfAStuckPluginIsSavedLater(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{"test.lua": `
		crush.on("get.stuck", function()
			crush.store().kept = true
			crush.notify("stuck")
			stuck()
		end)`}, lua.Options{GlobalDataDir: dir}, ui)
	until := make(chan struct{})
	m.AddStuck("test", until)
	ctx, cancel := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() {
		defer close(left)
		m.Emit(ctx, "get.stuck", "", lua.Event{})
	}()
	ui.WaitMessages(t, "stuck")
	cancel()
	<-left

	start := time.Now()
	m.Close()
	require.Less(t, time.Since(start), 30*time.Second)
	require.NoFileExists(t, filepath.Join(dir, "test.json"))
	close(until)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "test.json"))
		return err == nil
	}, 30*time.Second, time.Millisecond)
}
