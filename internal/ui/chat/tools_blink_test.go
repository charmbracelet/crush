package chat

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// A running call's dot blinks: hollow on every other second of its run,
// whichever header draws it.
func TestRunningToolDotBlinks(t *testing.T) {
	t.Parallel()

	jobInput, err := json.Marshal(map[string]any{"shell_id": "sh-1"})
	require.NoError(t, err)
	headers := []struct {
		name string
		call message.ToolCall
		ctx  ToolRenderer
	}{
		{"tool", message.ToolCall{ID: "c", Name: "view", Input: `{"file_path":"/tmp/a.go"}`, Finished: true}, &ViewToolRenderContext{}},
		{"job", message.ToolCall{ID: "c", Name: "job_output", Input: string(jobInput), Finished: true}, &JobOutputToolRenderContext{}},
		{"mcp", message.ToolCall{ID: "c", Name: "mcp__prickly__javascript_eval", Input: `{"text":"1+1"}`, Finished: true}, &MCPToolRenderContext{}},
		{"docker", message.ToolCall{ID: "c", Name: "mcp__docker__mcp-add", Input: `{"name":"github"}`, Finished: true}, &DockerMCPToolRenderContext{}},
		{"terminal", message.ToolCall{ID: "c", Name: "terminal", Input: `{"action":"write","text":"hi"}`, Finished: true}, &TerminalToolRenderContext{}},
	}
	for _, header := range headers {
		t.Run(header.name, func(t *testing.T) {
			t.Parallel()

			sty := styles.CharmtonePantera()
			render := func(elapsed time.Duration) string {
				return ansi.Strip(header.ctx.RenderTool(&sty, 120, &ToolRenderOpts{
					ToolCall: header.call, Status: ToolStatusRunning, Elapsed: elapsed,
				}))
			}
			out := render(500 * time.Millisecond)
			require.Contains(t, out, styles.ToolPending, "the first second")
			require.NotContains(t, out, styles.ToolPendingBlink, "the first second")

			out = render(1500 * time.Millisecond)
			require.Contains(t, out, styles.ToolPendingBlink, "the second second")
			require.NotContains(t, out, styles.ToolPending, "the second second")

			out = render(2500 * time.Millisecond)
			require.Contains(t, out, styles.ToolPending, "the third second")
			require.NotContains(t, out, styles.ToolPendingBlink, "the third second")
		})
	}
}

// Only a running call blinks. A call in any other state keeps the dot of
// that state, and so does a running one whose run is not on the clock.
func TestToolDotBlinksOnlyWhileRunning(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	opts := &ToolRenderOpts{Elapsed: 1500 * time.Millisecond}
	for _, status := range []ToolStatus{
		ToolStatusAwaitingPermission, ToolStatusSuccess, ToolStatusError, ToolStatusCanceled,
	} {
		opts.Status = status
		require.Equal(t, toolIcon(&sty, status), toolDot(&sty, status, opts), "status %d", status)
	}

	require.Equal(t, sty.Tool.IconPendingBlink.String(), toolDot(&sty, ToolStatusRunning, opts),
		"every other second of a run")

	require.Equal(t, toolIcon(&sty, ToolStatusRunning), toolDot(&sty, ToolStatusRunning, nil), "no options")
	require.Equal(t, toolIcon(&sty, ToolStatusRunning),
		toolDot(&sty, ToolStatusRunning, &ToolRenderOpts{Status: ToolStatusRunning}), "a run of unknown length")
	require.Equal(t, toolIcon(&sty, ToolStatusRunning),
		toolDot(&sty, ToolStatusRunning, &ToolRenderOpts{Status: ToolStatusRunning, Elapsed: 2 * time.Second}),
		"the third second of a run")
}

// The item draws the blink through its own render, on the re-render it
// gets when its timer moves on: the dot flips once a second. A call's
// clock snaps to whole seconds, as took= does, so the run here starts on
// one.
func TestRunningToolItemDrawsTheBlink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sty := styles.CharmtonePantera()
		tc := message.ToolCall{
			ID: "run1", Name: "view", Input: `{"file_path":"/tmp/a.go"}`, Finished: true,
			StartedAtMs: time.Now().Truncate(time.Second).Add(-2 * time.Second).UnixMilli(),
		}
		item := newBaseToolMessageItem(&sty, tc, nil, &ViewToolRenderContext{}, false)

		dot := func() string {
			out := ansi.Strip(item.RawRender(120))
			switch {
			case strings.Contains(out, styles.ToolPendingBlink):
				return "hollow"
			case strings.Contains(out, styles.ToolPending):
				return "filled"
			}
			return "none"
		}

		require.Equal(t, "filled", dot(), "two seconds in")
		time.Sleep(time.Second)
		require.Equal(t, "hollow", dot(), "three seconds in")
		time.Sleep(time.Second)
		require.Equal(t, "filled", dot(), "four seconds in")
	})
}
