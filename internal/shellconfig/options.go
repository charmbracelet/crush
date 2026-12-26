package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"

	"github.com/charmbracelet/crush/internal/shell"
	oteltrace "github.com/charmbracelet/crush/internal/tracing"
)

// handleOption implements the `option` builtin.
//
// Usage: option <key> <value>
//
// Sets a single option field. The key is a kebab-case name; for list fields
// (context-path, disable-skill, etc.) each call appends to the list.
//
// "option reset <list-key>" wipes a list back to empty, dropping values set
// earlier in the script or via source. Values added after the reset are kept.
//
// Some config fields are phrased negatively (disable_metrics). Those are
// exposed positively — the user sets "metrics false" and it is stored as
// "disable_metrics true".
//
// Examples:
//
//	option data-directory .crush
//	option context-path .cursorrules
//	option reset skill-path
//	option metrics false
//	option debug true
//	option auto-lsp false
//	option request-timeout 300
//	option request-timeout 0
//	option max-background-jobs 200
//	option max-subagent-steps 200
//	option pinentry-integrated false
//	option pinentry-cache-timeout 300
//	option coreutils turtle
//	option default-mode plan
//	option save-plans false
//	option compact-prompt true
//	option auto-summarize-threshold 90
//	option compaction tail-tokens 40000
//	option tracing endpoint https://collector.example
//	option tracing header 'Authorization=Bearer token'
//	option tracing service-name my-agent
//	option tracing capture-content false
//	option experimental client-server true
//	option cache-warming true
//	option cache-warming-interval 240
//
// Boolean shortcuts: for boolean fields, omitting the value sets it to true.
func handleOption(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: option <key> [value]")
	}

	key := args[1]
	o := b.section("options")

	if key == "ui" {
		return optionUI(o, args, stderr)
	}
	if key == "experimental" {
		return optionExperimental(o, args, stderr)
	}
	if key == "compaction" {
		return optionCompaction(o, args, stderr)
	}
	if key == "tracing" {
		return optionTracing(o, args, stderr)
	}

	if key == "prompt" {
		return optionPrompt(o, args, stderr)
	}

	// "option reset <key>" wipes a list back to empty. Because the builder
	// applies operations in execution order, this is just an assignment:
	// values added after the reset are kept, earlier ones are dropped.
	if key == "reset" {
		if len(args) < 3 {
			return usage(stderr, "usage: option reset <list-key>")
		}
		target := args[2]
		spec, ok := optionSpecs[target]
		if !ok {
			return usage(stderr, fmt.Sprintf("option: unknown key %q", target))
		}
		if spec.kind != optList {
			return usage(stderr, fmt.Sprintf("option: reset only applies to list options, %q is not one", target))
		}
		o[spec.jsonKey] = []any{}
		slog.Info("Option list reset in shell config", "key", target)
		return nil
	}

	// Determine the value.
	var val string
	if len(args) >= 3 {
		val = args[2]
	}

	if key == "attribution-trailer-style" {
		if val == "" {
			return usage(stderr, "option: attribution-trailer-style requires a value")
		}
		switch val {
		case "none", "co-authored-by", "assisted-by":
		default:
			return usage(stderr, fmt.Sprintf("option: attribution-trailer-style expects none, co-authored-by, or assisted-by, got %q", val))
		}
		attribution := childMap(o, "attribution")
		if _, ok := attribution["generated_with"]; !ok {
			attribution["generated_with"] = true
		}
		attribution["trailer_style"] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	if key == "attribution-generated-with" {
		bv := true
		if val != "" {
			parsed, err := parseBool(val)
			if err != nil {
				return usage(stderr, fmt.Sprintf("option: attribution-generated-with expects true/false, got %q", val))
			}
			bv = parsed
		}
		childMap(o, "attribution")["generated_with"] = bv
		slog.Info("Option set in shell config", "key", key, "value", bv)
		return nil
	}

	if key == "coreutils" {
		if val == "" {
			return usage(stderr, "option: coreutils requires a value")
		}
		switch shell.CoreutilsMode(val) {
		case shell.CoreutilsTurtle, shell.CoreutilsSystem, shell.CoreutilsAuto, shell.CoreutilsOff:
		default:
			return usage(stderr, fmt.Sprintf("option: coreutils expects turtle, system, auto, or off, got %q", val))
		}
		o["coreutils"] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	if key == "auto-summarize-threshold" {
		n, err := strconv.Atoi(strings.TrimSuffix(val, "%"))
		if err != nil || n < 1 || n > 99 {
			return usage(stderr, fmt.Sprintf("option: auto-summarize-threshold expects a percentage between 1 and 99, got %q", val))
		}
		o["auto_summarize_threshold"] = n
		slog.Info("Option set in shell config", "key", key, "value", n)
		return nil
	}

	if key == "default-mode" {
		switch val {
		case "normal", "yolo", "sysadmin", "plan":
		default:
			return usage(stderr, fmt.Sprintf("option: default-mode expects normal, yolo, sysadmin, or plan, got %q", val))
		}
		o["default_mode"] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}

	spec, ok := optionSpecs[key]
	if !ok {
		return usage(stderr, fmt.Sprintf("option: unknown key %q", key))
	}

	switch spec.kind {
	case optList:
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		o[spec.jsonKey] = appendArr(o, spec.jsonKey, val)
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil

	case optBool:
		// If no value, default to true. Inverted keys store the negation,
		// so a positive key like "metrics" maps onto "disable_metrics".
		bv := true
		if val != "" {
			parsed, err := parseBool(val)
			if err != nil {
				return usage(stderr, fmt.Sprintf("option: %s expects true/false, got %q", key, val))
			}
			bv = parsed
		}
		if spec.inverted {
			bv = !bv
		}
		o[spec.jsonKey] = bv
		slog.Info("Option set in shell config", "key", key, "value", o[spec.jsonKey])
		return nil

	case optInt:
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		n, err := strconv.Atoi(val)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option: %s expects a number, got %q", key, val))
		}
		o[spec.jsonKey] = n
		slog.Info("Option set in shell config", "key", key, "value", n)
		return nil

	default: // optString
		if val == "" {
			return usage(stderr, fmt.Sprintf("option: %s requires a value", key))
		}
		o[spec.jsonKey] = val
		slog.Info("Option set in shell config", "key", key, "value", val)
		return nil
	}
}

