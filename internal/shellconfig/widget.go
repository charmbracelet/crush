package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/charmbracelet/crush/internal/shell"
)

// handleWidget implements the `widget` builtin.
//
// Usage:
//
//	widget add <name> [--slot above-prompt] [--align left|center|right]
//	    [--color COLOR] [--command CMD] [--every DURATION] [--timeout N]
//	    [--env KEY VALUE ...] [--disabled true|false]
//	widget frame <name> [--duration DURATION] [--color COLOR] [--text TEXT]
//	widget remove <name>   (alias: rm)
//
// "add" defines or updates a widget, text the TUI draws in a slot of the
// screen; repeated calls with the same <name> update the same entry. "frame"
// appends a frame to the widget, shown for --duration before the next one, so
// one frame is a still widget and several are an animation. The frame's text
// is --text or, without it, stdin, which is how a quoted here-document passes
// ASCII art; the newline that ends stdin is dropped. A --command's output
// replaces the frames once it arrives and is refreshed every --every.
// "remove" deletes a widget.
func handleWidget(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: widget add <name> [flags] | widget frame <name> [--duration DURATION] [--color COLOR] [--text TEXT] | widget remove <name>")
	}

	switch args[1] {
	case "add":
		return widgetAdd(b, args, stderr)
	case "frame":
		return widgetFrame(ctx, b, args, stdin, stderr)
	case "remove", "rm":
		return widgetRemove(b, args, stderr)
	default:
		return usage(stderr, fmt.Sprintf("widget: unknown subcommand %q (expected add, frame, or remove)", args[1]))
	}
}

// widgetAddFlags is the declarative flag surface for `widget add`. The slots
// and alignments repeat config.WidgetSlots and config.WidgetAligns, which
// this package cannot import.
var widgetAddFlags = []flagSpec{
	{name: "--slot", jsonKey: "slot", kind: flagString, op: opSet, validate: oneOf("--slot", "above-prompt")},
	{name: "--align", jsonKey: "align", kind: flagString, op: opSet, validate: oneOf("--align", "left", "center", "right")},
	{name: "--color", jsonKey: "color", kind: flagString, op: opSet},
	{name: "--command", jsonKey: "command", kind: flagString, op: opSet},
	{name: "--every", jsonKey: "every", kind: flagDuration, op: opSet},
	{name: "--timeout", jsonKey: "timeout", kind: flagInt, op: opSet},
	{name: "--env", child: "env", kind: flagKeyValue, op: opSetChild},
	{name: "--disabled", jsonKey: "disabled", kind: flagBool, op: opSet},
}

// widgetFrameFlags is the declarative flag surface for `widget frame`.
var widgetFrameFlags = []flagSpec{
	{name: "--duration", jsonKey: "duration", kind: flagDuration, op: opSet},
	{name: "--color", jsonKey: "color", kind: flagString, op: opSet},
	{name: "--text", jsonKey: "text", kind: flagString, op: opSet},
}

func widgetAdd(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: widget add <name> [--slot above-prompt] [--align left|center|right] [--color COLOR] [--command CMD] [--every DURATION] [--timeout N] [--env KEY VALUE ...] [--disabled true|false]")
	}
	name := args[2]
	slog.Info("Widget defined in shell config", "widget", name)
	w := childMap(b.section("widgets"), name)
	before := sourced(w)

	if err := applyFlags(widgetAddFlags, args, 3, w, "widget add", stderr); err != nil {
		return err
	}
	// Frames or a command are required once every config is merged, not
	// here, so a crushrc can restyle a plugin's widget without repeating it.
	if sourced(w) != before {
		w["source"] = b.source
	}

	slog.Debug("Widget recorded", "widget", name)
	return nil
}

func widgetFrame(ctx context.Context, b *ConfigBuilder, args []string, stdin io.Reader, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: widget frame <name> [--duration DURATION] [--color COLOR] [--text TEXT] (the text comes from stdin without --text)")
	}
	name := args[2]
	frame := map[string]any{}

	if err := applyFlags(widgetFrameFlags, args, 3, frame, "widget frame", stderr); err != nil {
		return err
	}
	if _, ok := frame["text"]; !ok {
		text, ok, err := readFrameText(ctx, stdin)
		if err != nil {
			return err
		}
		if !ok {
			return usage(stderr, "widget frame: give the frame's text with --text or on stdin")
		}
		frame["text"] = text
	}

	w := childMap(b.section("widgets"), name)
	frames, _ := w["frames"].([]any)
	w["frames"] = append(frames, frame)

	slog.Debug("Widget frame recorded", "widget", name, "frame", len(frames)+1)
	return nil
}

// readFrameText reads a frame's text from stdin. The newline ending the last
// line, which a here-document always adds, is not part of the frame; every
// other byte, leading spaces included, is. ok is false when stdin is empty.
func readFrameText(ctx context.Context, stdin io.Reader) (text string, ok bool, err error) {
	if stdin == nil {
		return "", false, nil
	}
	data, err := io.ReadAll(shell.ContextReader(ctx, stdin))
	if err != nil || len(data) == 0 {
		return "", false, err
	}
	text = string(data)
	if line, cut := strings.CutSuffix(text, "\n"); cut {
		text = strings.TrimSuffix(line, "\r")
	}
	return text, true, nil
}

func widgetRemove(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: widget remove <name>")
	}
	name := args[2]
	delete(b.section("widgets"), name)
	slog.Info("Widget removed in shell config", "widget", name)
	return nil
}
