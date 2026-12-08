package pluginhost

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/crush/internal/shell"
	"mvdan.cc/sh/v3/interp"
)

func init() {
	shell.RegisterBuiltin("crush", handleCrush)
}

// recorder collects the calls one job makes through the crush builtin. It is
// safe for concurrent use, as a script may run commands in the background.
type recorder struct {
	mu      sync.Mutex
	actions []Action
}

func (r *recorder) record(a Action) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.actions = append(r.actions, a)
}

// recorded returns the actions recorded so far, in order.
func (r *recorder) recorded() []Action {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.actions)
}

type recorderCtxKey struct{}

// levelFlags maps the flags of `crush notify` to their levels.
var levelFlags = map[string]Level{
	"--info":    LevelInfo,
	"--success": LevelSuccess,
	"--warn":    LevelWarn,
	"--error":   LevelError,
}

// handleCrush implements the crush builtin, through which a job calls back
// into Crush:
//
//	crush prompt [TEXT...]
//	crush notify [--info|--success|--warn|--error] [--] [TEXT...]
//	crush widget NAME [TEXT...]
//	crush widget NAME --clear
//
// TEXT is the words joined by spaces or, without any, all of stdin, trailing
// newlines trimmed. A prompt or notification of nothing but whitespace is
// dropped. Any other invocation, and every one outside a job (the bash tool,
// hooks, custom tools), runs the crush program instead.
func handleCrush(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	rec, _ := ctx.Value(recorderCtxKey{}).(*recorder)
	if rec == nil || len(args) < 2 {
		return shell.ErrPassThrough
	}

	switch args[1] {
	case "prompt":
		text, err := readText(ctx, args[2:], stdin)
		if err != nil {
			return err
		}
		if strings.TrimSpace(text) != "" {
			rec.record(Prompt{Text: text})
		}
	case "notify":
		level, words := LevelInfo, args[2:]
		for len(words) > 0 && strings.HasPrefix(words[0], "-") {
			flag := words[0]
			words = words[1:]
			if flag == "--" {
				break
			}
			l, ok := levelFlags[flag]
			if !ok {
				return usage(stderr, "usage: crush notify [--info|--success|--warn|--error] [--] [TEXT...]")
			}
			level = l
		}
		text, err := readText(ctx, words, stdin)
		if err != nil {
			return err
		}
		if strings.TrimSpace(text) != "" {
			rec.record(Notify{Level: level, Text: text})
		}
	case "widget":
		if len(args) < 3 || strings.HasPrefix(args[2], "-") {
			return usage(stderr, "usage: crush widget NAME [TEXT...|--clear]")
		}
		name, words := args[2], args[3:]
		if len(words) == 1 && words[0] == "--clear" {
			rec.record(SetWidget{Name: name, Clear: true})
			return nil
		}
		text, err := readText(ctx, words, stdin)
		if err != nil {
			return err
		}
		rec.record(SetWidget{Name: name, Text: text})
	default:
		return shell.ErrPassThrough
	}
	return nil
}

// readText returns words joined by spaces or, when there are none, all of
// stdin, with trailing newlines trimmed. Input too long to hold keeps its
// head and tail, as command output does.
func readText(ctx context.Context, words []string, stdin io.Reader) (string, error) {
	text := strings.Join(words, " ")
	if len(words) == 0 && stdin != nil {
		buf := shell.NewCappedBuffer()
		if _, err := io.Copy(buf, shell.ContextReader(ctx, stdin)); err != nil {
			return "", err
		}
		// Input that ended because the job ran out of time, its writer
		// stopped, may be cut short, so it does not count.
		if err := ctx.Err(); err != nil {
			return "", err
		}
		text = buf.String()
	}
	return strings.TrimRight(text, "\n"), nil
}

// usage prints a usage line to stderr and fails the command the way a shell
// builtin given bad arguments does.
func usage(stderr io.Writer, line string) error {
	fmt.Fprintln(stderr, line)
	return interp.ExitStatus(2)
}
