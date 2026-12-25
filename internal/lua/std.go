package lua

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/ncruces/go-strftime"
	glua "github.com/yuin/gopher-lua"
)

// maxContent bounds a file or a response that a plugin reads, all of which
// ends up in memory.
const maxContent = 64 << 20

var errTooLarge = fmt.Errorf("it is larger than %d MiB", maxContent>>20)

func init() {
	// A table fills up the gaps between whole numbers below this one. With
	// the default, `seen[item.id] = true` takes 750 MB for an ID like
	// 41250033. Four million items are still plenty for a list.
	glua.MaxArrayIndex = 1 << 22
}

// stdModule adds the standard library: commands, files, HTTP, JSON, tables
// that are kept on disk, and the desktop.
func stdModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(crush, map[string]glua.LGFunction{
		"sh":     p.sh,
		"http":   p.http,
		"store":  p.store,
		"browse": p.browse,
	})
	L.SetFuncs(namespace(L, crush, "fs"), map[string]glua.LGFunction{
		"read":   p.readFile,
		"write":  p.writeFile,
		"append": p.appendFile,
		"exists": p.fileExists,
		"stat":   p.statFile,
		"list":   p.listDir,
		"glob":   p.glob,
		"mkdir":  p.makeDir,
		"remove": p.removeFile,
		"watch":  p.watch,
	})
	json := namespace(L, crush, "json")
	json.RawSetString("null", jsonNull)
	L.SetFuncs(json, map[string]glua.LGFunction{
		"encode": encodeJSON,
		"decode": func(L *glua.LState) int { return pushJSON(L, L.CheckString(1)) },
		"array": func(L *glua.LState) int {
			table := L.CheckTable(1)
			markArray(L, table)
			L.Push(table)
			return 1
		},
	})
	L.SetFuncs(namespace(L, crush, "clipboard"), map[string]glua.LGFunction{
		"read":  p.readClipboard,
		"write": p.writeClipboard,
	})

	// Lua's own ways to run a command share Crush's terminal or hold up the
	// plugin until the command ends.
	for lib, name := range map[string]string{"os": "execute", "io": "popen"} {
		L.GetGlobal(lib).(*glua.LTable).RawSetString(name, L.NewFunction(func(L *glua.LState) int {
			L.RaiseError("%s.%s does not work inside Crush; call crush.sh(command), which returns { ok, code, stdout, stderr }", lib, name)
			return 0
		}))
	}
}

