package lua

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	glua "github.com/yuin/gopher-lua"
)

// Shortcut is a key that a plugin gave a meaning.
type Shortcut struct {
	// Key is spelled as Bubble Tea reports it. Keys that are pressed one
	// after another have spaces between them.
	Key         string
	Description string
	// Plugin is the name of the plugin.
	Plugin string
	// Command is the command it stands for, or "" if it runs a function of
	// its own, see [Manager.PressKey].
	Command string
}

type shortcut struct {
	Shortcut
	p    *Plugin
	run  *glua.LFunction // nil for a command's
	when *condition
}

func (s *shortcut) what() string { return fmt.Sprintf("the %q key", s.Key) }

// Shortcuts returns the keys that plugins use at the moment, in the order
// they were registered. The last plugin to ask for a key has it.
func (m *Manager) Shortcuts() []Shortcut {
	if m == nil {
		return nil
	}
	var shortcuts []Shortcut
	for _, s := range m.activeShortcuts((*condition).met) {
		shortcuts = append(shortcuts, s.Shortcut)
	}
	return shortcuts
}

func (m *Manager) activeShortcuts(active func(when *condition) bool) []*shortcut {
	return newest(m.shortcuts.all(), func(s *shortcut) (string, bool) { return s.Key, active(s.when) })
}

// PressKey runs what a plugin wants to happen on key, without waiting for
// it.
func (m *Manager) PressKey(key string) {
	if m == nil || m.swap.postpone(func() { m.pressKey(key) }) {
		return
	}
	m.pressKey(key)
}

func (m *Manager) pressKey(key string) {
	for _, s := range m.activeShortcuts((*condition).mayBeMet) {
		if s.Key == key && s.run != nil {
			s.p.runLater(s.what(), s.run, nil)
		}
	}
}

// newest returns the last of the entries that share a key, in their order.
// Entries for which key reports false don't count.
func newest[T any](entries []T, key func(T) (string, bool)) []T {
	seen := make(map[string]bool)
	var kept []T
	for _, e := range slices.Backward(entries) {
		if k, ok := key(e); ok && !seen[k] {
			seen[k] = true
			kept = append(kept, e)
		}
	}
	slices.Reverse(kept)
	return kept
}

// addKey implements crush.key(key, fn | { description, when, run }).
func (p *Plugin) addKey(L *glua.LState) int {
	name, err := parseShortcut(L.CheckString(1))
	if err != nil {
		L.ArgError(1, err.Error())
	}
	s := spec{table: runOrTable(L, 2)}
	k := &shortcut{p: p, Shortcut: Shortcut{Key: name, Description: oneLine(s.str("description", "")), Plugin: p.name}, run: s.fn("run")}
	when := s.fn("when")
	if err := s.done(); err != nil {
		L.ArgError(2, err.Error())
	}
	if k.run == nil {
		L.ArgError(2, "run is missing, the function to call")
	}
	k.when = p.newCondition(L, k.what(), when)
	remove := p.addShortcut(k)
	L.Push(p.newHandle(L, p.keep(func() {
		remove()
		k.when.forget()
	}), nil))
	return 1
}

// addShortcut registers a shortcut and returns how to take it back.
func (p *Plugin) addShortcut(s *shortcut) (remove func()) {
	for _, other := range p.m.shortcuts.all() {
		if other.Key == s.Key {
			p.m.log(slog.LevelInfo, "Shortcut taken over by another", "key", s.Key, "from", other.Plugin, "by", s.Plugin)
		}
	}
	return register(p, &p.m.shortcuts, s)
}

// reservedKeys work whatever plugins do, so that none can lock the user out.
var reservedKeys = map[string]struct{ action, does string }{
	"ctrl+c":  {"quit", "quits"},
	"enter":   {"send", "sends the prompt"},
	"esc":     {"cancel", "cancels"},
	"alt+esc": {"cancel", "cancels"},
}

