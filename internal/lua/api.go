package lua

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/charmbracelet/crush/internal/version"
	glua "github.com/yuin/gopher-lua"
)

// modules fill in the crush table, each its own part. They run with the
// plugin's lock held, before the plugin's file does.
var modules = []func(p *Plugin, L *glua.LState, crush *glua.LTable){
	baseModule,
	configModule,
	timerModule,
	uiModule,
	stdModule,
	modelsModule,
	programModule,
	toolsModule,
	commandsModule,
	dialogModule,
	screenModule,
	editorModule,
	themeModule,
	chatModule,
	agentModule,
	sessionModule,
}

// newState returns an interpreter for the plugin, with Lua's own library
// adapted to running inside Crush and the crush table in place.
func newState(p *Plugin) *glua.LState {
	L := glua.NewState(glua.Options{
		// Every handler runs on a thread of its own, so start small and
		// grow as needed.
		RegistrySize:        256,
		RegistryGrowStep:    256,
		RegistryMaxSize:     1 << 20,
		CallStackSize:       2048,
		MinimizeStackMemory: true,
	})
	crush := L.NewTable()
	catchTypos(L, crush, "crush")
	for _, module := range modules {
		module(p, L, crush)
	}
	p.noteReturns(crush)
	L.SetGlobal("crush", crush)
	L.PreloadModule("crush", func(L *glua.LState) int {
		L.Push(crush)
		return 1
	})
	p.adaptLibrary(L)
	adaptLoaders(L)
	p.adaptThreads(L)
	return L
}

// noteReturns has the functions in a part of the crush table remember the last
// table that one of them returned, see [handler.checkReturn].
func (p *Plugin) noteReturns(api *glua.LTable) {
	api.ForEach(func(_, value glua.LValue) {
		switch v := value.(type) {
		case *glua.LTable:
			p.noteReturns(v)
		case *glua.LFunction:
			fn := v.GFunction
			v.GFunction = func(L *glua.LState) int {
				n := fn(L)
				if n > 0 {
					if table, ok := L.Get(-n).(*glua.LTable); ok {
						p.returned = table
					}
				}
				return n
			}
		}
	})
}

// namespace returns the table called name in the crush table, such as
// crush.ui, for the modules that share it.
func namespace(L *glua.LState, crush *glua.LTable, name string) *glua.LTable {
	table, ok := crush.RawGetString(name).(*glua.LTable)
	if !ok {
		table = L.NewTable()
		crush.RawSetString(name, table)
		catchTypos(L, table, "crush."+name)
	}
	return table
}

// adaptLibrary replaces the parts of Lua's library that assume a program of
// its own: the terminal and the process belong to Crush.
func (p *Plugin) adaptLibrary(L *glua.LState) {
	paths := make([]string, 0, 4)
	for _, dir := range []string{p.dir, filepath.Join(p.dir, plugins.LuaModules)} {
		paths = append(paths, filepath.Join(dir, "?.lua"), filepath.Join(dir, "?", "init.lua"))
	}
	pkg := L.GetGlobal("package").(*glua.LTable)
	pkg.RawSetString("path", glua.LString(strings.Join(paths, ";")))

	L.SetGlobal("print", L.NewFunction(p.logFunc(slog.LevelInfo)))

	osLib := L.GetGlobal("os").(*glua.LTable)
	osLib.RawSetString("exit", L.NewFunction(func(L *glua.LState) int {
		L.RaiseError("os.exit would end Crush without saving; call crush.quit() instead")
		return 0
	}))
	osLib.RawSetString("getenv", L.NewFunction(func(L *glua.LState) int {
		if value, ok := env.Lookup(env.Parse(p.m.opts.Env()), L.CheckString(1)); ok {
			L.Push(glua.LString(value))
		} else {
			L.Push(glua.LNil)
		}
		return 1
	}))

	osLib.RawSetString("date", L.NewFunction(osDate))
	adaptPatterns(L.GetGlobal("string").(*glua.LTable))

	// Reading or writing the terminal would garble the UI.
	ioLib := L.GetGlobal("io").(*glua.LTable)
	if err := L.DoString(fmt.Sprintf(`
		local null = assert(io.open(%q, "r+"))
		io.input(null)
		io.output(null)
		return null`, os.DevNull)); err == nil {
		null := L.Get(-1)
		L.Pop(1)
		for _, name := range []string{"stdin", "stdout", "stderr"} {
			ioLib.RawSetString(name, null)
		}
	}
}

// baseModule adds what every plugin needs: where it runs, events, messages
// and the log.
func baseModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	crush.RawSetString("version", glua.LString(version.Version))
	crush.RawSetString("cwd", glua.LString(p.m.opts.WorkingDir))
	crush.RawSetString("interactive", glua.LBool(p.m.opts.Interactive))

	about := L.NewTable()
	about.RawSetString("name", glua.LString(p.name))
	about.RawSetString("file", glua.LString(p.file))
	about.RawSetString("dir", glua.LString(p.dir))
	crush.RawSetString("plugin", about)

	log := namespace(L, crush, "log")
	for name, level := range map[string]slog.Level{
		"debug": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"warn":  slog.LevelWarn,
		"error": slog.LevelError,
	} {
		log.RawSetString(name, L.NewFunction(p.logFunc(level)))
	}

	L.SetFuncs(crush, map[string]glua.LGFunction{
		"on":     p.on,
		"emit":   p.emit,
		"notify": p.notifyUser,
	})
}

