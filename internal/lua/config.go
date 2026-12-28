package lua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	glua "github.com/yuin/gopher-lua"
)

// Config is Crush's configuration as plugins use it. A path leads to a
// setting by the names crush.json has for it: options, tui, mouse.
type Config interface {
	// Section reports whether path holds settings by name, as options.tui
	// does, rather than a value. The error is an [UnknownNameError] if the
	// configuration has no such name.
	Section(path []string) (bool, error)
	// Get returns what is set at path as JSON has it, nil for nothing. It
	// sees what Set and Drop did even before that takes effect.
	Get(path []string) any
	// Set has a plugin put value at path, over what the user set there. Nil
	// takes back what plugins put there, whichever it was. The error says
	// what is wrong with the path or the value. loading means that the
	// plugin's file does it: what the user chose after it ran the last time
	// stays.
	Set(plugin string, path []string, value any, loading bool) error
	// Drop takes back everything a plugin set.
	Drop(plugin string)
	// Save writes value to the user's configuration. Nil removes it there.
	Save(path []string, value any) error
	// Apply makes what Set and Drop changed take effect in the running
	// program. What can't is undone, and [Manager.ConfigFailed] is told why.
	// The error is about the user's own configuration, if that had to be
	// read again and could not.
	Apply(ctx context.Context) error
	// Reload reads the user's configuration again.
	Reload(ctx context.Context) error
}

// UnknownNameError says that the configuration has no such name.
type UnknownNameError struct {
	// In is the section that should have it.
	In    []string
	Name  string
	Known []string
}

func (e *UnknownNameError) Error() string {
	return fmt.Sprintf("there is no %q in %s%s", e.Name, configName(e.In), Alternatives(e.Name, e.Known))
}

// Alternatives ends a message about an unknown name with the one it seems to
// be a misspelling of, or else with all there are.
func Alternatives(name string, known []string) string {
	if hint := suggest(name, known); hint != "" || len(known) == 0 {
		return hint
	}
	return "; the names are " + joinWords(slices.Sorted(slices.Values(known)))
}

// configName is how Lua code spells a path.
func configName(path []string) string {
	return strings.Join(append([]string{"crush.config"}, path...), ".")
}

// configView is a section of crush.config: the path to it. Its fields are
// looked up when they are read, so it is always up to date.
type configView []string

// configModule adds the configuration: crush.config to read and change all of
// it, crush.save_config, and crush.settings for the plugin's own part.
func configModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	crush.RawSetString("settings", L.NewFunction(p.settings))
	config := p.m.opts.Config
	if config == nil {
		return
	}
	p.keep(func() { config.Drop(p.name) })

	meta := L.NewTable()
	view := func(path []string) *glua.LUserData {
		ud := L.NewUserData()
		ud.Value, ud.Metatable = configView(path), meta
		return ud
	}
	field := func(L *glua.LState) []string {
		return append(slices.Clone([]string(L.CheckUserData(1).Value.(configView))), keyString(L.Get(2)))
	}
	L.SetFuncs(meta, map[string]glua.LGFunction{
		"__index": func(L *glua.LState) int {
			path := field(L)
			if p.isSection(path) {
				L.Push(view(path))
				return 1
			}
			L.Push(toLua(L, config.Get(path)))
			return 1
		},
		"__newindex": func(L *glua.LState) int {
			p.assign(L, field(L), L.Get(3))
			return 0
		},
		// Calling a section copies it to a plain table, for pairs().
		"__call": func(L *glua.LState) int {
			path := L.CheckUserData(1).Value.(configView)
			if _, err := config.Section(path); err != nil {
				L.RaiseError("%s", err)
			}
			values, ok := toLua(L, config.Get(path)).(*glua.LTable)
			if !ok {
				values = L.NewTable()
			}
			L.Push(values)
			return 1
		},
	})
	crush.RawSetString("config", view(nil))

	// save_config(path, value) is an assignment to crush.config that is
	// also written to the user's configuration.
	crush.RawSetString("save_config", L.NewFunction(func(L *glua.LState) int {
		path := strings.Split(L.CheckString(1), ".")
		value := p.assign(L, path, L.Get(2))
		var err error
		p.release(L, func(context.Context) { err = config.Save(path, value) })
		if err != nil {
			L.Push(glua.LNil)
			L.Push(glua.LString(err.Error()))
			return 2
		}
		L.Push(glua.LTrue)
		return 1
	}))
}

