package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
)

// handlePalette implements the `palette` builtin. It is not named `command`,
// which the shell already has.
//
// Usage:
//
//	palette add <name> [--title TEXT] [--description TEXT] [--command CMD]
//	    [--prompt TEXT] [--param NAME DESC ...] [--required NAME ...]
//	    [--timeout N] [--env KEY VALUE ...] [--disabled true|false]
//	palette remove <name>   (alias: rm)
//
// "add" defines or updates an entry in the command palette; repeated calls
// with the same <name> update the same entry. Choosing the entry asks for each
// --param, then runs CMD with the parameters as shell variables, sends TEXT to
// the agent, or both, in which case TEXT is only sent when CMD succeeds. TEXT
// is expanded like a here-document when it is sent, so single-quote it to
// keep its $param and $(...) for then. "remove" deletes an entry.
func handlePalette(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: palette add <name> --command CMD|--prompt TEXT [flags] | palette remove <name>")
	}

	switch args[1] {
	case "add":
		return paletteAdd(b, args, stderr)
	case "remove", "rm":
		return paletteRemove(b, args, stderr)
	default:
		return usage(stderr, fmt.Sprintf("palette: unknown subcommand %q (expected add or remove)", args[1]))
	}
}

// paletteAddFlags is the declarative flag surface for `palette add`.
var paletteAddFlags = []flagSpec{
	{name: "--title", jsonKey: "title", kind: flagString, op: opSet},
	{name: "--description", jsonKey: "description", kind: flagString, op: opSet},
	{name: "--command", jsonKey: "command", kind: flagString, op: opSet},
	{name: "--prompt", jsonKey: "prompt", kind: flagString, op: opSet},
	{name: "--param", child: "params", kind: flagKeyValue, op: opSetChild},
	{name: "--required", jsonKey: "required", kind: flagString, op: opAppend},
	{name: "--timeout", jsonKey: "timeout", kind: flagInt, op: opSet},
	{name: "--env", child: "env", kind: flagKeyValue, op: opSetChild},
	{name: "--disabled", jsonKey: "disabled", kind: flagBool, op: opSet},
}

func paletteAdd(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: palette add <name> [--title TEXT] [--description TEXT] [--command CMD] [--prompt TEXT] [--param NAME DESC ...] [--required NAME ...] [--timeout N] [--env KEY VALUE ...] [--disabled true|false]")
	}
	name := args[2]
	slog.Info("Palette command defined in shell config", "command", name)
	p := childMap(b.section("palette_commands"), name)
	before := sourced(p)

	if err := applyFlags(paletteAddFlags, args, 3, p, "palette add", stderr); err != nil {
		return err
	}
	// What the entry runs is required once every config is merged, not
	// here, so a crushrc can retitle a plugin's entry without repeating it.
	if sourced(p) != before {
		p["source"] = b.source
	}

	slog.Debug("Palette command recorded", "command", name)
	return nil
}

func paletteRemove(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: palette remove <name>")
	}
	name := args[2]
	delete(b.section("palette_commands"), name)
	slog.Info("Palette command removed in shell config", "command", name)
	return nil
}