// parseShortcut reads a key for a plugin of its own. Several keys with spaces
// between them are pressed one after another.
func parseShortcut(key string) (string, error) {
	steps := strings.Fields(key)
	if len(steps) == 0 {
		return "", errors.New(`the key is empty; write one such as "ctrl+shift+d", "alt+x" or "f5"`)
	}
	for i, step := range steps {
		name, types, err := parseKey(step)
		if err != nil {
			return "", err
		}
		if reserved, ok := reservedKeys[name]; ok {
			return "", fmt.Errorf("%s always %s; plugins can have any key but ctrl+c, enter and esc", name, reserved.does)
		}
		if types && i == 0 {
			return "", fmt.Errorf("%q could no longer be typed if it were a shortcut; add a modifier, as in %q or %q", step, "ctrl+"+strings.ToLower(name), "alt+"+strings.ToLower(name))
		}
		steps[i] = name
	}
	return strings.Join(steps, " "), nil
}

// keyModifiers are in the order in which Bubble Tea writes them.
var keyModifiers = []string{"ctrl", "alt", "shift", "meta", "hyper", "super"}

// keyNames are the keys that have a name instead of a character, spelled as
// Bubble Tea does.
var keyNames = sync.OnceValue(func() []string {
	names := make([]string, 0, 100)
	add := func(first, last rune) {
		for code := first; code <= last; code++ {
			names = append(names, uv.Key{Code: code}.Keystroke())
		}
	}
	for _, code := range []rune{uv.KeyEnter, uv.KeyTab, uv.KeyEscape, uv.KeySpace, uv.KeyBackspace} {
		add(code, code)
	}
	add(uv.KeyUp, uv.KeyEnd)
	add(uv.KeyF1, uv.KeyF63)
	add(uv.KeyPrintScreen, uv.KeyMute)
	return names
})

// parseKey reads one key as people write it and returns it as Bubble Tea
// reports it: lower case, with the modifiers in their order. types is true for
// a key that puts a character into the editor.
func parseKey(key string) (name string, types bool, err error) {
	parts := strings.Split(key, "+")
	base, given := parts[len(parts)-1], parts[:len(parts)-1]
	if base == "" && len(given) > 0 && given[len(given)-1] == "" {
		// The plus sign itself, as in "ctrl++".
		base, given = "+", given[:len(given)-1]
	}
	mods := slices.DeleteFunc(slices.Clone(keyModifiers), func(mod string) bool {
		return !slices.ContainsFunc(given, func(g string) bool { return strings.EqualFold(g, mod) })
	})
	for _, g := range given {
		if g = strings.ToLower(g); !slices.Contains(keyModifiers, g) {
			return "", false, fmt.Errorf("%q in %q is not a modifier%s; those are %s", g, key, suggest(g, keyModifiers), joinWords(keyModifiers))
		}
	}
	onlyShift := len(mods) == 1 && mods[0] == "shift"
	types = len(mods) == 0 || onlyShift
	if lower := strings.ToLower(base); slices.Contains(keyNames(), lower) {
		return strings.Join(append(mods, lower), "+"), types && lower == "space", nil
	}
	if r, size := utf8.DecodeRuneInString(base); size == 0 || size != len(base) || r == utf8.RuneError || !unicode.IsPrint(r) {
		return "", false, fmt.Errorf("there is no key %q%s; a key is a character or one of enter, tab, esc, space, backspace, delete, insert, up, down, left, right, home, end, pgup, pgdown and f1 to f63, with ctrl+, alt+ or shift+ in front", base, suggest(base, keyNames()))
	}
	if !types {
		return strings.Join(append(mods, strings.ToLower(base)), "+"), false, nil
	}
	if onlyShift {
		// Terminals report the character that this types.
		upper := strings.ToUpper(base)
		if upper == strings.ToLower(base) {
			return "", false, fmt.Errorf("what %q types depends on the keyboard; write that character instead", key)
		}
		base = upper
	}
	return base, true, nil
}

// KeyPlaces are the parts of the main screen in which a key works.
type KeyPlaces uint8

