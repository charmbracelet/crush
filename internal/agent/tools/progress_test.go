package tools

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

func newTestReporter() (*progressReporter, *[]ToolProgress) {
	var events []ToolProgress
	r := &progressReporter{
		sessionID:  "s1",
		toolCallID: "call1",
		publish:    func(p ToolProgress) { events = append(events, p) },
	}
	return r, &events
}

// TestProgressReporterSkipsUnchanged verifies that each change is published
// and repeats of the same output are dropped.
func TestProgressReporterSkipsUnchanged(t *testing.T) {
	t.Parallel()
	r, events := newTestReporter()

	r.publishOutput("001", "1\n", "")
	require.Len(t, *events, 1)
	require.Equal(t, "1", (*events)[0].Output)
	require.Equal(t, "call1", (*events)[0].ToolCallID)
	require.Equal(t, "001", (*events)[0].ShellID)

	r.publishOutput("001", "1\n2\n", "")
	require.Len(t, *events, 2)
	require.Equal(t, "1\n2", (*events)[1].Output)

	r.publishOutput("001", "1\n2\n", "")
	require.Len(t, *events, 2, "unchanged output should be skipped")
}

func TestProgressReporterCombinesStderr(t *testing.T) {
	t.Parallel()
	r, events := newTestReporter()
	r.publishOutput("001", "out\n", "err\n")
	require.Equal(t, "out\nerr", (*events)[0].Output)
}

// TestProgressReporterNoToolCallID verifies that nothing is published when
// there is no tool call to attach the output to.
func TestProgressReporterNoToolCallID(t *testing.T) {
	t.Parallel()
	r, events := newTestReporter()
	r.toolCallID = ""
	r.publishOutput("001", "x", "")
	require.Empty(t, *events)
}

func TestTailProgressOutputKeepsTail(t *testing.T) {
	t.Parallel()
	line := strings.Repeat("a", 99) + "\n"
	output := strings.Repeat(line, 2000) + "last"
	tail := tailProgressOutput(output)
	require.LessOrEqual(t, len(tail), progressMaxBytes)
	require.True(t, strings.HasSuffix(tail, "last"))
	require.True(t, strings.HasPrefix(tail, "a"), "tail should start on a line boundary")
}

func TestTailProgressOutputPreservesUTF8WithoutNewlines(t *testing.T) {
	t.Parallel()
	// Each "世" is 3 bytes; a 1-byte prefix makes the cut land mid-rune.
	output := "x" + strings.Repeat("世", progressMaxBytes)
	tail := tailProgressOutput(output)
	require.LessOrEqual(t, len(tail), progressMaxBytes)
	require.True(t, utf8.ValidString(tail))
	require.True(t, strings.HasPrefix(tail, "世"))
	require.True(t, strings.HasSuffix(tail, "世"))
}

func TestProgressReporterTrimsCRLFAndTrailingCR(t *testing.T) {
	t.Parallel()
	r, events := newTestReporter()

	r.publishOutput("001", "line1\r\nline2\r\n", "")
	require.Len(t, *events, 1)
	require.Equal(t, "line1\r\nline2", (*events)[0].Output)

	r.publishOutput("001", "50%\r60%\r", "")
	require.Len(t, *events, 2)
	require.Equal(t, "50%\r60%", (*events)[1].Output)
}

func TestProgressReporterSkipsUnchangedTail(t *testing.T) {
	t.Parallel()
	r, events := newTestReporter()
	bigStderr := strings.Repeat("e", progressMaxBytes+100)

	r.publishOutput("001", "first", bigStderr)
	require.Len(t, *events, 1)

	// Changing stdout when stderr alone fills the tail must not re-publish.
	r.publishOutput("001", "first\nsecond", bigStderr)
	require.Len(t, *events, 1)
}

func TestNilProgressReporterIsSafe(t *testing.T) {
	t.Parallel()
	var r *progressReporter
	r.publishOutput("001", "hello", "")
	require.Nil(t, newProgressReporter(t.Context(), nil, "s1", "call1"))
}

// TestWatchOutput checks that it passes on the end of all that was printed so
// far, at the pace of tool progress, and only when there is more.
func TestWatchOutput(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		output := shell.NewCappedBuffer()
		ctx, cancel := context.WithCancel(t.Context())
		var got []string
		go WatchOutput(ctx, output, func(tail string) { got = append(got, tail) })
		printed := func(s string) {
			_, _ = output.Write([]byte(s))
			time.Sleep(progressPollInterval)
			synctest.Wait()
		}

		printed("1\n")
		printed("")
		printed("2\n")
		require.Equal(t, []string{"1", "1\n2"}, got)

		printed(strings.Repeat(strings.Repeat("a", 99)+"\n", 2000) + "last\n")
		tail := got[len(got)-1]
		require.LessOrEqual(t, len(tail), progressMaxBytes)
		require.True(t, strings.HasPrefix(tail, strings.Repeat("a", 99)+"\n"), "it starts within a line")
		require.True(t, strings.HasSuffix(tail, "\nlast"))

		cancel()
		synctest.Wait()
		printed("late\n")
		require.Len(t, got, 3)
	})
}
