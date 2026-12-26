package lua_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/require"
)

func TestShell(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir+"/sub/file.txt", "in sub")
	result := func(code int, stdout, stderr string) map[string]any {
		return map[string]any{"ok": code == 0, "code": float64(code), "stdout": stdout, "stderr": stderr}
	}
	for source, want := range map[string]map[string]any{
		`crush.sh("echo out; echo err >&2")`:                           result(0, "out", "err"),
		`crush.sh("printf 'a\n\nb\n\n'")`:                              result(0, "a\n\nb", ""),
		`crush.sh("echo half; exit 3")`:                                result(3, "half", ""),
		`crush.sh("")`:                                                 result(0, "", ""),
		`crush.sh("cat file.txt", { cwd = "sub" })`:                    result(0, "in sub", ""),
		`crush.sh("cat", { stdin = "a\0b" })`:                          result(0, "a\x00b", ""),
		`crush.sh("cat")`:                                              result(0, "", ""),
		`crush.sh('echo "$TEXT $N"', { env = { TEXT="'; $x", N=2 } })`: result(0, "'; $x 2", ""),
		`crush.sh("true", { timeout = math.huge })`:                    result(0, "", ""),
		`crush.sh("true", { on_output = print })`:                      result(0, "", ""),
		// Not a crash of the plugin but a failure like any other.
		`crush.sh("echo 'open")`: result(1, "", "could not parse command: 1:6: reached EOF without closing quote `'`"),
	} {
		require.Equal(t, want, eval(t, dir, "ev.result = "+source)["result"], source)
	}
	gone := eval(t, dir, `ev.result = crush.sh("pwd", { cwd = "gone" })`)["result"].(map[string]any)
	require.Equal(t, false, gone["ok"])
	require.Contains(t, gone["stderr"], filepath.Join(dir, "gone"))
}

func TestShellEnvironment(t *testing.T) {
	t.Parallel()
	m, _ := loadIn(t, lua.Options{
		Env: func() []string {
			return []string{"PATH=" + os.Getenv("PATH"), "A=config", "B=config", "CRUSH_PROMPT_SCOPE=stale"}
		},
		ShellEnv: func() []string { return []string{"CRUSH_PROMPT_SCOPE=app"} },
	}, `crush.on("test.run", function(ev)
		ev.out = crush.sh('echo "$A $B $CRUSH $CRUSH_PROMPT_SCOPE"', { env = { B = "plugin" } }).stdout
	end)`)
	require.Equal(t, "config plugin 1 app", m.Emit(t.Context(), "test.run", "", lua.Event{})["out"])
}

func TestShellOutputIsCapped(t *testing.T) {
	t.Parallel()
	ev := eval(t, t.TempDir(), `
		local size = 0
		ev.out = crush.sh("i=0; while [ $i -lt 30 ]; do echo \"$BLOCK\"; i=$((i+1)); done; echo end", {
			env = { BLOCK = ("x"):rep(100000) },
			on_output = function(chunk) size = size + #chunk end,
		}).stdout
		ev.size = size`)
	out := ev["out"].(string)
	require.Contains(t, out, "bytes truncated")
	require.True(t, strings.HasSuffix(out, "\nend"))
	require.Less(t, len(out), 2<<20)
	require.Positive(t, ev["size"])
}

func TestShellHandsOutputOnAsItComes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// The command goes on once the plugin has seen the first line, and the
	// function is never called while it is still waiting.
	ev := eval(t, dir, `
		local seen, running = {}, false
		local r = crush.sh("echo one; while [ ! -e go ]; do sleep 0.01; done; echo two; echo three >&2", {
			on_output = function(chunk)
				assert(not running, "called while it runs")
				running = true
				seen[#seen + 1] = chunk
				crush.fs.write("go", "")
				crush.sleep(0.05)
				running = false
			end,
		})
		ev.first, ev.all, ev.ok = seen[1], table.concat(seen), r.ok`)
	require.Equal(t, "one\n", ev["first"])
	require.Equal(t, "one\ntwo\nthree\n", ev["all"])
	require.Equal(t, true, ev["ok"])
}

