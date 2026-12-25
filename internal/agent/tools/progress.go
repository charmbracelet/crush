package tools

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
)

const (
	// progressPollInterval is how often a running command's output is
	// checked and, if it changed, published. It also caps the update rate,
	// so a chatty command cannot flood the UI.
	progressPollInterval = 200 * time.Millisecond

	// progressMaxBytes bounds the trailing output carried by one event.
	progressMaxBytes = 64 * 1024
)

// ToolProgress carries live output for a running tool call. It is display
// only: it is never persisted or sent to the model, and the tool result
// replaces it.
type ToolProgress struct {
	SessionID  string `json:"session_id"`
	ToolCallID string `json:"tool_call_id"`
	ShellID    string `json:"shell_id,omitempty"`
	Output     string `json:"output"`
}

// progressReporter publishes size-limited live output for one tool call.
type progressReporter struct {
	sessionID  string
	toolCallID string
	publish    func(ToolProgress)

	lastSeq    uint64
	lastOutput string
}

func newProgressReporter(ctx context.Context, pub pubsub.Publisher[ToolProgress], sessionID, toolCallID string) *progressReporter {
	if pub == nil || toolCallID == "" {
		return nil
	}
	return &progressReporter{
		sessionID:  sessionID,
		toolCallID: toolCallID,
		publish: func(p ToolProgress) {
			p.Output = redact.Hide(ctx, p.Output)
			pub.Publish(pubsub.UpdatedEvent, p)
		},
	}
}

// report publishes the shell's current output if it changed since the last
// event.
func (r *progressReporter) report(bgShell *shell.BackgroundShell) {
	if r == nil || r.publish == nil || r.toolCallID == "" {
		return
	}
	seq := bgShell.OutputSeq()
	if seq == r.lastSeq {
		return
	}
	r.lastSeq = seq
	stdout, stderr := bgShell.GetOutputTail(progressMaxBytes)
	r.publishOutput(bgShell.ID, stdout, stderr)
}

func (r *progressReporter) publishOutput(shellID, stdout, stderr string) {
	if r == nil || r.publish == nil || r.toolCallID == "" {
		return
	}
	tail := tailProgressOutput(combineProgressOutput(stdout, stderr))
	if tail == r.lastOutput {
		return
	}
	r.lastOutput = tail
	r.publish(ToolProgress{
		SessionID:  r.sessionID,
		ToolCallID: r.toolCallID,
		ShellID:    shellID,
		Output:     tail,
	})
}

// WatchOutput calls publish with the end of what a command has printed so
// far, bounded and paced as [ToolProgress] is, each time there is more of it,
// until ctx ends.
func WatchOutput(ctx context.Context, output *shell.CappedBuffer, publish func(tail string)) {
	ticker := time.NewTicker(progressPollInterval)
	defer ticker.Stop()
	var last string
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		// Past the limit, so that tailProgressOutput cuts it on a line.
		tail := output.Tail(progressMaxBytes + utf8.UTFMax)
		tail = tailProgressOutput(strings.TrimRight(tail, "\r\n"))
		if tail != last {
			last = tail
			publish(redact.Hide(ctx, tail))
		}
	}
}

// combineProgressOutput joins stdout and stderr the way the final tool
// result shows them.
func combineProgressOutput(stdout, stderr string) string {
	stdout = strings.TrimRight(stdout, "\r\n")
	stderr = strings.TrimRight(stderr, "\r\n")
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

// tailProgressOutput keeps the last progressMaxBytes of output, starting on
// a line boundary when one is available, and preserving UTF-8 boundaries.
func tailProgressOutput(output string) string {
	if len(output) <= progressMaxBytes {
		return output
	}
	tail := output[len(output)-progressMaxBytes:]
	if idx := strings.IndexByte(tail, '\n'); idx >= 0 && idx < len(tail)-1 {
		tail = tail[idx+1:]
	} else {
		skip := 0
		for skip < len(tail) && skip < utf8.UTFMax-1 && !utf8.RuneStart(tail[skip]) {
			skip++
		}
		tail = tail[skip:]
	}
	return strings.Clone(tail)
}
