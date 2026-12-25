package hooks

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/shell"
)

// abandonGrace is how long runOne waits after ctx cancellation for the
// shell goroutine to yield before returning control to the caller and
// letting the goroutine finish on its own. Mirrors the historical
// cmd.WaitDelay = time.Second behavior of the previous os/exec path.
const abandonGrace = time.Second

// runShell is the shell executor used by runOne. It is a package-level
// variable so tests can substitute a blocking or non-yielding
// implementation to exercise the abandon-on-timeout path without
// depending on the scheduling behavior of the real interpreter.
var runShell = shell.Run

// Source returns the current hook configuration keyed by event name.
// The runner calls it on every event, so a source backed by the config
// store picks up reloads with no extra wiring.
type Source func() map[string][]HookConfig

// Static returns a Source that always yields the same hooks.
func Static(hooks map[string][]HookConfig) Source {
	return func() map[string][]HookConfig { return hooks }
}

// Runner executes hook commands and aggregates their results. One
// Runner serves every event for the application. A nil Runner is valid
// and runs nothing, so callers never have to guard against it.
type Runner struct {
	source     Source
	cwd        string
	projectDir string

	// coreutils returns the mode hook commands run with, so a workspace's
	// configuration (and its reloads) apply without extra wiring. nil
	// falls back to the shell default.
	coreutils func() shell.CoreutilsMode

	// transcript returns the reasoning-blind conversation excerpt that
	// hooks opt into with include_transcript. nil leaves the field empty.
	transcript TranscriptProvider

	// shellEnv overrides the environment of every hook command.
	shellEnv []string

	baseEnv    func() []string // environment hook commands start from; see [WithBaseEnv]
	matchersMu sync.Mutex
	matchers   map[string]*regexp.Regexp // nil value: pattern did not compile
}

// RunnerOption configures a Runner created by [NewRunner].
type RunnerOption func(*Runner)

// WithCoreutils returns a RunnerOption that resolves the coreutils mode
// through src on every hook run.
func WithCoreutils(src func() shell.CoreutilsMode) RunnerOption {
	return func(r *Runner) {
		r.coreutils = src
	}
}

// TranscriptProvider returns a reasoning-blind excerpt of the recent
// session conversation (user messages and tool calls only; assistant
// prose, tool outputs and reasoning are stripped) for the given session.
type TranscriptProvider func(ctx context.Context, sessionID string) string

// WithTranscriptProvider returns a RunnerOption that supplies the
// conversation excerpt for hooks configured with include_transcript.
func WithTranscriptProvider(p TranscriptProvider) RunnerOption {
	return func(r *Runner) {
		r.transcript = p
	}
}

// WithShellEnv returns a RunnerOption that runs every hook command with
// env on top of its environment (see [shell.WithEnv]).
func WithShellEnv(env ...string) RunnerOption {
	return func(r *Runner) {
		r.shellEnv = env
	}
}

// WithBaseEnv returns a RunnerOption that reads the environment hook
// commands start from through src on every hook run, instead of
// os.Environ. [WithShellEnv] still applies on top.
func WithBaseEnv(src func() []string) RunnerOption {
	return func(r *Runner) {
		r.baseEnv = src
	}
}

