// Package pluginhost runs plugin code while the TUI is open: a widget's
// command, a scheduled job, or a palette command. While a job's command runs,
// the `crush` builtin lets it call back into Crush — send a prompt to the
// agent, show a notification, set a widget's text. Those calls are collected
// as Actions and returned with the job's Result for the TUI to apply, so a
// job never touches UI state itself.
//
// To give plugins a new way to call back, add an Action type, a verb in the
// crush builtin that records it, and a case where the TUI applies actions.
package pluginhost

import (
	"time"

	"github.com/charmbracelet/crush/internal/shell"
)

// Trigger says what started a job.
type Trigger string

const (
	TriggerWidget   Trigger = "widget"
	TriggerSchedule Trigger = "schedule"
	TriggerPalette  Trigger = "palette"
)

// Job is one run of plugin code.
type Job struct {
	Trigger Trigger
	// Name is the widget, schedule, or palette command the job belongs to.
	Name string
	// Command is shell source, run in Dir. It may be empty when the job
	// only sends Prompt.
	Command string
	// Prompt, when set, is expanded like the body of an unquoted
	// here-document (so $params, $VARS, and $(commands) expand) once Command
	// has succeeded, and sent to the agent unless it expands to nothing.
	Prompt string
	// Params become shell variables of the same name for both Command and
	// Prompt. Values are quoted, so they never run as code.
	Params map[string]string
	// Env is extra environment on top of Crush's own and the CRUSH_*
	// variables every job gets.
	Env map[string]string
	// Source is the plugin file that declared Command, if any. Commands see
	// it as CRUSH_PLUGIN_FILE, so they can find files shipped beside it.
	Source string
	// PromptSource is the plugin file that declared Prompt, if any, which
	// the prompt sees as CRUSH_PLUGIN_FILE instead. Empty means Source.
	PromptSource string
	// Dir is the project directory, where commands run.
	Dir string
	// SessionID is the session the TUI is showing, empty on the landing
	// screen.
	SessionID string
	// Timeout bounds the whole job.
	Timeout time.Duration
	// Coreutils selects how core utilities run, as for the bash tool.
	Coreutils shell.CoreutilsMode
}

// Result is how a job ended.
type Result struct {
	// Actions are the calls the job made through the crush builtin, in
	// order, followed by its expanded Prompt, if any. Calls made before a
	// failure are kept.
	Actions []Action
	// Output is the command's standard output, trailing newlines trimmed.
	Output string
	// Err describes a failed or timed-out command, including the first
	// line of its standard error when it wrote one.
	Err error
}

// Action is a call a job made back into Crush.
type Action interface{ action() }

// Prompt sends text to the agent, in the session the TUI is showing (or a
// new one), as if the user had typed it.
type Prompt struct{ Text string }

// Level is how a notification is styled.
type Level string

const (
	LevelInfo    Level = "info"
	LevelSuccess Level = "success"
	LevelWarn    Level = "warn"
	LevelError   Level = "error"
)

// Notify shows text in the status bar.
type Notify struct {
	Level Level
	Text  string
}

// SetWidget replaces a widget's text until the next SetWidget for it. With
// Clear set it hands the widget back to its own frames and command output.
type SetWidget struct {
	Name  string
	Text  string
	Clear bool
}

func (Prompt) action()    {}
func (Notify) action()    {}
func (SetWidget) action() {}
