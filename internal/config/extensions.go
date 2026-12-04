package config

import (
	"cmp"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/charmbracelet/crush/internal/cron"
)

// Besides tools, a plugin can extend the TUI itself. The widget, schedule,
// and palette builtins (internal/shellconfig) declare three kinds of entry,
// which the TUI runs while it is open:
//
//   - a widget draws text in a slot of the screen, animated by frames or
//     refreshed from a command;
//   - a schedule runs a command, sends a prompt, or both, on an interval or
//     a cron schedule;
//   - a palette command adds an entry to the command palette that does the
//     same on demand, after asking for its parameters.
//
// Like a custom tool, each entry records the plugin file that declared its
// command, so the command can find files shipped next to it.

// WidgetSlot names a place in the TUI where widgets are drawn.
type WidgetSlot string

// WidgetSlotAbovePrompt is the strip between the chat and the prompt editor.
const WidgetSlotAbovePrompt WidgetSlot = "above-prompt"

// WidgetSlots lists every slot a widget may name.
var WidgetSlots = []WidgetSlot{WidgetSlotAbovePrompt}

// WidgetAlign is how a widget sits within the width of its slot.
type WidgetAlign string

const (
	WidgetAlignLeft   WidgetAlign = "left"
	WidgetAlignCenter WidgetAlign = "center"
	WidgetAlignRight  WidgetAlign = "right"
)

// WidgetAligns lists every alignment a widget may name.
var WidgetAligns = []WidgetAlign{WidgetAlignLeft, WidgetAlignCenter, WidgetAlignRight}

// Defaults and limits for plugin entries.
const (
	defaultFrameDuration   = time.Second
	defaultWidgetTimeout   = 10 * time.Second
	defaultScheduleTimeout = 60 * time.Second
	defaultPaletteTimeout  = 60 * time.Second

	// MinWidgetEvery keeps a widget's command from running in a tight loop.
	MinWidgetEvery = time.Second
	// MinScheduleEvery keeps a job from flooding the agent with prompts; it
	// is also the resolution of a cron schedule.
	MinScheduleEvery = time.Minute
)

// WidgetConfig declares text a plugin draws in the TUI. The frames show in
// turn, each for its own duration, so one frame is a still widget and several
// make an animation. With a command, its output replaces the frames once it
// arrives, and it runs again every Every.
type WidgetConfig struct {
	Slot     WidgetSlot        `json:"slot,omitempty" jsonschema:"description=Where the widget is drawn,enum=above-prompt,default=above-prompt"`
	Align    WidgetAlign       `json:"align,omitempty" jsonschema:"description=How the widget sits in the width of its slot,enum=left,enum=center,enum=right,default=left"`
	Color    string            `json:"color,omitempty" jsonschema:"description=Text color: a hex code\\, an ANSI index (0-255)\\, or a Charmtone name"`
	Frames   []WidgetFrame     `json:"frames,omitempty" jsonschema:"description=Text shown in turn; a single frame is a still widget"`
	Command  string            `json:"command,omitempty" jsonschema:"description=Shell command whose output becomes the widget's text"`
	Every    string            `json:"every,omitempty" jsonschema:"description=How often the command runs again\\, as a duration like 30s; without it the command runs once"`
	Timeout  int               `json:"timeout,omitempty" jsonschema:"description=Timeout in seconds for one run of the command,default=10"`
	Env      map[string]string `json:"env,omitempty" jsonschema:"description=Extra environment variables for the command"`
	Disabled bool              `json:"disabled,omitempty" jsonschema:"description=Hide the widget"`
	// Source is the script that declared the command, recorded at load.
	Source string `json:"source,omitempty" jsonschema:"-"`
}

// WidgetFrame is one frame of a widget.
type WidgetFrame struct {
	Text     string `json:"text" jsonschema:"required,description=The frame's text; it may span several lines"`
	Duration string `json:"duration,omitempty" jsonschema:"description=How long the frame shows\\, as a duration like 150ms,default=1s"`
	Color    string `json:"color,omitempty" jsonschema:"description=Text color of this frame; defaults to the widget's"`
}

// SlotOrDefault returns the widget's slot, above the prompt unless set.
func (w WidgetConfig) SlotOrDefault() WidgetSlot {
	return cmp.Or(w.Slot, WidgetSlotAbovePrompt)
}

// AlignOrDefault returns the widget's alignment, left unless set.
func (w WidgetConfig) AlignOrDefault() WidgetAlign {
	return cmp.Or(w.Align, WidgetAlignLeft)
}

// Interval returns how often the command runs again; zero means it runs
// once.
func (w WidgetConfig) Interval() time.Duration {
	return parseDurationOr(w.Every, 0)
}

// TimeoutDuration returns the timeout for one run of the command.
func (w WidgetConfig) TimeoutDuration() time.Duration {
	return secondsOr(w.Timeout, defaultWidgetTimeout)
}

