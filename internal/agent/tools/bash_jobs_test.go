package tools

import (
	"context"
	"testing"

	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// A command says when it left & jobs behind, and only then.
func TestBashTool_ReportsStoppedJobs(t *testing.T) {
	t.Parallel()
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	for _, tc := range []struct {
		command string
		stopped bool
	}{
		{"sleep 30 & echo ok", true},
		{"(sleep 30 &); echo ok", true},
		{"(sleep 30 &); wait; echo ok", true},
		{"sleep 30 & sleep 0.1 & wait -n; echo ok", true},
		{"sleep 0.3 & wait && echo ok", false},
		{"sleep 0.3 & { wait; }; echo ok", false},
		{"f() { wait; }; sleep 0.3 & f; echo ok", false},
		{"sleep 30 & pid=$!; echo ok; kill $pid", false},
		{"head -n 1 <(yes ok)", false},
		{"echo 'ok &' 2>&1 && true", false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			tool, _ := newBashToolWithRecordingPerms(t.TempDir(), true)
			resp := runBashTool(t, tool, ctx, BashParams{Description: "jobs", Command: tc.command})
			require.False(t, resp.IsError, resp.Content)
			require.Contains(t, resp.Content, "ok")
			require.NotContains(t, resp.Content, "Exit code")
			if tc.stopped {
				require.Contains(t, resp.Content, shell.JobsStoppedNote)
			} else {
				require.NotContains(t, resp.Content, shell.JobsStoppedNote)
			}
		})
	}
}
