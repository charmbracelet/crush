package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/charmbracelet/crush/internal/cron"
)

// handleSchedule implements the `schedule` builtin.
//
// Usage:
//
//	schedule add <name> [--every DURATION] [--cron EXPR] [--command CMD]
//	    [--prompt TEXT] [--timeout N] [--env KEY VALUE ...]
//	    [--disabled true|false]
//	schedule remove <name>   (alias: rm)
//
// "add" defines or updates a job the TUI runs while Crush is open, every
// --every or whenever --cron matches; repeated calls with the same <name>
// update the same entry. The job runs CMD, sends TEXT to the agent, or both,
// in which case TEXT is only sent when CMD succeeds. TEXT is expanded like a
// here-document when the job runs, so single-quote it to keep its $(...) for
// then. "remove" deletes a job.
func handleSchedule(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: schedule add <name> --every DURATION|--cron EXPR --command CMD|--prompt TEXT [flags] | schedule remove <name>")
	}

	switch args[1] {
	case "add":
		return scheduleAdd(b, args, stderr)
	case "remove", "rm":
		return scheduleRemove(b, args, stderr)
	default:
		return usage(stderr, fmt.Sprintf("schedule: unknown subcommand %q (expected add or remove)", args[1]))
	}
}

// scheduleAddFlags is the declarative flag surface for `schedule add`.
var scheduleAddFlags = []flagSpec{
	{name: "--every", jsonKey: "every", kind: flagDuration, op: opSet},
	{name: "--cron", jsonKey: "cron", kind: flagString, op: opSet, validate: validCron},
	{name: "--command", jsonKey: "command", kind: flagString, op: opSet},
	{name: "--prompt", jsonKey: "prompt", kind: flagString, op: opSet},
	{name: "--timeout", jsonKey: "timeout", kind: flagInt, op: opSet},
	{name: "--env", child: "env", kind: flagKeyValue, op: opSetChild},
	{name: "--disabled", jsonKey: "disabled", kind: flagBool, op: opSet},
}

// validCron rejects a cron expression that does not parse, so the error names
// the line that wrote it. An empty one is fine: it clears the cron schedule
// an earlier config file set.
func validCron(v any) error {
	expr, _ := v.(string)
	if expr == "" {
		return nil
	}
	if _, err := cron.Parse(expr); err != nil {
		return fmt.Errorf("--cron %q: %w", expr, err)
	}
	return nil
}

func scheduleAdd(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: schedule add <name> [--every DURATION] [--cron EXPR] [--command CMD] [--prompt TEXT] [--timeout N] [--env KEY VALUE ...] [--disabled true|false]")
	}
	name := args[2]
	slog.Info("Schedule defined in shell config", "schedule", name)
	s := childMap(b.section("schedules"), name)
	before := sourced(s)

	if err := applyFlags(scheduleAddFlags, args, 3, s, "schedule add", stderr); err != nil {
		return err
	}
	// When and what a job runs are required once every config is merged,
	// not here, so a crushrc can retime a plugin's job without repeating
	// what it runs.
	if sourced(s) != before {
		s["source"] = b.source
	}

	slog.Debug("Schedule recorded", "schedule", name)
	return nil
}

func scheduleRemove(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 3 {
		return usage(stderr, "usage: schedule remove <name>")
	}
	name := args[2]
	delete(b.section("schedules"), name)
	slog.Info("Schedule removed in shell config", "schedule", name)
	return nil
}
