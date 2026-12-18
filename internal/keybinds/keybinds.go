// Package keybinds is the registry of every keybind in Crush.
//
// A keybind is declared once, as a package-level var in the file that uses
// it:
//
//	var acceptKey = k.Keybind("models.accept", "enter", "ctrl+y")
//
// Declaring it at package level makes it register during init, so by the
// time main runs the registry holds every keybind in the binary. [Load]
// then checks the defaults, applies the user's config and resolves the
// keys each keybind ends up with.
//
// Names are "category.action". A category is one interactive space, such
// as a dialog or a sub-mode of one. An action has the same default keys in
// every category, so the user can rebind it everywhere at once by its bare
// action name, or in one place by its full name.
package keybinds

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"charm.land/bubbles/v2/key"
	"github.com/invopop/jsonschema"
)

// None unbinds a keybind when used as its only key in the config.
const None = "none"

// Spec is a registered keybind: its name, default keys and where it was
// declared.
type Spec struct {
	Name     string
	Category string
	Action   string
	Defaults []string
	File     string
	Line     int

	reg *registry
}

type registry struct {
	mu       sync.RWMutex
	specs    map[string]*Spec
	resolved map[string][]string
}

func newRegistry() *registry {
	return &registry{specs: map[string]*Spec{}}
}

var defaultRegistry = newRegistry()

// Keybind registers a keybind named "category.action" with its default
// keys. It must be called to initialize a package-level var; calling it
// after [Load] panics.
func Keybind(name string, keys ...string) *Spec {
	_, file, line, _ := runtime.Caller(1)
	return defaultRegistry.register(name, keys, file, line)
}

func (r *registry) register(name string, keys []string, file string, line int) *Spec {
	category, action, _ := strings.Cut(name, ".")
	s := &Spec{
		Name:     name,
		Category: category,
		Action:   action,
		Defaults: keys,
		File:     file,
		Line:     line,
		reg:      r,
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.resolved != nil {
		panic(fmt.Sprintf("keybinds: %s registered after Load at %s; declare it as a package-level var", name, s.where()))
	}
	if prev, ok := r.specs[name]; ok {
		panic(fmt.Sprintf("keybinds: %s declared twice, at %s and %s", name, prev.where(), s.where()))
	}
	r.specs[name] = s
	return s
}

// All returns every registered keybind sorted by name.
func All() []*Spec {
	return defaultRegistry.all()
}

func (r *registry) all() []*Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.SortedFunc(maps.Values(r.specs), func(a, b *Spec) int {
		return strings.Compare(a.Name, b.Name)
	})
}

// Keys returns the keys the keybind resolved to. It panics before [Load].
func (s *Spec) Keys() []string {
	s.reg.mu.RLock()
	defer s.reg.mu.RUnlock()
	if s.reg.resolved == nil {
		panic(fmt.Sprintf("keybinds: %s used before keybinds.Load", s.Name))
	}
	return slices.Clone(s.reg.resolved[s.Name])
}

// Changed reports whether the config moved the keybind off its defaults.
func (s *Spec) Changed() bool {
	return !slices.Equal(s.Keys(), s.Defaults)
}

// Help returns the first resolved key formatted for the help bar, or ""
// when the keybind is unbound.
func (s *Spec) Help() string {
	keys := s.Keys()
	if len(keys) == 0 {
		return ""
	}
	return display(keys[0])
}

// Binding returns a key.Binding with the resolved keys, described by desc
// in the help bar. An empty desc leaves the binding out of help.
func (s *Spec) Binding(desc string) key.Binding {
	return binding(s.Keys(), s.Help(), desc)
}

// Matches reports whether msg is one of the keybind's resolved keys.
func (s *Spec) Matches(msg fmt.Stringer) bool {
	return slices.Contains(s.Keys(), msg.String())
}

// Join returns a help-only binding covering several keybinds, such as
// "↑/↓ choose" for a list's up and down keys. It also matches any of their
// keys.
func Join(desc string, specs ...*Spec) key.Binding {
	var keys, helps []string
	for _, s := range specs {
		keys = append(keys, s.Keys()...)
		if h := s.Help(); h != "" && !slices.Contains(helps, h) {
			helps = append(helps, h)
		}
	}
	return binding(keys, strings.Join(helps, "/"), desc)
}

func binding(keys []string, help, desc string) key.Binding {
	if len(keys) == 0 {
		return key.NewBinding(key.WithDisabled())
	}
	opts := []key.BindingOpt{key.WithKeys(keys...)}
	if desc != "" {
		opts = append(opts, key.WithHelp(help, desc))
	}
	return key.NewBinding(opts...)
}

var shortNames = map[string]string{
	"up": "↑", "down": "↓", "left": "←", "right": "→",
	"delete": "del", "pgdown": "pgdn",
}

// display formats a key for the help bar, drawing arrow keys as arrows.
func display(k string) string {
	if k == " " {
		return "space"
	}
	mods, last := "", k
	if i := strings.LastIndex(k, "+"); i > 0 && i < len(k)-1 {
		mods, last = k[:i+1], k[i+1:]
	}
	if short, ok := shortNames[last]; ok {
		last = short
	}
	return mods + last
}

func (s *Spec) where() string {
	return fmt.Sprintf("%s:%d", s.File, s.Line)
}

// Keys is a list of keys in the config. It accepts a single string or a
// list of strings.
type Keys []string

// UnmarshalJSON accepts "key" as well as ["key", ...].
func (k *Keys) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*k = Keys{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return fmt.Errorf("keybind must be a string or a list of strings: %w", err)
	}
	*k = many
	return nil
}

