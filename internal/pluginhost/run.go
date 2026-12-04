package pluginhost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/x/ansi"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

const (
	// defaultTimeout bounds a job that sets no timeout of its own.
	defaultTimeout = 60 * time.Second
	// abandonGrace is how long a job waits, after its deadline, for the
	// interpreter to yield before it stops waiting on it.
	abandonGrace = time.Second
	// promptDelimiter ends the here-document a prompt is expanded in.
	promptDelimiter = "CRUSH_PROMPT_EOF"
	// maxErrLine caps the line of standard error an error quotes.
	maxErrLine = 200
)

// runShell is the executor behind a job; tests replace it.
var runShell = shell.Run

var shellIdentifier = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Run runs job's command and then, unless it failed, expands job's prompt.
// It returns once the job is done, or shortly after its timeout even when
// the interpreter does not yield.
func Run(ctx context.Context, job Job) Result {
	timeout := cmp.Or(job.Timeout, defaultTimeout)
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("timed out after %s", timeout))
	defer cancel()
	rec := &recorder{}
	ctx = context.WithValue(ctx, recorderCtxKey{}, rec)

	var res Result
	if job.Command != "" {
		res.Output, res.Err = runScript(ctx, job, job.Command)
	}
	if res.Err == nil && job.Prompt != "" {
		promptJob := job
		promptJob.Source = cmp.Or(job.PromptSource, job.Source)
		_, res.Err = runScript(ctx, promptJob, promptScript(job.Prompt))
	}
	res.Actions = rec.recorded()
	return res
}

// runScript runs script after the job's params, in the job's directory and
// environment, and returns its standard output, trailing newlines trimmed,
// and how it failed, if it did. An interpreter that has not yielded
// abandonGrace after ctx is done is left to finish on its own.
func runScript(ctx context.Context, job Job, script string) (string, error) {
	stdout, stderr := shell.NewCappedBuffer(), shell.NewCappedBuffer()
	opts := shell.RunOptions{
		Command: prelude(job.Params) + script,
		Cwd:     job.Dir,
		Env:     jobEnv(job),
		// An empty reader rather than nil: builtins such as jq read
		// stdin without checking for one.
		Stdin:     strings.NewReader(""),
		Stdout:    stdout,
		Stderr:    stderr,
		Coreutils: job.Coreutils,
	}
	run := runShell
	done := make(chan error, 1)
	go func() { done <- run(ctx, opts) }()

	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		select {
		case err = <-done:
		case <-time.After(abandonGrace):
			slog.Warn("Plugin job did not yield after cancel; abandoning goroutine", "trigger", job.Trigger, "name", job.Name)
			err = ctx.Err()
		}
	}

	// The buffers are safe to read even while an abandoned run writes.
	out := strings.TrimRight(stdout.String(), "\n")
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return out, context.Cause(ctx)
	}
	status, ok := errors.AsType[interp.ExitStatus](err)
	if !ok {
		return out, err
	}
	msg := fmt.Sprintf("exited with code %d", status)
	if line := firstLine(stderr.String()); line != "" {
		msg += ": " + ansi.Truncate(line, maxErrLine, "…")
	}
	return out, errors.New(msg)
}

// promptScript is a script that sends prompt to the agent through the crush
// builtin, expanded like the body of an unquoted here-document so params,
// variables, and $(commands) expand. Backticks are escaped first: prompts are
// full of Markdown code spans, which should read as written.
func promptScript(prompt string) string {
	prompt = escapeBackticks(prompt)
	if !strings.HasSuffix(prompt, "\n") {
		prompt += "\n"
	}
	return "crush prompt <<" + promptDelimiter + "\n" + prompt + promptDelimiter + "\n"
}

// escapeBackticks puts a backslash before every backtick that does not
// already have one.
func escapeBackticks(s string) string {
	var b strings.Builder
	backslashes := 0
	for _, r := range s {
		if r == '`' && backslashes%2 == 0 {
			b.WriteByte('\\')
		}
		if r == '\\' {
			backslashes++
		} else {
			backslashes = 0
		}
		b.WriteRune(r)
	}
	return b.String()
}

// prelude assigns every param to a shell variable of the same name. Values
// are quoted, so they never run as code; a name that is not a lowercase
// shell identifier is skipped.
func prelude(params map[string]string) string {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if !shellIdentifier.MatchString(name) {
			continue
		}
		quoted, err := syntax.Quote(params[name], syntax.LangBash)
		if err != nil {
			quoted = "''"
		}
		fmt.Fprintf(&b, "%s=%s\n", name, quoted)
	}
	return b.String()
}

// jobEnv is a job's environment: Crush's own with the markers every Crush
// shell sets, the job's extras, and what started the job.
func jobEnv(job Job) []string {
	env := append(os.Environ(), shell.CrushEnvMarkers()...)
	for _, k := range slices.Sorted(maps.Keys(job.Env)) {
		env = append(env, k+"="+job.Env[k])
	}
	env = append(env,
		"CRUSH_TRIGGER="+string(job.Trigger),
		"CRUSH_TRIGGER_NAME="+job.Name,
		"CRUSH_SESSION_ID="+job.SessionID,
		"CRUSH_PROJECT_DIR="+job.Dir,
		"CRUSH_VERSION="+version.Version,
	)
	if job.Source != "" {
		env = append(env,
			"CRUSH_PLUGIN_FILE="+job.Source,
			"CRUSH_PLUGIN_DIR="+filepath.Dir(job.Source),
		)
	}
	return env
}

// firstLine returns the first line of s that is not blank, trimmed.
func firstLine(s string) string {
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