// isSection reports whether to read path as a section. A misspelled name
// counts as the one it stands for, so that an assignment to something below
// it gets as far as saying what is wrong.
func (p *Plugin) isSection(path []string) bool {
	path = slices.Clone(path)
	for range len(path) + 1 {
		section, err := p.m.opts.Config.Section(path)
		var unknown *UnknownNameError
		if !errors.As(err, &unknown) {
			return section
		}
		meant := closest(unknown.Name, unknown.Known)
		if meant == "" {
			// At the top there is nothing but sections.
			return len(unknown.In) == 0 && len(path) == 1
		}
		path[len(unknown.In)] = meant
	}
	return false
}

// assign puts a Lua value into the configuration and returns it as Go has it.
func (p *Plugin) assign(L *glua.LState, path []string, value glua.LValue) any {
	if ctx := L.Context(); ctx != nil && isDrawing(ctx) {
		L.RaiseError("a view can't change the configuration; do it in an event handler or a timer")
	}
	plain, err := p.plainConfig(value)
	if err != nil {
		L.RaiseError("%s: %s", configName(path), err)
	}
	loading := L.Context() != nil && L.Context().Value(loadingKey{}) != nil
	p.whileLoaded(func() { err = p.m.opts.Config.Set(p.name, path, plain, loading) })
	if err != nil {
		L.RaiseError("%s", err)
	}
	return plain
}

// plainConfig converts a value to assign. One section can be assigned to
// another, which copies it.
func (p *Plugin) plainConfig(value glua.LValue) (any, error) {
	if ud, ok := value.(*glua.LUserData); ok {
		if path, ok := ud.Value.(configView); ok {
			if values := p.m.opts.Config.Get(path); values != nil {
				return values, nil
			}
			return map[string]any{}, nil
		}
	}
	return fromLua(value)
}

// applyConfig has the running program follow what the plugin changed in the
// configuration. Its file is not to do that: when all of them have run, the
// whole takes effect at once. What others change until then waits for it.
func (p *Plugin) applyConfig() {
	p.mu.Lock()
	running := p.started && p.ctx.Err() == nil
	p.mu.Unlock()
	if running && !p.m.swap.postpone(func() { go p.m.followConfig() }) {
		p.m.followConfig()
	}
}

// followConfig is applyConfig for what the plugins' files changed, and for
// what those did that are gone.
func (m *Manager) followConfig() {
	// When Crush exits, there is nothing left to follow.
	if m.opts.Config == nil || m.open.Err() != nil {
		return
	}
	// The change belongs to the program, not to who waits for it here.
	if err := m.opts.Config.Apply(m.open); m.open.Err() == nil {
		m.sayNotReloaded(err)
	}
}

// reloadConfig reads the user's configuration again, so that the plugins that
// load next get the settings it has now. It reports whether that worked.
func (m *Manager) reloadConfig(ctx context.Context) bool {
	if m.opts.Config == nil {
		return true
	}
	if err := m.opts.Config.Reload(ctx); err != nil {
		// What the user turned off by hand is not in what it still says.
		m.sayNotReloaded(err)
		return false
	}
	m.mu.Lock()
	clear(m.disabled)
	m.mu.Unlock()
	return true
}

// sayNotReloaded tells the user why their configuration could not be read
// again. What it said before stays in effect.
func (m *Manager) sayNotReloaded(err error) {
	if err != nil {
		slog.Error("Failed to reload config for the plugins", "error", err)
		m.notify(Notify{Text: "The configuration did not reload: " + err.Error(), Level: LevelError})
	}
}

// ConfigFailed tells the user why something that a plugin set in the
// configuration is not in effect. That is its last change, or else all of it.
func (m *Manager) ConfigFailed(plugin string, last bool, err error) {
	what := "what it set in crush.config"
	if last {
		what = "its last change to crush.config"
	}
	// One that is not there is about to be loaded, and tried again then.
	for _, p := range m.all() {
		if p.name == plugin {
			p.mu.Lock()
			p.rejected = err
			p.mu.Unlock()
			p.complain(what, "is not in effect", err, failureTTL)
		}
	}
}

