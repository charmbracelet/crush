package completions

import (
	"charm.land/bubbles/v2/key"

	k "github.com/charmbracelet/crush/internal/keybinds"
)

// KeyMap defines the key bindings for the completions component.
type KeyMap struct {
	Down,
	Up,
	Select,
	Cancel key.Binding
	DownInsert,
	UpInsert key.Binding
}

var (
	downKey           = k.Keybind("completions.move_down", "down")
	upKey             = k.Keybind("completions.move_up", "up")
	completeKey       = k.Keybind("completions.complete", "enter", "tab", "ctrl+y")
	cancelKey         = k.Keybind("completions.cancel", "esc", "alt+esc")
	insertNextKey     = k.Keybind("completions.insert_next", "ctrl+n")
	insertPreviousKey = k.Keybind("completions.insert_previous", "ctrl+p")
)

// DefaultKeyMap returns the default key bindings for completions.
func DefaultKeyMap() KeyMap {
	return KeyMap{
		Down:       downKey.Binding("move down"),
		Up:         upKey.Binding("move up"),
		Select:     completeKey.Binding("select"),
		Cancel:     cancelKey.Binding("cancel"),
		DownInsert: insertNextKey.Binding("insert next"),
		UpInsert:   insertPreviousKey.Binding("insert previous"),
	}
}

// KeyBindings returns all key bindings as a slice.
func (km KeyMap) KeyBindings() []key.Binding {
	return []key.Binding{
		km.Down,
		km.Up,
		km.Select,
		km.Cancel,
	}
}

// FullHelp returns the full help for the key bindings.
func (km KeyMap) FullHelp() [][]key.Binding {
	m := [][]key.Binding{}
	slice := km.KeyBindings()
	for i := 0; i < len(slice); i += 4 {
		end := min(i+4, len(slice))
		m = append(m, slice[i:end])
	}
	return m
}

// ShortHelp returns the short help for the key bindings.
func (km KeyMap) ShortHelp() []key.Binding {
	return []key.Binding{
		km.Up,
		km.Down,
	}
}
