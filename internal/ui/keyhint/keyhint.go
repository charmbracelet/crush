// Package keyhint renders keyboard shortcut hints with display-ready
// modifier labels. Only the displayed label changes; key matching always uses
// the raw binding.
//
// With glyphs on, the modifiers a binding spells out become the glyphs macOS
// uses: control is ⌃ (U+2303), option is ⌥ (U+2325), and shift is ⇧ (U+21E7),
// so "ctrl+shift+v" is shown as "⌃⇧v" and "alt+enter" as "⌥enter". Command
// (⌘) is deliberately not used: macOS and terminal emulators consume Command
// shortcuts before they reach the application, so the displayed modifier has
// to match the key users actually press. The glyphs are plain Unicode rather
// than Nerd Font symbols, so they need no patched font.
//
// Glyphs are the default on macOS only. The tui.key_glyphs option overrides
// that in either direction; Configure applies it once, before any hint is
// rendered.
package keyhint

import (
	"runtime"
	"strings"
	"sync/atomic"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"

	"github.com/charmbracelet/crush/internal/config"
)

// modifierGlyphs maps each modifier name a binding spells out to the glyph
// that replaces it.
var modifierGlyphs = map[string]string{
	"ctrl":  "⌃",
	"alt":   "⌥",
	"shift": "⇧",
}

// glyphs is whether hints use modifier glyphs. It starts as the platform
// default and Configure applies the user's option on top. Label reads it on
// the render path while tests flip it beside that, hence the atomic.
var glyphs atomic.Bool

func init() {
	// The platform default stands until Configure applies the user's option.
	glyphs.Store(runtime.GOOS == "darwin")
}

// Configure applies cfg's tui.key_glyphs option for the rest of the process.
// A nil cfg, or one that leaves the option unset, keeps the platform default:
// glyphs on macOS and spelled-out names elsewhere.
func Configure(cfg *config.Config) {
	on := runtime.GOOS == "darwin"
	if cfg != nil && cfg.Options != nil && cfg.Options.TUI != nil && cfg.Options.TUI.KeyGlyphs != nil {
		on = *cfg.Options.TUI.KeyGlyphs
	}
	glyphs.Store(on)
}

// Label rewrites the modifier names in a key hint for display and leaves
// every other spelling as it is. Key matching must use the raw binding
// instead.
func Label(label string) string {
	if !glyphs.Load() {
		return label
	}
	return labelWithGlyphs(label)
}

// labelWithGlyphs replaces each whole-word modifier name in label with its
// glyph and drops the "+" that joined it to what follows, so "ctrl+shift+v"
// becomes "⌃⇧v". Matching whole words keeps a name from matching inside a
// longer one, and dropping only a modifier's "+" keeps the placeholder
// separator in labels such as "ctrl+r+{i}".
func labelWithGlyphs(label string) string {
	var b strings.Builder
	b.Grow(len(label))
	for i := 0; i < len(label); {
		if !isASCIILetter(label[i]) {
			b.WriteByte(label[i])
			i++
			continue
		}
		start := i
		for i < len(label) && isASCIILetter(label[i]) {
			i++
		}
		glyph, ok := modifierGlyphs[strings.ToLower(label[start:i])]
		if !ok {
			b.WriteString(label[start:i])
			continue
		}
		b.WriteString(glyph)
		if i < len(label) && label[i] == '+' {
			i++
		}
	}
	return b.String()
}

// isASCIILetter reports whether c can be part of a modifier name. Every other
// byte, including each byte of a multi-byte rune such as "↑", is copied as
// is.
func isASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// relabelBinding returns b with its help key label rewritten for display. The
// actual keys and enabled state are preserved.
func relabelBinding(b key.Binding) key.Binding {
	h := b.Help()
	if h.Key == "" {
		return b
	}
	b.SetHelp(Label(h.Key), h.Desc)
	return b
}

// relabelAll returns copies of the bindings with display-ready help labels.
// A nil slice stays nil so help views can skip empty groups, and with glyphs
// off the original slice is returned.
func relabelAll(bindings []key.Binding) []key.Binding {
	if !glyphs.Load() || bindings == nil {
		return bindings
	}
	out := make([]key.Binding, len(bindings))
	for i, b := range bindings {
		out[i] = relabelBinding(b)
	}
	return out
}

// Wrap returns km with display-ready key labels, to be rendered by
// help.Model. With glyphs off it returns km unchanged.
//
// Every help view must be rendered through Wrap (or Label for hand-built
// hint lines); key matching must never go through either.
func Wrap(km help.KeyMap) help.KeyMap {
	if !glyphs.Load() {
		return km
	}
	return wrapped{km}
}

// wrapped rewrites the key labels of an embedded help.KeyMap.
type wrapped struct {
	help.KeyMap
}

// ShortHelp implements help.KeyMap.
func (w wrapped) ShortHelp() []key.Binding {
	return relabelAll(w.KeyMap.ShortHelp())
}

// FullHelp implements help.KeyMap.
func (w wrapped) FullHelp() [][]key.Binding {
	groups := w.KeyMap.FullHelp()
	if groups == nil {
		return nil
	}
	out := make([][]key.Binding, len(groups))
	for i, group := range groups {
		out[i] = relabelAll(group)
	}
	return out
}