// await runs work without holding up the plugin and returns its result. Work
// that goes on after ctx has ended, such as a read from a network drive that
// is gone, is left behind. So it must not touch the plugin.
func await[T any](p *Plugin, L *glua.LState, work func(ctx context.Context) (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	var r result
	p.release(L, func(ctx context.Context) {
		done := make(chan result, 1)
		go func() {
			value, err := work(ctx)
			done <- result{value, err}
		}()
		select {
		case r = <-done:
		case <-ctx.Done():
		}
	})
	return r.value, r.err
}

// attempt is [await] for a function that returns true to Lua, or nil and
// what went wrong.
func (p *Plugin) attempt(L *glua.LState, work func(ctx context.Context) error) int {
	if _, err := await(p, L, func(ctx context.Context) (any, error) { return nil, work(ctx) }); err != nil {
		return pushFailure(L, err)
	}
	L.Push(glua.LTrue)
	return 1
}

// pushFailure returns a failure a plugin has to expect to Lua: nil and what
// went wrong.
func pushFailure(L *glua.LState, err error) int {
	L.Push(glua.LNil)
	L.Push(glua.LString(err.Error()))
	return 2
}

// optionsArg starts reading the table of options at argument n, which may be
// missing. Once all fields are read, [checkOptions] raises what is wrong.
func optionsArg(L *glua.LState, n int) *spec {
	switch v := L.Get(n).(type) {
	case *glua.LTable:
		return &spec{table: v}
	case *glua.LNilType:
	default:
		L.ArgError(n, "expected a table of options, not "+describe(v))
	}
	return &spec{table: L.NewTable()}
}

// checkOptions raises the first problem with the options at argument n, if
// there is one.
func checkOptions(L *glua.LState, n int, s *spec) {
	if err := s.done(); err != nil {
		L.ArgError(n, err.Error())
	}
}

// texts returns a field that holds texts by name, such as HTTP headers.
// Numbers count as text, as everywhere in Lua.
func texts(s *spec, name string) map[string]string {
	values := make(map[string]string)
	switch v := s.get(name).(type) {
	case *glua.LNilType:
	case *glua.LTable:
		v.ForEach(func(key, value glua.LValue) {
			if !glua.LVCanConvToString(value) {
				s.fail(name+"."+keyString(key), "a string", value)
				return
			}
			values[keyString(key)] = value.String()
		})
	default:
		s.fail(name, "a table", v)
	}
	return values
}

// timeoutOption returns the timeout field, or fallback when it is missing.
func timeoutOption(s *spec, fallback time.Duration) time.Duration {
	n := s.num("timeout", 0)
	if n > 0 {
		return seconds(n)
	}
	if s.table.RawGetString("timeout") != glua.LNil && s.err == nil {
		s.err = errors.New("timeout must be more than 0")
	}
	return fallback
}

// pathArg reads the path at argument n.
func (p *Plugin) pathArg(L *glua.LState, n int) string {
	path := L.CheckString(n)
	if path == "" {
		L.ArgError(n, "the path is empty")
	}
	return p.abs(path)
}

// abs is where a path that a plugin gave leads: it is relative to the
// project, and ~ is the home folder.
func (p *Plugin) abs(path string) string {
	path = home.Long(path)
	if path != "" && path == filepath.VolumeName(path) {
		path += "/" // A drive alone is its root, not something in the project.
	}
	return filepath.Clean(filepathext.SmartJoin(p.m.opts.WorkingDir, path))
}

// rel is the reverse of abs, with slashes on every system. A path outside of
// the project stays absolute.
func (p *Plugin) rel(path string) string {
	if rel, err := filepath.Rel(p.m.opts.WorkingDir, path); err == nil && filepath.IsLocal(rel) {
		path = rel
	}
	return filepath.ToSlash(path)
}

// osDate implements os.date(format, time). The interpreter's own gets weekdays
// and other formats wrong.
func osDate(L *glua.LState) int {
	format, utc := strings.CutPrefix(L.OptString(1, "%c"), "!")
	t := time.Now()
	if L.Get(2) != glua.LNil {
		t = time.Unix(L.CheckInt64(2), 0)
	}
	if utc {
		t = t.UTC()
	}
	if !strings.HasPrefix(format, "*t") {
		L.Push(glua.LString(strftime.Format(format, t)))
		return 1
	}
	L.Push(toLua(L, map[string]any{
		"year": t.Year(), "month": int(t.Month()), "day": t.Day(),
		"hour": t.Hour(), "min": t.Minute(), "sec": t.Second(),
		"wday": int(t.Weekday()) + 1, "yday": t.YearDay(), "isdst": t.IsDST(),
	}))
	return 1
}

// adaptPatterns changes the functions of Lua's string library where the
// interpreter's own fall short of the manual:
//
//   - They take %f for the letter f, so a guard that looks for a whole word
//     would never find it. Here that is an error.
//   - Without a match, string.match returns nothing at all instead of nil. A
//     function that gets that as an argument complains that one is missing.
//   - What string.gmatch returns only works in the head of a for loop.
func adaptPatterns(lib *glua.LTable) {
	for _, name := range []string{"find", "match", "gmatch", "gsub"} {
		fn := lib.RawGetString(name).(*glua.LFunction)
		search := fn.GFunction
		fn.GFunction = func(L *glua.LState) int {
			pattern, _ := L.Get(2).(glua.LString)
			if hasFrontier(string(pattern)) && (name != "find" || !L.ToBool(4)) {
				L.ArgError(2, `patterns have no %f here; to find a whole word, search " " .. text .. " " for "%W" .. word .. "%W"`)
			}
			results := search(L)
			switch {
			case name == "match" && results == 0:
				L.Push(glua.LNil)
				return 1
			case name == "gmatch":
				next, matches, over := L.Get(-2).(*glua.LFunction), L.Get(-1), false
				L.Push(L.NewFunction(func(L *glua.LState) int {
					L.SetTop(0)
					if !over {
						L.Push(matches)
						if results := next.GFunction(L); results > 0 {
							return results
						}
					}
					over = true
					L.Push(glua.LNil)
					return 1
				}))
				return 1
			}
			return results
		}
	}
}

func hasFrontier(pattern string) bool {
	for i := 0; i+1 < len(pattern); i++ {
		if pattern[i] != '%' {
			continue
		}
		i++
		if pattern[i] == 'f' {
			return true
		}
	}
	return false
}

// readLimited reads all of r unless that is more than maxContent.
func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxContent+1))
	if err == nil && len(data) > maxContent {
		err = errTooLarge
	}
	return data, err
}
