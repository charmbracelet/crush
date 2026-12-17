package keybinds

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func testRegistry(t *testing.T, binds map[string][]string) (*registry, map[string]*Spec) {
	t.Helper()
	r := newRegistry()
	specs := map[string]*Spec{}
	for name, keys := range binds {
		specs[name] = r.register(name, keys, "test.go", 1)
	}
	return r, specs
}

func validBinds() map[string][]string {
	return map[string][]string{
		"models.accept":      {"enter", "ctrl+y"},
		"models.close":       {"esc"},
		"permissions.accept": {"enter", "ctrl+y"},
		"permissions.deny":   {"d"},
		"sessions.accept":    {"enter", "ctrl+y"},
		"sessions.next":      {"down", "ctrl+n"},
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()
	r, s := testRegistry(t, validBinds())
	require.Panics(t, func() { s["models.accept"].Keys() })
	require.NoError(t, r.load(nil))
	require.Equal(t, []string{"enter", "ctrl+y"}, s["models.accept"].Keys())
	require.Equal(t, "enter", s["models.accept"].Help())
	require.Equal(t, "↓", s["sessions.next"].Help())
	require.False(t, s["models.accept"].Changed())
	require.Panics(t, func() { r.register("models.late", []string{"x"}, "test.go", 1) })
}

func TestLoadOverrides(t *testing.T) {
	t.Parallel()
	r, s := testRegistry(t, validBinds())
	require.NoError(t, r.load(map[string]Keys{
		"accept":        {"e"},
		"models.accept": {"l", "enter"},
		"sessions.next": {None},
	}))
	require.Equal(t, []string{"l", "enter"}, s["models.accept"].Keys())
	require.Equal(t, []string{"e"}, s["sessions.accept"].Keys())
	require.Equal(t, []string{"e"}, s["permissions.accept"].Keys())
	require.True(t, s["sessions.accept"].Changed())
	require.Empty(t, s["sessions.next"].Keys())
	require.Empty(t, s["sessions.next"].Help())
	require.False(t, s["sessions.next"].Binding("next").Enabled())

	require.True(t, s["sessions.accept"].Matches(stringer("e")))
	require.False(t, s["sessions.accept"].Matches(stringer("enter")))
	require.False(t, s["sessions.next"].Matches(stringer("down")))

	b := s["sessions.accept"].Binding("open")
	require.Equal(t, []string{"e"}, b.Keys())
	require.Equal(t, "e", b.Help().Key)
	require.Equal(t, "open", b.Help().Desc)
}

func TestLoadConfigErrors(t *testing.T) {
	t.Parallel()
	r, s := testRegistry(t, validBinds())

	err := r.load(map[string]Keys{"accept": {"d"}})
	require.ErrorContains(t, err, `permissions.accept and permissions.deny both use "d"`)
	require.ErrorContains(t, err, `set "permissions.accept" separately`)
	require.Panics(t, func() { s["models.accept"].Keys() }, "a failed load resolves nothing")

	err = r.load(map[string]Keys{"models.acept": {"x"}, "acept": {"x"}})
	require.ErrorContains(t, err, `unknown keybind "models.acept", did you mean "models.accept"?`)
	require.ErrorContains(t, err, `unknown keybind "acept", did you mean "accept"?`)

	err = r.load(map[string]Keys{"close": {}, "deny": {"none", "x"}})
	require.ErrorContains(t, err, `"close": needs at least one key`)
	require.ErrorContains(t, err, `"deny": "none" cannot be combined`)
}

func TestCheckDefaults(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		binds map[string][]string
		want  string
	}{
		"bad name": {
			binds: map[string][]string{"Models.Accept": {"a"}, "models.close": {"esc"}},
			want:  "name must be lowercase category.action",
		},
		"action differs between categories": {
			binds: map[string][]string{"models.accept": {"enter"}, "models.close": {"esc"}, "sessions.accept": {"enter", "tab"}, "sessions.close": {"esc"}},
			want:  "one action has the same keys in every category",
		},
		"shared key in category": {
			binds: map[string][]string{"models.accept": {"enter"}, "models.close": {"enter"}},
			want:  `models.accept (test.go:1) and models.close (test.go:1) both use "enter"`,
		},
		"category typo": {
			binds: map[string][]string{"models.accept": {"enter"}, "models.close": {"esc"}, "modles.next": {"down"}},
			want:  `only keybind in category "modles"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _ := testRegistry(t, tc.binds)
			require.Contains(t, panicValue(t, func() { _ = r.load(nil) }), tc.want)
		})
	}
}

func panicValue(t *testing.T, fn func()) (v string) {
	t.Helper()
	defer func() { v, _ = recover().(string) }()
	fn()
	t.Fatal("expected a panic")
	return ""
}

func TestKeysUnmarshal(t *testing.T) {
	t.Parallel()
	var cfg map[string]Keys
	require.NoError(t, json.Unmarshal([]byte(`{"accept":"e","models.accept":["l","enter"]}`), &cfg))
	require.Equal(t, Keys{"e"}, cfg["accept"])
	require.Equal(t, Keys{"l", "enter"}, cfg["models.accept"])
	require.Error(t, json.Unmarshal([]byte(`{"accept":1}`), &cfg))
}

func TestDisplay(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"up": "↑", "shift+down": "shift+↓", "ctrl+left": "ctrl+←", " ": "space",
		"enter": "enter", "ctrl+p": "ctrl+p", "+": "+", "ctrl++": "ctrl++",
		"delete": "del", "pgdown": "pgdn", "upper": "upper",
	} {
		require.Equal(t, want, display(in), in)
	}
}

func TestJoin(t *testing.T) {
	t.Parallel()
	r, _ := testRegistry(t, map[string][]string{"list.up": {"up", "k"}, "list.down": {"down", "j"}})
	require.NoError(t, r.load(nil))
	b := Join("choose", r.specs["list.up"], r.specs["list.down"])
	require.Equal(t, []string{"up", "k", "down", "j"}, b.Keys())
	require.Equal(t, "↑/↓", b.Help().Key)
}

type stringer string

func (s stringer) String() string { return string(s) }
