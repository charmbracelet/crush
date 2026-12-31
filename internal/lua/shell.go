package lua

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/shell"
	glua "github.com/yuin/gopher-lua"
	"mvdan.cc/sh/v3/interp"
)

const (
	// timeoutCode is the exit code of a command that ran out of time, the
	// one the timeout command uses.
	timeoutCode = 124

	// killGrace is how long a canceled command gets to end. The shell
	// interrupts it and kills it two seconds later, so only one that cannot
	// be killed takes longer.
	killGrace = 4 * time.Second

	// outputDelay is how long output is gathered before on_output gets it.
	// Programs print a line in several bits.
	outputDelay = 20 * time.Millisecond
)

var errCommandTimeout = errors.New("the command took too long")

// shellResult is how a plugin's command ended.
type shellResult struct {
	code           int
	stdout, stderr string
}

// sh implements crush.sh(command, options), which runs a command in Crush's
// own shell, the same one on every system. Values go in through env, where
// they need no quoting:
//
//	crush.sh('git commit -m "$message"', { env = { message = text } })
//
// As with $(...), the output comes without the newlines at its end.
func (p *Plugin) sh(L *glua.LState) int {
	run := shell.RunOptions{Command: L.CheckString(1)}
	s := optionsArg(L, 2)
	run.Cwd = p.abs(s.str("cwd", ""))
	run.Env = env.Merge(slices.Concat(p.m.opts.Env(), shell.CrushEnvMarkers()), texts(s, "env"))
	if stdin := s.str("stdin", ""); stdin != "" {
		run.Stdin = strings.NewReader(stdin)
	}
	timeout := timeoutOption(s, math.MaxInt64)
	onOutput := s.fn("on_output")
	checkOptions(L, 2, s)

	var result shellResult
	var err error
	p.release(L, func(ctx context.Context) { result, err = p.runShell(ctx, run, timeout, onOutput) })
	if err != nil {
		L.Error(glua.LString(err.Error()), 0)
	}
	L.Push(toLua(L, map[string]any{
		"ok":     result.code == 0,
		"code":   result.code,
		"stdout": result.stdout,
		"stderr": result.stderr,
	}))
	return 1
}

// runShell runs a command until it has ended or ctx, the timeout or the
// plugin has. What kept the command from running is in stderr. The error is
// one that onOutput raised, which ends the command too.
func (p *Plugin) runShell(ctx context.Context, run shell.RunOptions, timeout time.Duration, onOutput *glua.LFunction) (shellResult, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, errCommandTimeout)
	if p.m.opts.ShellEnv != nil {
		ctx = shell.WithEnv(ctx, p.m.opts.ShellEnv()...)
	}
	if p.m.opts.Coreutils != nil {
		run.Coreutils = p.m.opts.Coreutils()
	}
	stdout, stderr, live := shell.NewCappedBuffer(), shell.NewCappedBuffer(), newLiveOutput()
	run.Stdout, run.Stderr = stdout, stderr
	if onOutput != nil {
		run.Stdout, run.Stderr = io.MultiWriter(stdout, live), io.MultiWriter(stderr, live)
	}

	var runErr error // set once ended is closed
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		runErr = shell.Run(ctx, run)
	}()
	// The plugin's unloading waits for this too. Crush may exit right after
	// it, and nobody would be left to kill a command that hangs on.
	stop := p.keep(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(killGrace):
			slog.Warn("Leaving behind a plugin's command that does not stop", "plugin", p.name, "command", run.Command)
		}
	})
	defer stop()

	for running := true; running; {
		select {
		case <-ctx.Done():
			running = false
		case <-ended:
			running = false
		case <-live.ready:
			select {
			case <-ended:
			case <-time.After(outputDelay):
			}
		}
		chunk := live.take()
		if chunk == "" || ctx.Err() != nil {
			continue
		}
		err := p.call(ctx, onOutput, func(*glua.LState) []glua.LValue {
			return []glua.LValue{glua.LString(chunk)}
		}, nil)
		if err != nil && ctx.Err() == nil {
			return shellResult{}, err
		}
	}

	cause := context.Cause(ctx)
	stop()
	result := shellResult{stdout: trimNewlines(stdout.String()), stderr: trimNewlines(stderr.String())}
	switch {
	case errors.Is(cause, errCommandTimeout):
		result.code = timeoutCode
		result.explain(fmt.Sprintf("the command was stopped because it took longer than %s", timeout))
	case cause == nil:
		result.code = shell.ExitCode(runErr)
		if _, exited := errors.AsType[interp.ExitStatus](runErr); runErr != nil && !exited {
			result.explain(runErr.Error())
		}
	}
	return result, nil
}

// explain adds what went wrong with the command itself to stderr.
func (r *shellResult) explain(message string) {
	if r.stderr != "" {
		r.stderr += "\n"
	}
	r.stderr += message
}

func trimNewlines(s string) string { return strings.TrimRight(s, "\r\n") }

// liveOutput gathers the output of a command for its on_output. A command
// never waits for that. If it prints more than fits meanwhile, the middle is
// cut out, as from any other output.
type liveOutput struct {
	mu    sync.Mutex
	next  *shell.CappedBuffer
	ready chan struct{} // has a token when there is something to take
}

func newLiveOutput() *liveOutput {
	return &liveOutput{next: shell.NewCappedBuffer(), ready: make(chan struct{}, 1)}
}

func (o *liveOutput) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	select {
	case o.ready <- struct{}{}:
	default:
	}
	return o.next.Write(b)
}

// take returns what came since the last time.
func (o *liveOutput) take() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	chunk := o.next.String()
	if chunk != "" {
		o.next = shell.NewCappedBuffer()
	}
	return chunk
}