// JSONSchema describes Keys as a string or a list of strings.
func (Keys) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		OneOf: []*jsonschema.Schema{
			{Type: "string"},
			{Type: "array", Items: &jsonschema.Schema{Type: "string"}},
		},
	}
}

// Load checks every registered keybind, applies the user's overrides and
// resolves the keys. Overrides are keyed by bare action, which rebinds it
// in every category, or by "category.action", which wins over the action
// for that category. Bad defaults are a bug in Crush and panic; a bad
// config is returned as an error listing each problem.
func Load(overrides map[string]Keys) error {
	return defaultRegistry.load(overrides)
}

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$`)

func (r *registry) load(overrides map[string]Keys) error {
	specs := r.all()
	if problems := checkDefaults(specs); len(problems) > 0 {
		panic("keybinds: bad defaults:\n  " + strings.Join(problems, "\n  "))
	}

	actions := map[string]bool{}
	names := map[string]bool{}
	for _, s := range specs {
		actions[s.Action] = true
		names[s.Name] = true
	}

	var errs []string
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		known := names[name]
		if !strings.Contains(name, ".") {
			known = actions[name]
		}
		if !known {
			errs = append(errs, fmt.Sprintf("keybinds: unknown keybind %q%s", name, suggest(name, specs)))
			continue
		}
		if err := checkKeys(overrides[name]); err != "" {
			errs = append(errs, fmt.Sprintf("keybinds: %q: %s", name, err))
		}
	}

	resolved := map[string][]string{}
	fromAction := map[string]bool{}
	for _, s := range specs {
		keys := s.Defaults
		if v, ok := overrides[s.Action]; ok {
			keys, fromAction[s.Name] = v, true
		}
		if v, ok := overrides[s.Name]; ok {
			keys, fromAction[s.Name] = v, false
		}
		if len(keys) == 1 && keys[0] == None {
			keys = nil
		}
		resolved[s.Name] = slices.Clone(keys)
	}

	for _, c := range conflicts(specs, func(s *Spec) []string { return resolved[s.Name] }) {
		msg := fmt.Sprintf("keybinds: %s and %s both use %q", c.a.Name, c.b.Name, c.key)
		for _, s := range []*Spec{c.a, c.b} {
			if fromAction[s.Name] {
				msg += fmt.Sprintf("; %q applies to every category, set %q separately", s.Action, s.Name)
				break
			}
		}
		errs = append(errs, msg)
	}

	if len(errs) > 0 {
		var all []error
		for _, e := range errs {
			all = append(all, errors.New(e))
		}
		return errors.Join(all...)
	}

	r.mu.Lock()
	r.resolved = resolved
	r.mu.Unlock()
	return nil
}

// checkDefaults returns every way the declared keybinds break the naming
// rules.
func checkDefaults(specs []*Spec) []string {
	var problems []string
	byAction := map[string]*Spec{}
	perCategory := map[string]int{}
	for _, s := range specs {
		perCategory[s.Category]++
		if !nameRe.MatchString(s.Name) {
			problems = append(problems, fmt.Sprintf("%s (%s): name must be lowercase category.action", s.Name, s.where()))
			continue
		}
		if err := checkKeys(s.Defaults); err != "" || slices.Contains(s.Defaults, None) {
			problems = append(problems, fmt.Sprintf("%s (%s): bad default keys %q", s.Name, s.where(), s.Defaults))
		}
		if first, ok := byAction[s.Action]; !ok {
			byAction[s.Action] = s
		} else if !slices.Equal(first.Defaults, s.Defaults) {
			problems = append(problems, fmt.Sprintf(
				"%s (%s) has keys %q but %s (%s) has %q; one action has the same keys in every category, align them or rename one",
				s.Name, s.where(), s.Defaults, first.Name, first.where(), first.Defaults))
		}
	}
	for _, s := range specs {
		if perCategory[s.Category] == 1 {
			problems = append(problems, fmt.Sprintf("%s (%s): only keybind in category %q, is the category a typo?", s.Name, s.where(), s.Category))
		}
	}
	for _, c := range conflicts(specs, func(s *Spec) []string { return s.Defaults }) {
		problems = append(problems, fmt.Sprintf("%s (%s) and %s (%s) both use %q", c.a.Name, c.a.where(), c.b.Name, c.b.where(), c.key))
	}
	return problems
}

// checkKeys reports what is wrong with a list of keys, or "" if nothing.
func checkKeys(keys []string) string {
	if len(keys) == 0 {
		return "needs at least one key, or \"none\" to unbind"
	}
	for _, k := range keys {
		if k == None && len(keys) > 1 {
			return "\"none\" cannot be combined with other keys"
		}
		if k == "" || (k != " " && strings.TrimSpace(k) != k) {
			return fmt.Sprintf("bad key %q", k)
		}
	}
	return ""
}

type conflict struct {
	a, b *Spec
	key  string
}

// conflicts finds keys shared by two keybinds of one category, or listed
// twice by one keybind.
func conflicts(specs []*Spec, keysOf func(*Spec) []string) []conflict {
	var out []conflict
	owner := map[[2]string]*Spec{}
	for _, s := range specs {
		for _, k := range keysOf(s) {
			id := [2]string{s.Category, k}
			if prev, ok := owner[id]; ok {
				out = append(out, conflict{prev, s, k})
				continue
			}
			owner[id] = s
		}
	}
	return out
}

// suggest returns a hint naming the closest known keybind or action.
func suggest(name string, specs []*Spec) string {
	best, bestDist := "", 3
	for _, s := range specs {
		for _, cand := range []string{s.Name, s.Action} {
			if d := distance(name, cand); d < bestDist {
				best, bestDist = cand, d
			}
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf(", did you mean %q?", best)
}

// distance is the Levenshtein distance between a and b.
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