// Values of [KeyPlaces].
const (
	KeyInEditor      KeyPlaces = 1 << iota
	KeyInAttachments           // while the keyboard is on the attachments above the editor
	KeyInChat
	KeyInSidebar

	keyAnywhere = KeyInEditor | KeyInChat | KeyInSidebar
)

// slashAction opens the commands with "/" while the editor is empty, so its
// key can still be typed.
const slashAction = "commands_in_empty_editor"

// KeyActions are the names that Crush's own actions have in crush.keys, with
// where their keys work. The UI has a binding for each.
var KeyActions = map[string]KeyPlaces{
	"cancel":           keyAnywhere,
	"change_focus":     keyAnywhere,
	"commands":         keyAnywhere,
	slashAction:        KeyInEditor,
	"help":             keyAnywhere,
	"models":           keyAnywhere,
	"modes":            keyAnywhere,
	"new_session":      KeyInEditor | KeyInChat,
	"next_mode":        KeyInEditor | KeyInChat,
	"quit":             keyAnywhere | KeyInAttachments,
	"scroll_to_latest": keyAnywhere,
	"sessions":         keyAnywhere,
	"suspend":          keyAnywhere,
	"toggle_details":   keyAnywhere,
	"toggle_sidebar":   keyAnywhere,
	"toggle_tasks":     keyAnywhere,
	"toggle_yolo":      keyAnywhere,

	"add_image":       KeyInEditor,
	"copy_selection":  KeyInEditor,
	"cut_selection":   KeyInEditor,
	"newline":         KeyInEditor,
	"next_prompt":     KeyInEditor,
	"open_editor":     KeyInEditor,
	"paste_image":     KeyInEditor,
	"paste_text":      KeyInEditor,
	"previous_prompt": KeyInEditor,
	"select_all":      KeyInEditor,
	"send":            KeyInEditor,

	"delete_all_attachments": KeyInAttachments,
	"delete_attachment":      KeyInEditor,
	"next_attachment":        KeyInAttachments,
	"open_attachment":        KeyInAttachments,
	"previous_attachment":    KeyInAttachments,
	"remove_attachment":      KeyInAttachments,
	"select_attachments":     KeyInEditor | KeyInAttachments,

	"copy_message":     KeyInChat,
	"expand":           KeyInChat,
	"focus_chat":       KeyInSidebar,
	"focus_sidebar":    KeyInChat,
	"half_page_down":   KeyInChat,
	"half_page_up":     KeyInChat,
	"next_message":     KeyInChat,
	"next_tasks":       KeyInChat | KeyInSidebar,
	"page_down":        KeyInChat,
	"page_up":          KeyInChat,
	"previous_message": KeyInChat,
	"previous_tasks":   KeyInChat | KeyInSidebar,
	"scroll_down":      KeyInChat | KeyInSidebar,
	"scroll_left":      KeyInChat,
	"scroll_right":     KeyInChat,
	"scroll_to_bottom": KeyInChat | KeyInSidebar,
	"scroll_to_top":    KeyInChat | KeyInSidebar,
	"scroll_up":        KeyInChat | KeyInSidebar,
}

// binding is what a plugin assigned to one of crush.keys.
type binding struct {
	action string
	keys   []string // none to unbind the action
}

// Bindings returns the keys that plugins gave to Crush's own actions, by the
// action's name. An action without keys is unbound. The last plugin that
// binds an action decides.
func (m *Manager) Bindings() map[string][]string {
	if m == nil {
		return nil
	}
	bindings := make(map[string][]string)
	for _, b := range m.bindings.all() {
		bindings[b.action] = b.keys
	}
	return bindings
}

// SetKeys tells plugins which keys the UI has for its actions, see
// [KeyActions].
func (m *Manager) SetKeys(keys map[string][]string) {
	if m != nil && m.keys.Swap(&keys) == nil {
		close(m.keysKnown)
	}
}

// currentKeys returns the keys of Crush's actions. Those that plugins bound
// count at once, not only when the UI has got to it.
func (m *Manager) currentKeys() map[string][]string {
	keys := make(map[string][]string)
	if known := m.keys.Load(); known != nil {
		maps.Copy(keys, *known)
	}
	maps.Copy(keys, m.Bindings())
	return keys
}