// ParseSetting reads a setting of a plugin that was given as text, in a
// crushrc or with --set, as one would write it in crush.json. What it is in
// the end depends on the type the plugin expects, see crush.settings.
func ParseSetting(text string) any {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err == nil {
		if _, quoted := value.(string); !quoted && value != nil {
			return value
		}
	}
	if b, ok := parseBool(text); ok {
		return b
	}
	return text
}

func parseBool(text string) (value, ok bool) {
	switch strings.ToLower(text) {
	case "true", "yes", "1":
		return true, true
	case "false", "no", "0":
		return false, true
	}
	return false, false
}

// settings implements crush.settings(defaults): the defaults with what the
// user set for the plugin laid over them, as a plain table. The defaults say
// which type a setting has to have.
func (p *Plugin) settings(L *glua.LState) int {
	defaults := L.OptTable(1, nil)
	result := L.NewTable()
	if defaults != nil {
		defaults.ForEach(result.RawSet)
	}
	var entry map[string]any
	if p.m.opts.Config != nil {
		entry, _ = p.m.opts.Config.Get([]string{"plugins", p.name}).(map[string]any)
	}
	user, _ := entry["settings"].(map[string]any)
	texts, _ := entry["text"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(user)) {
		value := toLua(L, user[name])
		if defaults != nil {
			fallback := defaults.RawGetString(name)
			if fallback == glua.LNil {
				p.m.log(slog.LevelWarn, "Plugin has no setting with this name", "plugin", p.name, "setting", name)
			} else {
				// The text is out of date if a later config file set
				// something else.
				if text, ok := texts[name].(string); ok && reflect.DeepEqual(user[name], ParseSetting(text)) {
					value = settingFromText(L, text, fallback)
				}
				var err error
				if value, err = overDefault(L, p.name+"."+name, value, fallback); err != nil {
					// It is the user's mistake, so no line of the plugin.
					L.Error(glua.LString(err.Error()), 0)
				}
			}
		}
		result.RawSetString(name, value)
	}
	L.Push(result)
	return 1
}

// settingFromText reads text as the type of its default. Text that is not of
// that type stays what it looks like.
func settingFromText(L *glua.LState, text string, fallback glua.LValue) glua.LValue {
	switch fallback := fallback.(type) {
	case glua.LString:
		return glua.LString(text)
	case glua.LBool:
		if b, ok := parseBool(text); ok {
			return glua.LBool(b)
		}
	case glua.LNumber:
		if n, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
			return glua.LNumber(n)
		}
	case *glua.LTable:
		// A list can do without JSON: a,b.
		if _, plain := ParseSetting(text).(string); plain && !hasNames(fallback) {
			items := L.NewTable()
			for item := range strings.SplitSeq(text, ",") {
				if item = strings.TrimSpace(item); item != "" {
					items.Append(glua.LString(item))
				}
			}
			return items
		}
	}
	return toLua(L, ParseSetting(text))
}

// overDefault returns value if it is of the same type as its default. A table
// with names only has to have those that differ from the default's.
func overDefault(L *glua.LState, name string, value, fallback glua.LValue) (glua.LValue, error) {
	defaults, isTable := fallback.(*glua.LTable)
	fields, _ := value.(*glua.LTable)
	switch {
	case value.Type() != fallback.Type(),
		isTable && hasNames(defaults) && fields.Len() > 0,
		isTable && hasNames(fields) && defaults.Len() > 0:
		return nil, fmt.Errorf("the setting %s must be %s, not %s", name, describeSetting(fallback), describeSetting(value))
	case !isTable || !hasNames(defaults):
		return value, nil
	}
	result := L.NewTable()
	defaults.ForEach(result.RawSet)
	var failed error
	fields.ForEach(func(key, value glua.LValue) {
		if fallback := defaults.RawGet(key); failed == nil && fallback != glua.LNil {
			value, failed = overDefault(L, name+"."+keyString(key), value, fallback)
		}
		result.RawSet(key, value)
	})
	return result, failed
}

// hasNames reports whether a table is neither a list nor empty.
func hasNames(table *glua.LTable) bool {
	key, _ := table.Next(glua.LNil)
	return key != glua.LNil && table.Len() == 0
}

// describeSetting is describe with the two kinds of table told apart.
func describeSetting(value glua.LValue) string {
	switch table, _ := value.(*glua.LTable); {
	case table == nil:
		return describe(value)
	case hasNames(table):
		return "a table with names"
	case table.Len() > 0:
		return "a list"
	}
	return "a table"
}
