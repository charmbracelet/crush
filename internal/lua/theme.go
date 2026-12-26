package lua

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	glua "github.com/yuin/gopher-lua"
)

// Requests to the UI about themes.
type (
	// ThemeUse shows a theme without writing it to the configuration. That
	// lasts until the user picks another one or the plugin unloads, which
	// ends Plugin.
	ThemeUse struct {
		Name   string
		Plugin context.Context
	}
	// ThemeList asks what themes there are. The result is their names, a
	// []string.
	ThemeList struct{}
)

// Theme is a theme that a plugin added.
type Theme struct {
	Name string
	// Base is the theme with the colors this one leaves out, "" for the
	// default theme.
	Base string
	// Colors are named as in a theme file.
	Colors map[string]string
	// Replace allows it to have the name of a built-in theme, which then
	// is out of reach.
	Replace bool
}

// CheckTheme says what is wrong with a theme, given those that plugins added
// before. The package that knows themes sets it, since this one can't import
// it.
var CheckTheme = func(theme *Theme, others []*Theme) error { return nil }

// Suggest returns ` (did you mean "x"?)` for the name closest to a misspelled
// one, or "" if none is close.
func Suggest(name string, known []string) string { return suggest(name, known) }

// themeParts is what plugins added to the themes, and what they know of them.
type themeParts struct {
	added registry[*Theme]
	shown atomic.Pointer[shownTheme]
}

type shownTheme struct {
	name   string
	colors map[string]string
}

// Themes returns the themes that plugins added. Of two with one name the last
// one counts.
func (m *Manager) Themes() []*Theme {
	if m == nil {
		return nil
	}
	return m.themes.added.all()
}

// SetTheme says which theme is on screen, with its colors as "#rrggbb" by
// name. The UI calls it before it attaches and whenever the theme changes.
func (m *Manager) SetTheme(name string, colors map[string]string) {
	if m == nil {
		return
	}
	m.themes.shown.Store(&shownTheme{name: name, colors: colors})
	for _, p := range m.all() {
		p.redrawViews()
	}
}

// themeModule adds crush.theme.
func themeModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	added := make(map[string]*setting)
	used := false
	L.SetFuncs(namespace(L, crush, "theme"), map[string]glua.LGFunction{
		// add(name, colors) adds a theme, or changes one the plugin added
		// before. The colors are those of a theme file, base included.
		"add": func(L *glua.LState) int {
			theme, err := readTheme(strings.ToLower(L.CheckString(1)), L.CheckTable(2))
			if err != nil {
				L.ArgError(2, err.Error())
			}
			others := slices.DeleteFunc(p.m.Themes(), func(other *Theme) bool { return other.Name == theme.Name })
			p.release(L, func(context.Context) { err = CheckTheme(theme, others) })
			if err != nil {
				L.RaiseError("%s", err.Error())
			}
			if added[theme.Name] == nil {
				added[theme.Name] = &setting{}
			}
			remove := p.keep(register(p, &p.m.themes.added, theme))
			added[theme.Name].set(remove)
			L.Push(p.newHandle(L, remove, nil))
			return 1
		},
		// use(name) shows a theme for now; the configuration stays.
		"use": func(L *glua.LState) int {
			if _, err := p.askUI(L, ThemeUse{Name: L.CheckString(1), Plugin: p.ctx}); err != nil {
				if !errors.Is(err, ErrNoUI) {
					L.RaiseError("%s", err.Error())
				}
				return 0
			}
			if !used {
				used = true
				// The UI looks at Plugin when it hears of a change.
				p.keep(p.m.notifyChanged)
			}
			return 0
		},
		// current() returns the name of the theme on screen.
		"current": func(L *glua.LState) int {
			theme := p.shownTheme(L)
			if theme == nil {
				return 0
			}
			L.Push(glua.LString(theme.name))
			return 1
		},
		// color(name) returns a color of the theme on screen as "#rrggbb".
		"color": func(L *glua.LState) int {
			name := L.CheckString(1)
			theme := p.shownTheme(L)
			if theme == nil {
				return 0
			}
			color, ok := theme.colors[name]
			if !ok {
				names := slices.Sorted(maps.Keys(theme.colors))
				L.ArgError(1, fmt.Sprintf("there is no color %q%s; the colors are %s", name, suggest(name, names), joinWords(names)))
			}
			L.Push(glua.LString(color))
			return 1
		},
		// list() returns the names of all themes.
		"list": func(L *glua.LState) int {
			names, err := p.askUI(L, ThemeList{})
			if err != nil && !errors.Is(err, ErrNoUI) {
				L.RaiseError("%s", err.Error())
			}
			list, _ := names.([]string)
			L.Push(toLua(L, list))
			return 1
		},
	})
}

// shownTheme returns the theme on screen, waiting for it while Crush starts.
// Without a UI it is nil.
func (p *Plugin) shownTheme(L *glua.LState) *shownTheme {
	if ctx := L.Context(); ctx != nil && ctx.Value(loadingKey{}) != nil {
		L.RaiseError("%s", errLoading.Error())
	}
	if p.m.themes.shown.Load() == nil && p.m.opts.Interactive {
		p.release(L, func(ctx context.Context) {
			select {
			case <-p.m.uiReady:
			case <-ctx.Done():
			}
		})
	}
	return p.m.themes.shown.Load()
}

// readTheme reads the table that crush.theme.add takes.
func readTheme(name string, table *glua.LTable) (*Theme, error) {
	theme := &Theme{Name: name, Colors: make(map[string]string)}
	s := spec{table: table}
	theme.Base = strings.ToLower(s.str("base", ""))
	theme.Replace = s.flag("replace", false)
	if s.err != nil {
		return nil, s.err
	}
	var failed error
	table.ForEach(func(key, value glua.LValue) {
		field := keyString(key)
		if slices.Contains(s.known, field) {
			return
		}
		switch v := value.(type) {
		case glua.LString:
			theme.Colors[field] = string(v)
		case glua.LNumber:
			// The number of one of the terminal's 256 colors.
			theme.Colors[field] = keyString(v)
		default:
			failed = fmt.Errorf("%s must be a color, not %s", field, describe(value))
		}
	})
	return theme, failed
}
