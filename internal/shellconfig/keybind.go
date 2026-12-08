package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/charmbracelet/crush/internal/keybind"
)

// handleKeybind implements the `keybind` builtin.
//
// Usage: keybind <action> <key...>
//
//	keybind leader <key>
func handleKeybind(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 3 {
		return usage(stderr, "usage: keybind <action> <key...> | keybind leader <key>")
	}

	action := args[1]
	keys := args[2:]
	o := b.section("options")
	tui := childMap(o, "tui")

	if action == "leader" {
		if len(keys) != 1 {
			return usage(stderr, "usage: keybind leader <key>")
		}
		tui["leader"] = keys[0]
		slog.Info("Keybind leader set in shell config", "key", keys[0])
		return nil
	}

	if !keybind.IsAction(action) {
		return usage(stderr, fmt.Sprintf("keybind: unknown action %q, expected one of %s", action, strings.Join(keybind.Actions, ", ")))
	}
	if _, _, _, err := keybind.Parse(keys); err != nil {
		return usage(stderr, fmt.Sprintf("keybind: invalid binding for %q: %v", action, err))
	}

	kb := childMap(tui, "keybindings")
	kb[action] = strings.Join(keys, " ")
	slog.Info("Keybind set in shell config", "action", action, "keys", kb[action])
	return nil
}
