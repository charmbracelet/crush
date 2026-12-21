package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

func TestBashTool_RefusesUnwaitedJobs(t *testing.T) {
	t.Parallel()
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	for _, command := range []string{
		"sleep 1 &",
		"touch started & echo hi",
		"(touch started &)",
		"(touch started &); wait",
		"echo $(touch started &)",
		"echo `touch started &`",
		"cat <(touch started &)",
		"if true; then touch started & fi",
		"f() { touch started & }; f",
		"case a in a) touch started & ;; esac",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			workingDir := t.TempDir()
			tool, perms := newBashToolWithRecordingPerms(workingDir, true)
			resp := runBashTool(t, tool, ctx, BashParams{Description: "background", Command: command})
			require.True(t, resp.IsError)
			require.Equal(t, backgroundRefusal, resp.Content)
			require.NoFileExists(t, filepath.Join(workingDir, "started"))
			require.Zero(t, perms.requestCount, "a refused command should not prompt")
		})
	}
}

func TestBashTool_AllowsNonJobAmpersands(t *testing.T) {
	t.Parallel()
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")

	for _, tc := range []struct{ command, want string }{
		{"echo piped |& cat", "piped"},
		{"echo to-stderr >&2", "to-stderr"},
		{"echo commented # &", "commented"},
		{"echo $((1234&4095))", "1234"},
		{"case a in a) echo fell ;& b) echo through ;; esac", "fell\nthrough"},
		{"echo appended &>> out; cat out", "appended"},
		{"echo redirected 2>&1", "redirected"},
		{"echo both-streams &> out; cat out", "both-streams"},
		{`echo "quoted & amp"`, "quoted & amp"},
		{"cat <<EOF\nheredoc & more\nEOF\n", "heredoc & more"},
		{"echo first > a & echo second > b & wait; cat a b", "first\nsecond"},
		{"echo first > a & echo second > b; wait; cat a b", "first\nsecond"},
		{"(echo inner > a & wait); cat a", "inner"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			tool, _ := newBashToolWithRecordingPerms(t.TempDir(), true)
			resp := runBashTool(t, tool, ctx, BashParams{Description: "allowed", Command: tc.command})
			require.False(t, resp.IsError, resp.Content)
			require.NotContains(t, resp.Content, "Exit code")
			require.Contains(t, resp.Content, tc.want)
		})
	}
}

// A run_in_background job keeps its & jobs while it runs, so `server &
// run-tests` works there. The trailing sleep keeps the job running past the
// fast-exit window, so the call returns a shell ID.
func TestBashTool_BackgroundJobMayUseAmpersand(t *testing.T) {
	t.Parallel()
	ctx := context.WithValue(context.Background(), SessionIDContextKey, "test-session")
	tool, _ := newBashToolWithRecordingPerms(t.TempDir(), true)

	resp := runBashTool(t, tool, ctx, BashParams{
		Description:     "server and client",
		Command:         "sleep 5 & echo started; sleep 5",
		RunInBackground: true,
	})

	require.False(t, resp.IsError, resp.Content)
	var meta BashResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	require.NotEmpty(t, meta.ShellID)
	t.Cleanup(func() {
		_ = shell.GetBackgroundShellManager().Kill(context.Background(), meta.ShellID)
	})
}
