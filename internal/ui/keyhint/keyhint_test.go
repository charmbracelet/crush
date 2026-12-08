package keyhint

import (
	"runtime"
	"testing"

	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// setGlyphs forces the label mode for the test and puts the platform default
// back afterwards.
func setGlyphs(t *testing.T, on bool) {
	t.Helper()
	glyphs.Store(on)
	t.Cleanup(func() { Configure(nil) })
}

func TestLabel(t *testing.T) {
	setGlyphs(t, true)

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"single modifier", "ctrl+p", "⌃p"},
		{"stacked modifiers", "ctrl+shift+v", "⌃⇧v"},
		{"alt", "alt+enter", "⌥enter"},
		{"shift", "shift+tab", "⇧tab"},
		{"composite label", "y/Y/ctrl+c", "y/Y/⌃c"},
		{"modifier after a key", "↑/shift+tab", "↑/⇧tab"},
		{"placeholder", "ctrl+r+{i}", "⌃r+{i}"},
		{"bare modifier", "ctrl", "⌃"},
		{"modifier in a sentence", "press ctrl+c twice.", "press ⌃c twice."},
		{"capitalized modifier", "Ctrl+Shift+V", "⌃⇧V"},
		{"unrelated key", "enter", "enter"},
		{"already a word label", "control+p", "control+p"},
		{"modifier name inside a word", "alternative", "alternative"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, Label(tt.in))
		})
	}
}

func TestLabelWithoutGlyphs(t *testing.T) {
	setGlyphs(t, false)

	require.Equal(t, "ctrl+shift+v", Label("ctrl+shift+v"))
	require.Equal(t, "alt+enter", Label("alt+enter"))
	require.Equal(t, "y/Y/ctrl+c", Label("y/Y/ctrl+c"))
}

func TestLabelIsIdempotent(t *testing.T) {
	setGlyphs(t, true)

	require.Equal(t, "⌃⇧v", Label(Label("ctrl+shift+v")),
		"labeling an already-labeled hint must not change it again")
}

func TestRelabelPreservesKeysAndState(t *testing.T) {
	setGlyphs(t, true)

	b := key.NewBinding(
		key.WithKeys("ctrl+shift+v"),
		key.WithHelp("ctrl+shift+v", "paste text"),
	)
	got := relabelBinding(b)

	require.Equal(t, []string{"ctrl+shift+v"}, got.Keys())
	require.Equal(t, "⌃⇧v", got.Help().Key)
	require.Equal(t, "paste text", got.Help().Desc)
	require.True(t, got.Enabled())

	require.Equal(t, "ctrl+shift+v", b.Help().Key, "the original binding must not be mutated")
}

func TestRelabelPreservesDisabledState(t *testing.T) {
	setGlyphs(t, true)

	b := key.NewBinding(
		key.WithKeys("ctrl+p"),
		key.WithHelp("ctrl+p", "commands"),
		key.WithDisabled(),
	)
	require.False(t, relabelBinding(b).Enabled())
}

func TestRelabelWithoutHelp(t *testing.T) {
	setGlyphs(t, true)

	b := key.NewBinding(key.WithKeys("ctrl+p"))
	require.Equal(t, b, relabelBinding(b))
}

func TestRelabelAll(t *testing.T) {
	setGlyphs(t, true)

	in := []key.Binding{
		key.NewBinding(key.WithKeys("ctrl+a"), key.WithHelp("ctrl+a", "first")),
		key.NewBinding(key.WithKeys("alt+b"), key.WithHelp("alt+b", "second")),
	}
	got := relabelAll(in)
	require.Len(t, got, 2)
	require.Equal(t, "⌃a", got[0].Help().Key)
	require.Equal(t, "⌥b", got[1].Help().Key)

	require.Nil(t, relabelAll(nil))
	require.Empty(t, relabelAll([]key.Binding{}))

	setGlyphs(t, false)
	require.Equal(t, in, relabelAll(in), "without glyphs the bindings come back unchanged")
}

type testKeyMap struct{}

func (testKeyMap) ShortHelp() []key.Binding {
	return []key.Binding{
		key.NewBinding(key.WithKeys("ctrl+p"), key.WithHelp("ctrl+p", "commands")),
	}
}

func (testKeyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{
			key.NewBinding(key.WithKeys("ctrl+p"), key.WithHelp("ctrl+p", "commands")),
		},
		nil,
	}
}

func TestWrap(t *testing.T) {
	setGlyphs(t, true)

	km := Wrap(testKeyMap{})

	short := km.ShortHelp()
	require.Len(t, short, 1)
	require.Equal(t, "⌃p", short[0].Help().Key)

	full := km.FullHelp()
	require.Len(t, full, 2)
	require.Equal(t, "⌃p", full[0][0].Help().Key)
	require.Nil(t, full[1], "nil groups must stay nil")
}

func TestWrapWithoutGlyphs(t *testing.T) {
	setGlyphs(t, false)

	km := Wrap(testKeyMap{})
	require.Equal(t, testKeyMap{}, km, "the keymap must come back unchanged")
	require.Equal(t, "ctrl+p", km.ShortHelp()[0].Help().Key)
	require.Equal(t, "ctrl+p", km.FullHelp()[0][0].Help().Key)
}

type nilFullHelpKeyMap struct{ testKeyMap }

func (nilFullHelpKeyMap) FullHelp() [][]key.Binding { return nil }

func TestWrapNilFullHelp(t *testing.T) {
	setGlyphs(t, true)

	require.Nil(t, Wrap(nilFullHelpKeyMap{}).FullHelp(),
		"a keymap without full help must stay nil")
}

func TestConfigure(t *testing.T) {
	t.Cleanup(func() { Configure(nil) })
	platformDefault := runtime.GOOS == "darwin"
	on, off := true, false

	tests := []struct {
		name string
		cfg  *config.Config
		want bool
	}{
		{"nil config", nil, platformDefault},
		{"nil options", &config.Config{}, platformDefault},
		{"nil tui options", &config.Config{Options: &config.Options{}}, platformDefault},
		{"unset option", &config.Config{Options: &config.Options{TUI: &config.TUIOptions{}}}, platformDefault},
		{"option on", &config.Config{Options: &config.Options{TUI: &config.TUIOptions{KeyGlyphs: &on}}}, true},
		{"option off", &config.Config{Options: &config.Options{TUI: &config.TUIOptions{KeyGlyphs: &off}}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			Configure(tt.cfg)

			require.Equal(t, tt.want, glyphs.Load())
			require.Equal(t, tt.want, Label("ctrl") == "⌃", "Label must follow the option")
		})
	}
}