// DurationValue returns how long the frame shows.
func (f WidgetFrame) DurationValue() time.Duration {
	return parseDurationOr(f.Duration, defaultFrameDuration)
}

// ScheduleConfig declares a job the TUI runs on its own while Crush is open,
// every Every or whenever Cron matches. A job runs Command, sends Prompt to
// the agent, or both, in which case the prompt is only sent when the command
// succeeds.
type ScheduleConfig struct {
	Every    string            `json:"every,omitempty" jsonschema:"description=Run at this interval\\, as a duration like 30m (at least 1m)"`
	Cron     string            `json:"cron,omitempty" jsonschema:"description=Run when this cron expression matches: minute hour day-of-month month day-of-week"`
	Command  string            `json:"command,omitempty" jsonschema:"description=Shell command to run; with a prompt\\, the prompt is only sent when the command succeeds"`
	Prompt   string            `json:"prompt,omitempty" jsonschema:"description=Prompt sent to the agent\\, expanded like a here-document when the job runs"`
	Timeout  int               `json:"timeout,omitempty" jsonschema:"description=Timeout in seconds for one run,default=60"`
	Env      map[string]string `json:"env,omitempty" jsonschema:"description=Extra environment variables for the command"`
	Disabled bool              `json:"disabled,omitempty" jsonschema:"description=Stop the job from running"`
	// Source is the script that declared the command, recorded at load.
	Source string `json:"source,omitempty" jsonschema:"-"`
	// PromptSource is the script that declared the prompt, recorded at
	// load. It is kept apart from Source so a crushrc that rewords a
	// plugin's prompt does not move where the plugin's command looks for
	// its files.
	PromptSource string `json:"prompt_source,omitempty" jsonschema:"-"`
}

// TimeoutDuration returns the timeout for one run.
func (s ScheduleConfig) TimeoutDuration() time.Duration {
	return secondsOr(s.Timeout, defaultScheduleTimeout)
}

// Next returns when the job is next due after t, or the zero time if it never
// is. A validated schedule always has a cron expression or an interval.
func (s ScheduleConfig) Next(t time.Time) time.Time {
	if s.Cron != "" {
		sched, err := cron.Parse(s.Cron)
		if err != nil {
			return time.Time{}
		}
		return sched.Next(t)
	}
	if every := parseDurationOr(s.Every, 0); every > 0 {
		return t.Add(every)
	}
	return time.Time{}
}

// PaletteCommandConfig declares an entry in the command palette. Choosing it
// asks for its parameters, then runs Command, sends Prompt, or both, the way
// a schedule does.
type PaletteCommandConfig struct {
	Title       string            `json:"title,omitempty" jsonschema:"description=Name shown in the palette; defaults to the command's name"`
	Description string            `json:"description,omitempty" jsonschema:"description=What the command does\\, shown beside its name"`
	Command     string            `json:"command,omitempty" jsonschema:"description=Shell command to run; parameters arrive as shell variables"`
	Prompt      string            `json:"prompt,omitempty" jsonschema:"description=Prompt sent to the agent\\, expanded like a here-document once the command succeeds"`
	Params      map[string]string `json:"params,omitempty" jsonschema:"description=Parameters asked for before the command runs\\, mapped to their descriptions"`
	Required    []string          `json:"required,omitempty" jsonschema:"description=Parameters that must be filled in"`
	Timeout     int               `json:"timeout,omitempty" jsonschema:"description=Timeout in seconds for one run,default=60"`
	Env         map[string]string `json:"env,omitempty" jsonschema:"description=Extra environment variables for the command"`
	Disabled    bool              `json:"disabled,omitempty" jsonschema:"description=Hide the command from the palette"`
	// Source is the script that declared the command, recorded at load.
	Source string `json:"source,omitempty" jsonschema:"-"`
	// PromptSource is the script that declared the prompt, recorded at
	// load, as for a schedule.
	PromptSource string `json:"prompt_source,omitempty" jsonschema:"-"`
}

// TitleOr returns the title shown in the palette, falling back to name.
func (p PaletteCommandConfig) TitleOr(name string) string {
	return cmp.Or(p.Title, name)
}

// TimeoutDuration returns the timeout for one run.
func (p PaletteCommandConfig) TimeoutDuration() time.Duration {
	return secondsOr(p.Timeout, defaultPaletteTimeout)
}

