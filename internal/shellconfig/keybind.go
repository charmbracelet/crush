package shellconfig

import (
	"context"
	"io"
)

// handleKeybind implements the `keybind` builtin.
//
// Usage:
//
//	keybind <action|category.action> <key> [<key> ...]
//
// A bare action such as "accept" rebinds it in every category;
// "category.action" such as "models.accept" overrides it in one place. The
// keys replace the defaults, and "none" unbinds. Names and conflicts are
// checked when the keybinds load, as for crush.json.
func handleKeybind(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 3 {
		return usage(stderr, "usage: keybind <action|category.action> <key> [<key> ...]")
	}
	keys := make([]any, 0, len(args)-2)
	for _, k := range args[2:] {
		keys = append(keys, k)
	}
	b.section("keybinds")[args[1]] = keys
	return nil
}