// optionKind is the value type of a user-facing option key.
type optionKind int

const (
	optString optionKind = iota
	optBool
	optList
	optInt
)

// optionSpec describes one user-facing option key: the JSON field it writes,
// its value type, and (for booleans) whether the stored value is the inverse
// of what the user typed. Several config fields are phrased negatively
// (disable_metrics) but exposed positively (metrics), so "metrics false"
// stores "disable_metrics true".
type optionSpec struct {
	jsonKey  string
	kind     optionKind
	inverted bool
}

// optionSpecs maps user-facing kebab-case keys to their JSON field and type.
// This is the single source of truth for option key handling; the kind field
// drives parsing so there is no separate bool/list enumeration to drift out
// of sync.
//
// Not exhaustive by design: options with nested structure (option ui ...) or
// conditional logic (option attribution-...) are handled as special cases in
// handleOption above and do not appear here.
var optionSpecs = map[string]optionSpec{
	// Boolean fields (stored as-is).
	"debug":               {jsonKey: "debug", kind: optBool},
	"debug-lsp":           {jsonKey: "debug_lsp", kind: optBool},
	"auto-lsp":            {jsonKey: "auto_lsp", kind: optBool},
	"progress":            {jsonKey: "progress", kind: optBool},
	"pinentry-integrated": {jsonKey: "pinentry_integrated", kind: optBool},
	"save-plans":          {jsonKey: "save_plans", kind: optBool},
	"compact-prompt":      {jsonKey: "compact_prompt", kind: optBool},
	"redact-secrets":      {jsonKey: "redact_secrets", kind: optBool},

	"cache-warming": {jsonKey: "cache_warming", kind: optBool},

	// Boolean fields exposed positively but stored as their negation.
	"metrics":              {jsonKey: "disable_metrics", kind: optBool, inverted: true},
	"auto-summarize":       {jsonKey: "disable_auto_summarize", kind: optBool, inverted: true},
	"provider-auto-update": {jsonKey: "disable_provider_auto_update", kind: optBool, inverted: true},
	"default-providers":    {jsonKey: "disable_default_providers", kind: optBool, inverted: true},
	"subagents":            {jsonKey: "disable_subagents", kind: optBool, inverted: true},

	// String fields.
	"notifications":  {jsonKey: "notifications", kind: optString},
	"data-directory": {jsonKey: "data_directory", kind: optString},
	"initialize-as":  {jsonKey: "initialize_as", kind: optString},

	// Integer fields.
	"request-timeout":        {jsonKey: "request_timeout", kind: optInt},
	"max-background-jobs":    {jsonKey: "max_background_jobs", kind: optInt},
	"max-subagent-steps":     {jsonKey: "max_subagent_steps", kind: optInt},
	"pinentry-cache-timeout": {jsonKey: "pinentry_cache_timeout", kind: optInt},
	"cache-warming-interval": {jsonKey: "cache_warming_interval", kind: optInt},

	// List fields. Keys are singular because each call appends one value.
	"context-path":        {jsonKey: "context_paths", kind: optList},
	"global-context-path": {jsonKey: "global_context_paths", kind: optList},
	"skill-path":          {jsonKey: "skills_paths", kind: optList},
	"global-skill-path":   {jsonKey: "global_skills_paths", kind: optList},
	"disable-skill":       {jsonKey: "disabled_skills", kind: optList},
	"enable-tool":         {jsonKey: "enabled_tools", kind: optList},
}