// ParamNames returns the parameters in the order they are asked for: the
// required ones as listed, then the rest by name.
func (p PaletteCommandConfig) ParamNames() []string {
	var names []string
	for _, r := range p.Required {
		if _, ok := p.Params[r]; ok && !slices.Contains(names, r) {
			names = append(names, r)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Params)) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// extensionName is what a widget, schedule, or palette command name may look
// like. It is typed in scripts, as in `crush widget NAME TEXT`, so it stays
// short and free of spaces and shell metacharacters.
var extensionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// ValidateExtensions checks every widget, schedule, and palette command, so a
// broken plugin fails the load naming the entry rather than misbehaving once
// the TUI is up. An entry that only carries overrides, such as a crushrc
// turning off a widget whose plugin is gone, is dropped with a warning, as
// custom tools are.
func (c *Config) ValidateExtensions() error {
	for name, w := range c.Widgets {
		if len(w.Frames) == 0 && w.Command == "" {
			slog.Warn("Ignoring settings for a widget nothing declares", "widget", name)
			delete(c.Widgets, name)
			continue
		}
		if err := validateWidget(name, w); err != nil {
			return err
		}
	}
	for name, s := range c.Schedules {
		if s.Command == "" && s.Prompt == "" {
			slog.Warn("Ignoring settings for a schedule nothing declares", "schedule", name)
			delete(c.Schedules, name)
			continue
		}
		if err := validateSchedule(name, s); err != nil {
			return err
		}
	}
	for name, p := range c.PaletteCommands {
		if p.Command == "" && p.Prompt == "" {
			slog.Warn("Ignoring settings for a palette command nothing declares", "command", name)
			delete(c.PaletteCommands, name)
			continue
		}
		if err := validatePaletteCommand(name, p); err != nil {
			return err
		}
	}
	return nil
}

func validateWidget(name string, w WidgetConfig) error {
	switch {
	case !extensionName.MatchString(name):
		return fmt.Errorf("widget %q: name must match %s", name, extensionName)
	case w.Slot != "" && !slices.Contains(WidgetSlots, w.Slot):
		return fmt.Errorf("widget %q: unknown slot %q (expected one of %v)", name, w.Slot, WidgetSlots)
	case w.Align != "" && !slices.Contains(WidgetAligns, w.Align):
		return fmt.Errorf("widget %q: unknown alignment %q (expected one of %v)", name, w.Align, WidgetAligns)
	case w.Every != "" && w.Command == "":
		return fmt.Errorf("widget %q: every needs a command to run", name)
	case w.Timeout < 0:
		return fmt.Errorf("widget %q: timeout must not be negative", name)
	}
	if err := validateDuration(w.Every, MinWidgetEvery); err != nil {
		return fmt.Errorf("widget %q: every: %w", name, err)
	}
	for i, f := range w.Frames {
		if err := validateDuration(f.Duration, time.Millisecond); err != nil {
			return fmt.Errorf("widget %q frame %d: duration: %w", name, i+1, err)
		}
	}
	return nil
}

func validateSchedule(name string, s ScheduleConfig) error {
	switch {
	case !extensionName.MatchString(name):
		return fmt.Errorf("schedule %q: name must match %s", name, extensionName)
	case s.Every == "" && s.Cron == "":
		return fmt.Errorf("schedule %q: every or cron is required", name)
	case s.Every != "" && s.Cron != "":
		return fmt.Errorf("schedule %q: use either every or cron, not both (set the other to an empty string to override a plugin's)", name)
	case s.Timeout < 0:
		return fmt.Errorf("schedule %q: timeout must not be negative", name)
	}
	if err := validateDuration(s.Every, MinScheduleEvery); err != nil {
		return fmt.Errorf("schedule %q: every: %w", name, err)
	}
	if s.Cron != "" {
		sched, err := cron.Parse(s.Cron)
		if err != nil {
			return fmt.Errorf("schedule %q: cron: %w", name, err)
		}
		if sched.Next(time.Now()).IsZero() {
			return fmt.Errorf("schedule %q: cron: %q never matches", name, s.Cron)
		}
	}
	return nil
}

func validatePaletteCommand(name string, p PaletteCommandConfig) error {
	switch {
	case !extensionName.MatchString(name):
		return fmt.Errorf("palette command %q: name must match %s", name, extensionName)
	case p.Timeout < 0:
		return fmt.Errorf("palette command %q: timeout must not be negative", name)
	}
	if err := validateToolParams(p.Params, p.Required, nil); err != nil {
		return fmt.Errorf("palette command %q: %w", name, err)
	}
	return nil
}

// validateDuration checks an optional duration such as "150ms" or "30m":
// empty is fine, anything else must parse and be at least minimum.
func validateDuration(s string, minimum time.Duration) error {
	if s == "" {
		return nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("%q is not a duration like 30s or 5m", s)
	}
	if d < minimum {
		return fmt.Errorf("%s is shorter than the minimum of %s", s, minimum)
	}
	return nil
}

// parseDurationOr parses a validated duration, or returns def when it is
// empty or does not parse.
func parseDurationOr(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// secondsOr converts a timeout in seconds, or returns def when it is unset.
func secondsOr(seconds int, def time.Duration) time.Duration {
	if seconds <= 0 {
		return def
	}
	return time.Duration(seconds) * time.Second
}
