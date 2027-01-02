package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
)

// handleWebSearch implements the `websearch` builtin.
//
// Usage:
//
//	websearch use <provider>
//	websearch add <name> [--url URL] [--api-key KEY] [--header KEY VALUE ...]
//	    [--body JQ] [--results JQ] [--paid true|false]
//	websearch remove <name>   (alias: rm)
//
// "use" picks the provider the web_search tool searches with: duckduckgo
// (the free default), a built-in API provider such as kagi or brave, or one
// declared with "add". "add" defines a provider, or overrides fields of a
// built-in one (e.g. its --api-key); repeated calls with the same <name>
// update the same entry. "remove" deletes a definition.
func handleWebSearch(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: websearch use <provider> | websearch add <name> [flags] | websearch remove <name>")
	}

	switch args[1] {
	case "use":
		return webSearchUse(b, args, stderr)
	case "add":
		return webSearchAdd(b, args, stderr)
	case "remove", "rm":
		return webSearchRemove(b, args, stderr)
	default:
		return usage(stderr, fmt.Sprintf("websearch: unknown subcommand %q (expected use, add, or remove)", args[1]))
	}
}

// webSearchAddFlags is the declarative flag surface for `websearch add`.
var webSearchAddFlags = []flagSpec{
	{name: "--url", jsonKey: "url", kind: flagString, op: opSet, template: true},
	{name: "--api-key", jsonKey: "api_key", kind: flagString, op: opSet, template: true},
	{name: "--header", child: "headers", kind: flagKeyValue, op: opSetChild, template: true},
	{name: "--body", jsonKey: "body", kind: flagString, op: opSet},
	{name: "--results", jsonKey: "results", kind: flagString, op: opSet},
	{name: "--paid", jsonKey: "paid", kind: flagBool, op: opSet},
}

// webSearchSection returns tools.web_search, creating it as needed.
func webSearchSection(b *ConfigBuilder) map[string]any {
	return childMap(b.section("tools"), "web_search")
}

func webSearchUse(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) != 3 {
		return usage(stderr, "usage: websearch use <provider>")
	}
	webSearchSection(b)["provider"] = args[2]
	slog.Info("Web search provider selected in shell config", "provider", args[2])
	return nil
}

func webSearchAdd(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: websearch add <name> [--url URL] [--api-key KEY] [--header KEY VALUE ...] [--body JQ] [--results JQ] [--paid true|false]")
	}
	name := args[2]
	p := childMap(childMap(webSearchSection(b), "providers"), name)
	if err := applyFlags(webSearchAddFlags, args, 3, p, "websearch add", stderr); err != nil {
		return err
	}
	slog.Info("Web search provider defined in shell config", "name", name)
	return nil
}

func webSearchRemove(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: websearch remove <name>")
	}
	name := args[2]
	delete(childMap(webSearchSection(b), "providers"), name)
	slog.Info("Web search provider removed in shell config", "name", name)
	return nil
}
