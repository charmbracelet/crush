package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
)

// handleProvider implements the `provider` builtin.
//
// Usage:
//
//	provider add <id> [--name NAME] [--type TYPE] [--api-key KEY]
//	    [--base-url URL] [--disable true|false] [--flat-rate true|false]
//	    [--discover-models true|false] [--system-prompt-prefix TEXT]
//	    [--default-vision true|false] [--default-audio true|false]
//	    [--extra-header KEY VALUE] [--extra-body JSON]
//	    [--provider-options JSON] [--aws-auth-refresh CMD]
//	    [--tool-alias NAME TOOL] [--tool-param-alias NAME PARAM TOOL_PARAM]
//	provider remove <id>   (alias: rm)
//
// "add" defines or updates a provider; repeated calls with the same <id>
// update the same entry. "remove" removes a provider and all its children.
func handleProvider(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: provider add <id> [flags] | provider remove <id>")
	}

	switch args[1] {
	case "add":
		return providerAdd(b, args, stderr)
	case "remove", "rm":
		return providerRemove(b, args, stderr)
	default:
		return usage(stderr, fmt.Sprintf("provider: unknown subcommand %q (expected add or remove)", args[1]))
	}
}

// providerAddFlags is the declarative flag surface for `provider add`.
var providerAddFlags = []flagSpec{
	{name: "--name", jsonKey: "name", kind: flagString, op: opSet},
	{name: "--type", jsonKey: "type", kind: flagString, op: opSet},
	{name: "--api-key", jsonKey: "api_key", kind: flagString, op: opSet, template: true},
	{name: "--base-url", jsonKey: "base_url", kind: flagString, op: opSet, template: true},
	{name: "--disable", jsonKey: "disable", kind: flagBool, op: opSet},
	{name: "--flat-rate", jsonKey: "flat_rate", kind: flagBool, op: opSet},
	{name: "--discover-models", jsonKey: "discover_models", kind: flagBool, op: opSet},
	{name: "--system-prompt-prefix", jsonKey: "system_prompt_prefix", kind: flagString, op: opSet},
	{name: "--extra-header", child: "extra_headers", kind: flagKeyValue, op: opSetChild, template: true},
	{name: "--extra-body", child: "extra_body", kind: flagJSONObject, op: opMergeChild},
	{name: "--provider-options", child: "provider_options", kind: flagJSONObject, op: opMergeChild},
	{name: "--aws-auth-refresh", jsonKey: "aws_auth_refresh", kind: flagString, op: opSet},
	// --tool-alias NAME TOOL stores raw NAME -> TOOL pairs under
	// tool_aliases. Config loading resolves which side is the built-in tool.
	{name: "--tool-alias", child: "tool_aliases", kind: flagKeyValue, op: opSetChild},
	// --tool-param-alias NAME PARAM TOOL_PARAM maps a parameter name the
	// model sends for alias NAME to the parameter name of the real tool.
	{name: "--tool-param-alias", child: "tool_param_aliases", kind: flagKeyTriple, op: opSetChildMap},
	// --default-vision/--default-audio force capabilities on models
	// discovered from this provider's /v1/models endpoint, for endpoints
	// that omit or misreport modalities.
	{name: "--default-vision", jsonKey: "vision", child: "default_capabilities", kind: flagBool, op: opSetInChild},
	{name: "--default-audio", jsonKey: "audio", child: "default_capabilities", kind: flagBool, op: opSetInChild},
}

func providerAdd(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: provider add <id> [--name NAME] [--type TYPE] [--api-key KEY] [--base-url URL] [--disable true|false] [--flat-rate true|false] [--discover-models true|false] [--system-prompt-prefix TEXT] [--default-vision true|false] [--default-audio true|false] [--extra-header KEY VALUE] [--extra-body JSON] [--provider-options JSON] [--aws-auth-refresh CMD] [--tool-alias NAME TOOL] [--tool-param-alias NAME PARAM TOOL_PARAM]")
	}
	id := args[2]
	slog.Info("Provider defined in shell config", "provider", id)
	p := childMap(b.section("providers"), id)

	if err := applyFlags(providerAddFlags, args, 3, p, "provider add", stderr); err != nil {
		return err
	}
	if err := validateUniqueToolAliases(args, 3, stderr); err != nil {
		return err
	}

	slog.Debug("Provider recorded", "provider", id)
	return nil
}

// validateUniqueToolAliases rejects conflicting repeated --tool-alias flags.
// Repeating the same mapping is harmless; naming a name twice with two
// different targets would silently depend on argument order, so report it.
func validateUniqueToolAliases(args []string, start int, stderr io.Writer) error {
	seen := make(map[string]string)
	seenParams := make(map[string]string)
	for i := start; i < len(args); i++ {
		switch args[i] {
		case "--tool-alias":
			if i+2 >= len(args) {
				return usage(stderr, "provider add: --tool-alias requires a name and a tool")
			}
			name, tool := args[i+1], args[i+2]
			if previous, ok := seen[name]; ok && previous != tool {
				return usage(stderr, fmt.Sprintf("provider add: conflicting tool aliases for %q: %q and %q", name, previous, tool))
			}
			seen[name] = tool
			i += 2
		case "--tool-param-alias":
			if i+3 >= len(args) {
				return usage(stderr, "provider add: --tool-param-alias requires a name and two parameters")
			}
			key := args[i+1] + "." + args[i+2]
			toolParam := args[i+3]
			if previous, ok := seenParams[key]; ok && previous != toolParam {
				return usage(stderr, fmt.Sprintf("provider add: conflicting parameter aliases for %q: %q and %q", key, previous, toolParam))
			}
			seenParams[key] = toolParam
			i += 3
		}
	}
	return nil
}

func providerRemove(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: provider remove <id>")
	}
	id := args[2]
	delete(b.section("providers"), id)
	slog.Info("Provider removed in shell config", "provider", id)
	return nil
}