// NewRunner creates a Runner that reads hook configs from source.
// Matchers are compiled lazily and cached by pattern; one that fails to
// compile is skipped with a warning rather than treated as
// match-everything. ValidateHooks is expected to have caught syntax
// errors earlier, so this is defense in depth.
func NewRunner(source Source, cwd, projectDir string, opts ...RunnerOption) *Runner {
	r := &Runner{
		source:     source,
		cwd:        cwd,
		projectDir: projectDir,
		baseEnv:    os.Environ,
		matchers:   make(map[string]*regexp.Regexp),
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Run executes every configured hook for the event in parallel and
// returns their aggregated result. Hooks with a matcher only run when
// it matches the event's tool name. Execution failures are logged and
// treated as "no opinion", except for PreToolUse hooks configured with
// on_error "deny": a failure there denies the call. The result is always
// usable.
func (r *Runner) Run(ctx context.Context, ev Event) AggregateResult {
	if r == nil {
		return AggregateResult{}
	}
	hooks := r.matchingHooks(ev)
	if len(hooks) == 0 {
		return AggregateResult{}
	}

	baseEnv := r.baseEnv()
	envVars := BuildEnv(baseEnv, ev, r.cwd, r.projectDir)
	payload := BuildPayload(ev, r.cwd)
	ctx = shell.WithEnv(ctx, r.shellEnv...)

	// The conversation excerpt is per-hook: one hook asking for it must not
	// hand it to the others, and the ones that did not ask pay nothing.
	var envWithTranscript []string
	var payloadWithTranscript []byte
	if ev.Transcript == "" && r.transcript != nil &&
		slices.ContainsFunc(hooks, func(h HookConfig) bool { return h.IncludeTranscript }) {
		withTranscript := ev
		withTranscript.Transcript = r.transcript(ctx, ev.SessionID)
		envWithTranscript = BuildEnv(baseEnv, withTranscript, r.cwd, r.projectDir)
		payloadWithTranscript = BuildPayload(withTranscript, r.cwd)
	}

	results := make([]HookResult, len(hooks))
	var wg sync.WaitGroup
	for i, h := range hooks {
		wg.Go(func() {
			hookEnv, hookPayload := envVars, payload
			if h.IncludeTranscript && envWithTranscript != nil {
				hookEnv, hookPayload = envWithTranscript, payloadWithTranscript
			}
			results[i] = r.runOne(ctx, h, hookEnv, hookPayload, ev.Name == EventPreToolUse && h.OnError == OnErrorDeny)
		})
	}
	wg.Wait()

	var toolInput string
	if ev.Tool != nil {
		toolInput = ev.Tool.Input
	}
	agg := aggregate(results, toolInput)
	agg.Hooks = make([]HookInfo, len(hooks))
	for i, h := range hooks {
		agg.Hooks[i] = HookInfo{
			Name:          h.DisplayName(),
			Event:         ev.Name,
			Matcher:       h.Matcher,
			Decision:      results[i].Decision.String(),
			Halt:          results[i].Halt,
			Reason:        results[i].Reason,
			InputRewrite:  results[i].UpdatedInput != "",
			OutputRewrite: results[i].UpdatedOutput != "",
		}
	}
	slog.Info(
		"Hook completed",
		"event", ev.Name,
		"tool", ev.toolName(),
		"hooks", agg.HookCount,
		"decision", agg.Decision.String(),
	)
	return agg
}

// Watches reports whether any hook gets to see the calls of a tool.
func (r *Runner) Watches(tool string) bool {
	if r == nil {
		return false
	}
	for _, event := range []string{EventPreToolUse, EventPostToolUse, EventPostToolUseFailure} {
		if len(r.matchingHooks(Event{Name: event, Tool: &ToolCall{Name: tool}})) > 0 {
			return true
		}
	}
	return false
}

// matchingHooks returns the hooks configured for the event, deduplicated
// by command, keeping only those whose matcher accepts the tool name. A
// matcher on an event without a tool name is ignored.
func (r *Runner) matchingHooks(ev Event) []HookConfig {
	seen := make(map[string]bool)
	var matched []HookConfig
	for _, h := range r.source()[ev.Name] {
		if seen[h.Command] {
			continue
		}
		if h.Matcher != "" && ev.Tool != nil {
			re := r.matcher(h)
			if re == nil || !matchesTool(re, ev.Tool.Name) {
				continue
			}
		}
		seen[h.Command] = true
		matched = append(matched, h)
	}
	return matched
}

// matchesTool matches the tool name or, for MCP tools, its pre-rename name.
func matchesTool(re *regexp.Regexp, name string) bool {
	if re.MatchString(name) {
		return true
	}
	legacy, ok := mcpname.LegacyOf(name)
	return ok && re.MatchString(legacy)
}

// matcher returns the compiled regex for the hook's matcher, or nil when
// it does not compile.
func (r *Runner) matcher(h HookConfig) *regexp.Regexp {
	r.matchersMu.Lock()
	defer r.matchersMu.Unlock()
	if re, ok := r.matchers[h.Matcher]; ok {
		return re
	}
	re, err := regexp.Compile(h.Matcher)
	if err != nil {
		slog.Warn(
			"Hook matcher failed to compile; skipping hook",
			"matcher", h.Matcher,
			"command", h.Command,
			"error", err,
		)
		re = nil
	}
	r.matchers[h.Matcher] = re
	return re
}

// runOne executes a single hook command and returns its result.
//
// Execution goes through Crush's embedded POSIX shell (shell.Run) so the
// same interpreter, builtins, and coreutils are visible to hooks as to
// the bash tool. BlockFuncs are intentionally omitted: hooks are
// user-authored config that carry the same trust as a shell alias.
//
// A hook that cannot render a verdict (a timeout, a non-blocking error, a
// command that cannot run) is "no opinion", or a denial when failClosed is
// set, so an opted-in guard never waves a tool call through.
//
// A hook that fails to yield after its deadline has passed is abandoned
// after abandonGrace so the caller never blocks longer than
// timeout + abandonGrace. Ownership of the stdout and stderr buffers is
// strictly single-goroutine:
//   - before receiving from `done`, only the goroutine writes to them;
//   - after `done` delivers a value, the goroutine is finished and the
//     outer frame reads them;
//   - on the abandon path, the goroutine may still be writing and the
//     outer frame must not touch them again.
func (r *Runner) runOne(parentCtx context.Context, hook HookConfig, envVars []string, payload []byte, failClosed bool) HookResult {
	failed := func(reason string) HookResult {
		if !failClosed {
			return HookResult{Decision: DecisionNone}
		}
		return HookResult{Decision: DecisionDeny, Reason: "hook failed: " + reason}
	}
	timeout := hook.TimeoutDuration()
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	coreutils := shell.CoreutilsTurtle
	if r.coreutils != nil {
		coreutils = r.coreutils()
	}

	var stdout, stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- runShell(ctx, shell.RunOptions{
			Command:   hook.Command,
			Cwd:       r.cwd,
			Env:       envVars,
			Stdin:     bytes.NewReader(payload),
			Stdout:    &stdout,
			Stderr:    &stderr,
			Coreutils: coreutils,
		})
	}()

	var err error
	select {
	case err = <-done:
		// Normal path: goroutine has finished, buffers are safe to read.
	case <-ctx.Done():
		select {
		case err = <-done:
			// Interpreter yielded within the grace period; safe to read.
		case <-time.After(abandonGrace):
			slog.Warn(
				"Hook did not yield after cancel; abandoning goroutine",
				"command", hook.Command,
				"timeout", timeout,
			)
			// The goroutine may still be writing to stdout/stderr; do
			// not read either buffer below this point.
			if parentCtx.Err() != nil {
				return failed("cancelled")
			}
			return failed("timed out after " + timeout.String())
		}
	}

	if shell.IsInterrupt(err) {
		// Distinguish timeout from parent cancellation.
		if parentCtx.Err() != nil {
			slog.Debug("Hook cancelled by parent context", "command", hook.Command)
			return failed("cancelled")
		}
		slog.Warn("Hook timed out", "command", hook.Command, "timeout", timeout)
		return failed("timed out after " + timeout.String())
	}

	result, hasJSON := parseStdout(stdout.String())
	if err == nil {
		slog.Debug("Hook executed", "command", hook.Command, "decision", result.Decision.String())
		return result
	}

	// Exit 2 blocks the action and 49 halts the turn; stderr is the
	// reason, falling back to any reason the JSON carried. Any other
	// non-zero exit is a non-blocking error, except that, as in Claude
	// Code, a valid JSON object on stdout still counts and the exit code
	// is ignored.
	exitCode := shell.ExitCode(err)
	reason := strings.TrimSpace(stderr.String())
	if reason == "" {
		reason = result.Reason
	}
	switch exitCode {
	case 2:
		if reason == "" {
			reason = "blocked by hook"
		}
		return HookResult{Decision: DecisionDeny, Reason: reason}
	case HaltExitCode:
		if reason == "" {
			reason = "turn halted by hook"
		}
		return HookResult{Decision: DecisionDeny, Halt: true, Reason: reason}
	}
	if hasJSON {
		return result
	}
	slog.Warn(
		"Hook failed with non-blocking error",
		"command", hook.Command,
		"exit_code", exitCode,
		"stderr", strings.TrimSpace(stderr.String()),
		"error", err,
	)
	return failed(fmt.Sprintf("%s (exit code %d)", cmp.Or(reason, "no output"), exitCode))
}