// uiBoolKeys maps boolean "option ui" keys to their options.tui JSON keys.
var uiBoolKeys = map[string]string{
	"compact":     "compact_mode",
	"key-glyphs":  "key_glyphs",
	"transparent": "transparent",
	"mouse":       "mouse",
	"nerd-fonts":  "nerd_fonts",
	"images":      "images",
}

// optionPrompt implements "option prompt <name> <path>", pointing a built-in
// prompt at a replacement file. Unknown names are rejected later, by config
// validation, which owns the list of built-in prompts.
func optionPrompt(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option prompt <name> <path>")
	}

	name, path := args[2], args[3]
	childMap(options, "prompts")[name] = path

	slog.Info("Prompt override set in shell config", "prompt", name, "path", path)
	return nil
}

// optionUI implements "option ui <key> <value>" for TUI-specific settings
// that live under options.tui rather than as top-level options.
func optionUI(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option ui <compact|diff|transparent|mouse|nerd-fonts|key-glyphs|images|scrollbar|completions-max-depth|completions-max-items|exit-banner|timestamps> <value>")
	}

	key := args[2]
	value := args[3]
	ui := childMap(options, "tui")

	switch key {
	case "diff":
		if value != "unified" && value != "split" {
			return usage(stderr, fmt.Sprintf("option ui diff expects unified or split, got %q", value))
		}
		ui["diff_mode"] = value
	case "scrollbar":
		if value != "default" && value != "always" && value != "never" {
			return usage(stderr, fmt.Sprintf("option ui scrollbar expects default, always, or never, got %q", value))
		}
		ui["scrollbar"] = value
	case "exit-banner":
		if value != "default" && value != "compact" && value != "none" {
			return usage(stderr, fmt.Sprintf("option ui exit-banner expects default, compact, or none, got %q", value))
		}
		ui["exit_banner"] = value
	case "timestamps":
		if value != "12h" && value != "24h" && value != "off" {
			return usage(stderr, fmt.Sprintf("option ui timestamps expects 12h, 24h, or off, got %q", value))
		}
		ui["timestamps"] = value
	case "completions-max-depth", "completions-max-items":
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			return usage(stderr, fmt.Sprintf("option ui %s expects a non-negative integer, got %q", key, value))
		}
		jsonKey := "max_depth"
		if key == "completions-max-items" {
			jsonKey = "max_items"
		}
		childMap(ui, "completions")[jsonKey] = parsed
	default:
		jsonKey, ok := uiBoolKeys[key]
		if !ok {
			return usage(stderr, fmt.Sprintf("option ui: unknown key %q", key))
		}
		parsed, err := parseBool(value)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option ui %s expects true/false, got %q", key, value))
		}
		ui[jsonKey] = parsed
	}

	slog.Info("UI option set in shell config", "key", key, "value", value)
	return nil
}

