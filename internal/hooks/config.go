package hooks

import "time"

// Values of [HookConfig.OnError].
const (
	// OnErrorAllow is the default: a failing hook is "no opinion".
	OnErrorAllow = "allow"
	// OnErrorDeny makes a failing PreToolUse hook deny the tool call.
	OnErrorDeny = "deny"
)

// HookConfig defines a user-configured shell command that fires on a hook
// event (e.g. PreToolUse). This is a pure-data struct: matcher compilation
// is owned by Runner so a JSON round-trip, merge, or reload can't silently
// drop compiled state.
type HookConfig struct {
	// Friendly display name shown in the TUI. Falls back to Command when empty.
	Name string `json:"name,omitempty" jsonschema:"description=Friendly display name shown in the TUI for this hook"`
	// Regex pattern tested against the tool name. Empty means match all.
	Matcher string `json:"matcher,omitempty" jsonschema:"description=Regex pattern tested against the tool name. Empty means match all tools."`
	// Shell command to execute.
	Command string `json:"command" jsonschema:"required,description=Shell command to execute when the hook fires"`
	// Timeout in seconds. Default 30.
	Timeout int `json:"timeout,omitempty" jsonschema:"description=Timeout in seconds for the hook command,default=30"`
	// What a failing PreToolUse hook means. Empty or "allow" is no opinion.
	OnError string `json:"on_error,omitempty" jsonschema:"description=What a PreToolUse hook failure (timeout / non-blocking error / command that cannot run) does. allow (default) treats it as no opinion; deny blocks the tool call,enum=allow,enum=deny"`
	// IncludeTranscript, when true, adds a reasoning-blind excerpt of the
	// recent session conversation (user messages and tool calls only;
	// assistant prose and tool outputs are stripped) to the hook payload
	// and to CRUSH_TRANSCRIPT. Opt-in: hooks that do not set it are
	// unaffected.
	IncludeTranscript bool `json:"include_transcript,omitempty" jsonschema:"description=When true, include a reasoning-blind excerpt of the recent conversation transcript in the hook payload"`
}

// DisplayName returns the hook name for display purposes. It returns Name
// when set, otherwise falls back to Command.
func (h *HookConfig) DisplayName() string {
	if h.Name != "" {
		return h.Name
	}
	return h.Command
}

// TimeoutDuration returns the hook timeout as a time.Duration, defaulting
// to 30s.
func (h *HookConfig) TimeoutDuration() time.Duration {
	if h.Timeout <= 0 {
		return 30 * time.Second
	}
	return time.Duration(h.Timeout) * time.Second
}