func TestShellEndsWhenItsOutputFunctionFails(t *testing.T) {
	t.Parallel()
	start := time.Now()
	ev := eval(t, t.TempDir(), `ev.result = { pcall(crush.sh, "echo x; sleep 60", { on_output = function() error("seen enough") end }) }`)
	require.Equal(t, []any{false, "test.lua:1: seen enough"}, ev["result"])
	require.Less(t, time.Since(start), 30*time.Second)
}

func TestShellTimeout(t *testing.T) {
	t.Parallel()
	needsUnix(t)
	dir := t.TempDir()
	ev := eval(t, dir, `
		ev.result = crush.sh("echo before; sh -c 'echo $$ > pid; exec sleep 60'; echo after", { timeout = 1.5, env = { LC_ALL = "C" } })`)
	require.Equal(t, map[string]any{
		"ok": false, "code": 124.0, "stdout": "before",
		"stderr": "the command was stopped because it took longer than 1.5s",
	}, ev["result"])
	requireEnded(t, dir)
}

// Crush may exit right after the plugins are closed, so by then their
// commands have to be gone, those that ignore an interrupt included.
func TestShellDiesWithThePlugin(t *testing.T) {
	t.Parallel()
	needsUnix(t)
	dir := t.TempDir()
	m, ui := loadIn(t, lua.Options{WorkingDir: dir}, `crush.spawn(function()
		pcall(crush.sh, "sh -c 'trap \"\" INT; echo $$ > pid; while :; do sleep 0.1; done'")
		crush.notify("still running")
	end)`)
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(dir, "pid"))
		return err == nil && len(data) > 0
	}, 30*time.Second, 5*time.Millisecond)
	m.Close()
	requireEnded(t, dir)
	require.Empty(t, ui.Messages())
}

// needsUnix skips a test that needs what only Unix has, such as sh or pipes
// with a name.
func needsUnix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a Unix system")
	}
}

// requireEnded fails unless the process whose ID is in dir/pid has ended.
func requireEnded(t *testing.T, dir string) {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(read(t, dir, "pid")))
	require.NoError(t, err)
	process, err := os.FindProcess(pid)
	require.NoError(t, err)
	require.Error(t, process.Signal(syscall.Signal(0)), "the command still runs")
}

func TestShellCommandsRunSideBySide(t *testing.T) {
	t.Parallel()
	m, _ := loadIn(t, lua.Options{WorkingDir: t.TempDir()}, `
		crush.on("first.one", function(ev) ev.ok = crush.sh("while [ ! -e go ]; do sleep 0.01; done", { timeout = 20 }).ok end)
		crush.on("second.one", function() crush.sh("echo > go") end)
	`)
	first := make(chan lua.Event)
	go func() { first <- m.Emit(t.Context(), "first.one", "", lua.Event{}) }()
	time.Sleep(20 * time.Millisecond)
	m.Emit(t.Context(), "second.one", "", lua.Event{})
	require.Equal(t, true, (<-first)["ok"])
}

// The obvious way to keep something fresh is crush.sh in crush.every. A
// command that takes longer than that must not be started over and over.
func TestSlowTicksDoNotPileUp(t *testing.T) {
	t.Parallel()
	_, ui := loadIn(t, lua.Options{WorkingDir: t.TempDir()}, `
		local running, ticks = 0, 0
		crush.every(0.01, function()
			running = running + 1
			assert(running == 1, "a tick started before the last one was done")
			crush.sh("sleep 0.1")
			running, ticks = running - 1, ticks + 1
			if ticks == 3 then crush.notify("three ticks") end
		end)`)
	ui.WaitMessages(t, "three ticks")
}