// optionCompaction implements "option compaction <key> <value>" for the
// settings that live under options.compaction.
func optionCompaction(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option compaction <tail-tokens|prune-tool-results|observe-memory> <value>")
	}

	key := args[2]
	value := args[3]
	compaction := childMap(options, "compaction")

	switch key {
	case "tail-tokens":
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			return usage(stderr, fmt.Sprintf("option compaction tail-tokens expects a non-negative number of tokens, got %q", value))
		}
		compaction["tail_tokens"] = parsed
	case "prune-tool-results", "observe-memory":
		parsed, err := parseBool(value)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option compaction %s expects true/false, got %q", key, value))
		}
		compaction[strings.ReplaceAll(key, "-", "_")] = parsed
	default:
		return usage(stderr, fmt.Sprintf("option compaction: unknown key %q", key))
	}

	slog.Info("Compaction option set in shell config", "key", key, "value", value)
	return nil
}

// optionTracing implements "option tracing <key> <value>" for where runs are
// traced to. A header is one "Name=value" pair per call, and each call adds
// to the headers set so far.
func optionTracing(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option tracing <endpoint|protocol|header|service-name|capture-content> <value>")
	}

	key := args[2]
	value := args[3]
	tracing := childMap(options, "tracing")

	switch key {
	case "endpoint":
		if err := oteltrace.ValidateEndpoint(value); err != nil {
			return usage(stderr, fmt.Sprintf("option tracing endpoint expects an http or https URL, got %q: %v", value, err))
		}
		tracing["endpoint"] = value
	case "protocol":
		if err := oteltrace.ValidateProtocol(value); err != nil {
			return usage(stderr, fmt.Sprintf("option tracing protocol expects http/protobuf or json, got %q", value))
		}
		tracing["protocol"] = value
	case "service-name":
		tracing["service_name"] = value
	case "header":
		name, headerValue, ok := strings.Cut(value, "=")
		if !ok || name == "" {
			return usage(stderr, fmt.Sprintf("option tracing header expects Name=value, got %q", value))
		}
		headers, _ := tracing["headers"].(map[string]any)
		if headers == nil {
			headers = make(map[string]any)
			tracing["headers"] = headers
		}
		headers[name] = headerValue
	case "capture-content":
		parsed, err := parseBool(value)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option tracing capture-content expects true/false, got %q", value))
		}
		tracing["capture_content"] = parsed
	default:
		return usage(stderr, fmt.Sprintf("option tracing: unknown key %q", key))
	}

	slog.Info("Tracing option set in shell config", "key", key)
	return nil
}

// optionExperimental implements "option experimental <key> <value>" for
// unfinished features that live under options.experimental.
func optionExperimental(options map[string]any, args []string, stderr io.Writer) error {
	if len(args) != 4 {
		return usage(stderr, "usage: option experimental <client-server|server-ready-timeout|server-idle-timeout|server-detach-grace> <value>")
	}

	key := args[2]
	value := args[3]
	exp := childMap(options, "experimental")

	switch key {
	case "client-server":
		parsed, err := parseBool(value)
		if err != nil {
			return usage(stderr, fmt.Sprintf("option experimental %s expects true/false, got %q", key, value))
		}
		exp["client_server"] = parsed
	case "server-ready-timeout", "server-idle-timeout", "server-detach-grace":
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			return usage(stderr, fmt.Sprintf("option experimental %s expects a non-negative number of seconds, got %q", key, value))
		}
		exp[strings.ReplaceAll(key, "-", "_")] = parsed
	default:
		return usage(stderr, fmt.Sprintf("option experimental: unknown key %q", key))
	}

	slog.Info("Experimental option set in shell config", "key", key, "value", value)
	return nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "true", "1", "yes":
		return true, nil
	case "false", "0", "no":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q", s)
	}
}
