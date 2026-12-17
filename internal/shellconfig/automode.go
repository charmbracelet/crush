package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
)

// handleAutoMode implements the `auto_mode` builtin, which configures the
// classifier behind the auto permission mode.
//
// Usage:
//
//	auto_mode on|off
//	auto_mode model <provider>/<id>
//	auto_mode max-tokens N
//	auto_mode timeout N
//	auto_mode fail-open [true|false]
//	auto_mode environment "<prose about trusted repos, domains, buckets>"
//	auto_mode prompt stage1|stage2 <file>
//	auto_mode transcript-max-chars N
//	auto_mode max-consecutive-denials N
//	auto_mode max-total-denials N
//
// There is no enable flag in config: the permission mode is the switch, so
// `auto_mode on` sets the start mode to auto and `auto_mode off` clears it
// back to asking. Everything else tunes how the classifier decides, and
// none of it matters until a session actually runs in auto mode. Without a
// classifier model auto mode runs rules-only, escalating anything ambiguous.
func handleAutoMode(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: auto_mode on|off | auto_mode model <provider>/<id> | auto_mode <setting> <value>")
	}

	switch args[1] {
	case "on":
		b.section("options")["default_mode"] = "auto"
		slog.Info("Auto mode enabled in shell config")
		return nil
	case "off":
		// Clearing rather than writing "normal" keeps whatever the script
		// meant by an unset start mode unset.
		delete(b.section("options"), "default_mode")
		slog.Info("Auto mode disabled in shell config")
		return nil
	case "model":
		return autoModeModel(b, args, stderr)
	case "environment":
		return autoModeEnvironment(b, args, stderr)
	case "prompt":
		return autoModePrompt(b, args, stderr)
	case "fail-open":
		// Boolean shortcut, as with option: omitting the value means true.
		enabled := true
		if len(args) > 2 {
			parsed, err := parseBool(args[2])
			if err != nil {
				return usage(stderr, fmt.Sprintf("auto_mode fail-open: expected a boolean, got %q", args[2]))
			}
			enabled = parsed
		}
		b.section("auto_mode")["fail_open"] = enabled
		slog.Info("Auto mode fail-open set in shell config", "fail_open", enabled)
		return nil
	case "max-tokens", "timeout", "transcript-max-chars", "max-consecutive-denials", "max-total-denials":
		field := map[string]string{
			"max-tokens":              "max_tokens",
			"timeout":                 "timeout_seconds",
			"transcript-max-chars":    "transcript_max_chars",
			"max-consecutive-denials": "max_consecutive_denials",
			"max-total-denials":       "max_total_denials",
		}[args[1]]
		return autoModeInt(b, args, stderr, field)
	default:
		return usage(stderr, fmt.Sprintf("auto_mode: unknown subcommand %q", args[1]))
	}
}

// autoModeModel records the classifier model as a provider/model pair, the
// same shape the model picker uses.
func autoModeModel(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: auto_mode model <provider>/<id>")
	}
	provider, model, found := strings.Cut(args[2], "/")
	if !found || provider == "" || model == "" {
		return usage(stderr, fmt.Sprintf("auto_mode model: expected <provider>/<id>, got %q", args[2]))
	}
	b.section("auto_mode")["classifier"] = map[string]any{
		"provider": provider,
		"model":    model,
	}
	slog.Info("Auto mode classifier set in shell config", "provider", provider, "model", model)
	return nil
}

// autoModeEnvironment appends one line of prose describing the trusted
// environment. Repeated calls accumulate, since each line usually describes a
// different system.
func autoModeEnvironment(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, `usage: auto_mode environment "<prose>"`)
	}
	section := b.section("auto_mode")
	environment, _ := section["environment"].([]any)
	section["environment"] = append(environment, args[2])
	slog.Info("Auto mode environment note added in shell config")
	return nil
}

// autoModePrompt points at a replacement classifier prompt template.
func autoModePrompt(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 4 {
		return usage(stderr, "usage: auto_mode prompt stage1|stage2 <file>")
	}
	field := switchStage(args[2])
	if field == "" {
		return usage(stderr, fmt.Sprintf("auto_mode prompt: expected stage1 or stage2, got %q", args[2]))
	}
	b.section("auto_mode")[field] = args[3]
	slog.Info("Auto mode prompt override set in shell config", "stage", args[2], "file", args[3])
	return nil
}

func switchStage(stage string) string {
	switch stage {
	case "stage1":
		return "prompt_stage1_file"
	case "stage2":
		return "prompt_stage2_file"
	default:
		return ""
	}
}

// autoModeInt stores a positive count. Zero is refused rather than silently
// falling back to a built-in default, which would look like the setting was
// ignored.
func autoModeInt(b *ConfigBuilder, args []string, stderr io.Writer, field string) error {
	if len(args) < 3 {
		return usage(stderr, fmt.Sprintf("usage: auto_mode %s <number>", args[1]))
	}
	n, err := strconv.Atoi(args[2])
	if err != nil || n <= 0 {
		return usage(stderr, fmt.Sprintf("auto_mode %s: expected a positive number, got %q", args[1], args[2]))
	}
	b.section("auto_mode")[field] = n
	slog.Info("Auto mode setting set in shell config", "key", args[1], "value", n)
	return nil
}
