package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

func finishedJob(t *testing.T, command, description string) *shell.BackgroundShell {
	t.Helper()
	m := shell.GetBackgroundShellManager()
	job, err := m.Start(t.Context(), shell.JobScope{}, &shell.Options{WorkingDir: t.TempDir(), Coreutils: shell.CoreutilsTurtle}, command, description, 50)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Kill(context.Background(), job.ID) })
	job.Wait()
	return job
}

// runningJob starts a background job for session "s" and returns it with a
// job_output tool and call that read it.
func runningJob(t *testing.T, command string) (context.Context, *shell.BackgroundShell, fantasy.AgentTool, fantasy.ToolCall) {
	t.Helper()
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "s")
	jobs := tools.NewBackgroundJobs(new(int), nil, nil)
	scope, err := jobs.Scope(ctx)
	require.NoError(t, err)
	m := shell.GetBackgroundShellManager()
	opts := &shell.Options{WorkingDir: t.TempDir(), Coreutils: shell.CoreutilsTurtle}
	job, err := m.Start(ctx, scope, opts, command, "build", 50)
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Kill(context.Background(), job.ID) })
	job.MarkBackground()
	tool := tools.NewJobOutputTool(t.TempDir(), jobs, nil)
	call := fantasy.ToolCall{ID: "1", Name: tools.JobOutputToolName, Input: `{"shell_id":"` + job.ID + `"}`}
	return ctx, job, tool, call
}

func TestJobReportAfterRead(t *testing.T) {
	t.Parallel()
	ctx, job, tool, call := runningJob(t, "echo ready; sleep 2; exit 3")
	require.Eventually(t, func() bool { return job.OutputSeq() > 0 }, time.Second, time.Millisecond)
	out, err := tool.Run(ctx, call)
	require.NoError(t, err)
	require.Contains(t, out.Content, "Status: running")
	require.Contains(t, out.Content, "ready")
	job.Wait()
	report := jobReport(ctx, job, t.TempDir(), time.Time{})
	require.True(t, report.Failed)
	require.Contains(t, report.Output, "Exit code 3")
	require.Contains(t, report.Output, "your last job_output call already showed all of it")
	require.NotContains(t, report.Output, "\nready\n")

	// A summary after the read took it out of the session's history.
	report = jobReport(ctx, job, t.TempDir(), time.Now().Add(time.Second))
	require.Contains(t, report.Output, "\nready\n")
	require.Contains(t, report.Output, "Exit code 3")

	out, err = tool.Run(ctx, call)
	require.NoError(t, err)
	require.Contains(t, out.Content, "ready")
}

func TestJobReportAfterTruncatedRead(t *testing.T) {
	t.Parallel()
	ctx, job, tool, call := runningJob(t, "seq 1 20000; sleep 5")
	require.Eventually(t, func() bool {
		stdout, _, _, _ := job.GetOutput()
		return strings.HasSuffix(stdout, "\n20000\n")
	}, 5*time.Second, time.Millisecond)
	out, err := tool.Run(ctx, call)
	require.NoError(t, err)
	require.Contains(t, out.Content, "lines truncated")
	require.True(t, job.OutputReadAt().IsZero(), "a cut-short read must not count as seen")
}

func TestJobReportVisibleSince(t *testing.T) {
	env := testEnv(t)
	c := &coordinator{sessions: env.sessions, messages: env.messages}
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	require.True(t, c.visibleSince(ctx, sess).IsZero(), "an uncompacted session keeps every read")

	checkpoint, err := env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "summary"}},
	})
	require.NoError(t, err)
	sess.SummaryMessageID = checkpoint.ID
	require.Equal(t, time.Unix(checkpoint.CreatedAt+1, 0), c.visibleSince(ctx, sess))

	sess.SummaryMessageID = "gone"
	require.False(t, c.visibleSince(ctx, sess).Before(time.Now().Add(-time.Second)),
		"a missing checkpoint must not let an old read stand in for the output")
}

func TestJobReportOverlappingReads(t *testing.T) {
	t.Parallel()
	job := finishedJob(t, "echo first; echo last >&2", "build")
	seq := job.OutputSeq()
	require.Greater(t, seq, uint64(1))
	job.MarkOutputRead(seq - 1)
	require.Contains(t, jobReport(t.Context(), job, t.TempDir(), time.Time{}).Output, "\nlast\n")

	job.MarkOutputRead(seq)
	job.MarkOutputRead(seq - 1) // An older read finishes late.
	require.Contains(t, jobReport(t.Context(), job, t.TempDir(), time.Time{}).Output, "already showed all of it")
}

func TestJobReport(t *testing.T) {
	t.Parallel()

	t.Run("success", func(t *testing.T) {
		t.Parallel()
		job := finishedJob(t, "echo built", "build it")
		report := jobReport(t.Context(), job, t.TempDir(), time.Time{})
		require.Equal(t, job.ID, report.Job)
		require.Equal(t, "build it", report.Label)
		require.False(t, report.Failed)
		require.Contains(t, report.Output, "Command: echo built\nCompleted after ")
		require.Contains(t, report.Output, "built")
	})

	t.Run("failure carries the exit code and stderr", func(t *testing.T) {
		t.Parallel()
		job := finishedJob(t, "echo oops >&2; exit 3", "")
		report := jobReport(t.Context(), job, t.TempDir(), time.Time{})
		require.True(t, report.Failed)
		require.Contains(t, report.Output, "\nFailed after ")
		require.Contains(t, report.Output, "Exit code 3")
		require.Contains(t, report.Output, "oops")
		require.Equal(t, "echo oops >&2; exit 3", report.Label, "no description falls back to the command")
	})

	t.Run("no output says so", func(t *testing.T) {
		t.Parallel()
		report := jobReport(t.Context(), finishedJob(t, "true", "quiet"), t.TempDir(), time.Time{})
		require.True(t, strings.HasSuffix(report.Output, "no output"), report.Output)
	})
}

func TestJobReportHidesSecrets(t *testing.T) {
	t.Parallel()

	token := fake("ghp_", 36)
	report := jobReport(t.Context(), finishedJob(t, "echo GITHUB_TOKEN="+token, "leak"), t.TempDir(), time.Time{})
	require.NotContains(t, report.Output, token)
	require.Contains(t, noIDs(report.Output), "GITHUB_TOKEN=[REDACTED:github-token]")
}