// newKeys returns crush.keys. Assigning a key, a list of keys or false to a
// field binds or unbinds the action of that name, and nil takes that back.
// Reading a field returns the list of keys, and calling the table all of them.
func (p *Plugin) newKeys(L *glua.LState) *glua.LTable {
	bound := make(map[string]func()) // how to take back what this plugin bound
	meta := L.NewTable()
	meta.RawSetString("__newindex", L.NewFunction(func(L *glua.LState) int {
		action := checkAction(L, L.Get(2))
		keys, err := readBinding(action, L.Get(3))
		if err != nil {
			L.RaiseError("crush.keys.%s: %s", action, err.Error())
		}
		old := bound[action]
		delete(bound, action)
		if L.Get(3) != glua.LNil {
			bound[action] = p.keep(register(p, &p.m.bindings, &binding{action: action, keys: keys}))
		}
		if old != nil {
			old()
		}
		return 0
	}))
	meta.RawSetString("__index", L.NewFunction(func(L *glua.LState) int {
		action := checkAction(L, L.Get(2))
		L.Push(toLua(L, p.checkKeys(L)[action]))
		return 1
	}))
	meta.RawSetString("__call", L.NewFunction(func(L *glua.LState) int {
		L.Push(mapToLua(L, p.checkKeys(L)))
		return 1
	}))
	keys := L.NewTable()
	L.SetMetatable(keys, meta)
	return keys
}

// checkKeys returns the keys of Crush's actions, waiting for the UI to say
// which it has while Crush starts.
func (p *Plugin) checkKeys(L *glua.LState) map[string][]string {
	if p.m.keys.Load() == nil {
		if L.Context().Value(loadingKey{}) != nil {
			L.RaiseError("%s", errLoading.Error())
		}
		if p.m.opts.Interactive {
			p.release(L, func(ctx context.Context) {
				select {
				case <-p.m.keysKnown:
				case <-ctx.Done():
				}
			})
		}
	}
	return p.m.currentKeys()
}

func checkAction(L *glua.LState, value glua.LValue) string {
	action := keyString(value)
	if _, ok := KeyActions[action]; !ok {
		actions := slices.Sorted(maps.Keys(KeyActions))
		L.RaiseError("there is no action %q in crush.keys%s; the actions are %s", action, suggest(action, actions), joinWords(actions))
	}
	return action
}

// readBinding reads what is assigned to an action of Crush's.
func readBinding(action string, value glua.LValue) ([]string, error) {
	var keys []string
	switch v := value.(type) {
	case *glua.LNilType:
		return nil, nil
	case glua.LBool:
		if v {
			return nil, errors.New("expected a key, a list of keys, or false for none")
		}
	default:
		var err error
		if keys, err = stringsFromLua(value); err != nil {
			return nil, err
		}
	}
	for i, key := range keys {
		name, types, err := parseKey(key)
		if err != nil {
			return nil, err
		}
		inEditor := KeyActions[action]&KeyInEditor != 0
		if types && inEditor && action != slashAction {
			return nil, fmt.Errorf("%q could no longer be typed; add a modifier, as in %q", key, "ctrl+"+strings.ToLower(name))
		}
		if reserved, ok := reservedKeys[name]; ok && reserved.action != action {
			// Outside the editor nothing is sent, and a plugin that has
			// something else send can use enter for a new line.
			if name != "enter" || inEditor && action != "newline" {
				return nil, fmt.Errorf("%s always %s", name, reserved.does)
			}
		}
		keys[i] = name
	}
	if len(keys) == 0 && slices.Contains([]string{"cancel", "quit", "send"}, action) {
		return nil, errors.New("this action needs a key")
	}
	// These work besides whatever else is bound.
	var always []string
	switch action {
	case "cancel":
		always = []string{"esc", "alt+esc"}
	case "quit":
		always = []string{"ctrl+c"}
	}
	for _, key := range always {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}
