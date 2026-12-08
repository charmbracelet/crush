// Package keybind defines the canonical action IDs and the token
// parsing used to rebind TUI keys from configuration.
package keybind

import (
	"fmt"
	"strings"
)

// Actions is the canonical list of rebindable keybinding actions.
var Actions = []string{
	"quit",
	"help",
	"commands",
	"models",
	"effort",
	"suspend",
	"sessions",
	"tab",
	"toggle_yolo",
	"shift_tab",
	"new_session",
	"add_attachment",
	"cancel",
	"background",
	"details",
	"toggle_pills",
	"toggle_sidebar",
	"copy",
	"expand",
	"open",
	"peek",
	"focus_sidebar",
	"focus_chat",
	"editor_send",
	"editor_open_editor",
	"editor_newline",
	"editor_add_image",
	"editor_paste_image",
	"editor_paste_text",
	"editor_mention",
	"editor_commands",
	"editor_attachment_delete",
	"editor_escape",
	"editor_history_prev",
	"editor_history_next",
	"editor_copy_selection",
	"editor_cut_selection",
	"editor_select_all",
}

// IsAction reports whether name is a known rebindable action.
func IsAction(name string) bool {
	for _, a := range Actions {
		if a == name {
			return true
		}
	}
	return false
}

// Parse splits a binding specification into its direct keys, or a
// leader chord when the first token is "leader".
func Parse(tokens []string) (direct []string, leaderKey string, isLeader bool, err error) {
	if len(tokens) == 0 {
		return nil, "", false, fmt.Errorf("keybinding is empty")
	}
	for _, tok := range tokens {
		if strings.TrimSpace(tok) == "" {
			return nil, "", false, fmt.Errorf("keybinding contains an empty key")
		}
	}
	if tokens[0] == "leader" {
		if len(tokens) != 2 {
			return nil, "", false, fmt.Errorf(
				"leader keybinding requires exactly one key after leader, got %d",
				len(tokens)-1)
		}
		return nil, tokens[1], true, nil
	}
	return tokens, "", false, nil
}