// logFunc returns a function that logs its arguments the way print shows
// them.
func (p *Plugin) logFunc(level slog.Level) glua.LGFunction {
	return func(L *glua.LState) int {
		words := make([]string, L.GetTop())
		for i := range words {
			words[i] = L.ToStringMeta(L.Get(i + 1)).String()
		}
		p.m.log(level, "Plugin log", "plugin", p.name, "message", strings.Join(words, "\t"))
		return 0
	}
}

// notifyUser implements crush.notify(text, options). options is a level or a
// table with level, seconds and desktop.
func (p *Plugin) notifyUser(L *glua.LState) int {
	n := Notify{Plugin: p.name, Text: L.ToStringMeta(L.CheckAny(1)).String(), Level: LevelInfo}
	switch opts := L.Get(2).(type) {
	case *glua.LNilType:
	case glua.LString:
		n.Level = Level(opts)
	case *glua.LTable:
		s := spec{table: opts}
		n.Level = Level(s.str("level", string(LevelInfo)))
		n.TTL = seconds(s.num("seconds", 0))
		n.Desktop = s.flag("desktop", false)
		if err := s.done(); err != nil {
			L.ArgError(2, err.Error())
		}
	default:
		L.ArgError(2, "expected a level or a table of options")
	}
	switch n.Level {
	case LevelInfo, LevelSuccess, LevelWarn, LevelError:
	default:
		L.ArgError(2, fmt.Sprintf("there is no level %q; the levels are info, success, warn and error", n.Level))
	}
	p.m.notify(n)
	return 0
}

// seconds converts Lua's way of giving a time to Go's, which ends after 292
// years.
func seconds(n float64) time.Duration {
	if n > math.MaxInt64/float64(time.Second) {
		return math.MaxInt64
	}
	return time.Duration(n * float64(time.Second))
}

// timerModule adds waiting and running code later or alongside.
func timerModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(crush, map[string]glua.LGFunction{
		// sleep(seconds) waits without holding anything up.
		"sleep": func(L *glua.LState) int {
			d := seconds(float64(L.CheckNumber(1)))
			p.release(L, func(ctx context.Context) {
				select {
				case <-ctx.Done():
				case <-time.After(d):
				}
			})
			return 0
		},
		// spawn(fn) runs fn alongside the caller. The stop() of what it returns
		// ends fn wherever it waits, and closes a dialog that it waits for.
		"spawn": func(L *glua.LState) int {
			fn := L.CheckFunction(1)
			session := sessionIn(contextOf(L))
			caller := Caller(contextOf(L))
			running, stop := context.WithCancel(p.ctx)
			p.post("", func(ctx context.Context) {
				defer stop()
				if running.Err() != nil {
					return
				}
				ctx, cancel := context.WithCancel(WithCaller(context.WithValue(ctx, sessionKey{}, &session), caller))
				defer cancel()
				defer context.AfterFunc(running, cancel)()
				p.report("a spawned function", p.call(ctx, fn, nil, nil))
			})
			task := L.NewTable()
			task.RawSetString("stop", L.NewFunction(func(*glua.LState) int {
				stop()
				return 0
			}))
			L.Push(task)
			return 1
		},
		// after(seconds, fn) runs fn once, later.
		"after": func(L *glua.LState) int {
			return p.timer(L, false)
		},
		// every(seconds, fn) runs fn again and again.
		"every": func(L *glua.LState) int {
			return p.timer(L, true)
		},
	})
}

// minTick is the shortest time between two runs of a timer.
const minTick = 10 * time.Millisecond

func (p *Plugin) timer(L *glua.LState, repeat bool) int {
	d := max(seconds(float64(L.CheckNumber(1))), minTick)
	fn := L.CheckFunction(2)
	session := sessionIn(contextOf(L))
	ctx, stop := context.WithCancel(p.ctx)
	remove := p.keep(stop)
	// A tick is skipped while the one before is queued or still at work, such
	// as waiting for a slow command. They would pile up without end.
	var busy atomic.Bool
	run := func(taskCtx context.Context) {
		defer busy.Store(false)
		// The timer may have been removed after this was queued.
		if ctx.Err() != nil {
			return
		}
		if !repeat {
			remove()
		}
		p.report("a timer", p.call(context.WithValue(taskCtx, sessionKey{}, &session), fn, nil, nil))
	}
	p.whenStarted(func() {
		go func() {
			ticker := time.NewTicker(d)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				if busy.CompareAndSwap(false, true) {
					p.post("", run)
				}
			}
		}()
	})
	L.Push(p.newHandle(L, remove, nil))
	return 1
}
