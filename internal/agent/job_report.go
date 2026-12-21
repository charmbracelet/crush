package agent

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
)

// reportJob tells sessionID that a background job it started has finished:
// folded into a turn in progress, or starting one, so the agent need not
// poll or block on the job. Jobs that finish together each deliver their
// own report; the session lock serializes them into the next step.
func (c *coordinator) reportJob(sessionID string, job *shell.BackgroundShell) {
	// The session may have been deleted while the job ran, and waking it
	// would only build a model to fail on the missing row.
	sess, err := c.sessions.Get(context.Background(), sessionID)
	if err != nil {
		slog.Debug("Dropping a job report for a missing session", "job", job.ID, "session", sessionID, "error", err)
		return
	}
	opts := c.cfg.Config().Options
	ctx := redact.WithEnabled(context.Background(), opts.SecretsRedacted())
	c.deliverReport(sessionID, jobReport(ctx, job, opts.DataDirectory, c.visibleSince(ctx, sess)))
}

// visibleSince is the earliest time a job_output read is still in the
// session's history. A summary replaces everything before its checkpoint,
// so reads up to then are gone even if the job's output did not change.
func (c *coordinator) visibleSince(ctx context.Context, sess session.Session) time.Time {
	if sess.SummaryMessageID == "" {
		return time.Time{}
	}
	checkpoint, err := c.messages.Get(ctx, sess.SummaryMessageID)
	if err != nil {
		// Nothing proves a read survived, so show the output again.
		return time.Now()
	}
	// Message times have whole-second precision; a read in the same
	// second as the checkpoint may have been summarized away.
	return time.Unix(checkpoint.CreatedAt+1, 0)
}

// jobReport describes a finished job: its command, how it ended, how long
// it ran, and its output unless a job_output read at or after since
// already returned all of it.
func jobReport(ctx context.Context, job *shell.BackgroundShell, spillDir string, since time.Time) message.SubAgentReport {
	result := tools.JobReportResult(ctx, job, spillDir, since)
	outcome := "Completed"
	if result.Failed {
		outcome = "Failed"
	}
	if done := job.CompletedAt(); !done.IsZero() {
		outcome += fmt.Sprintf(" after %s", done.Sub(job.StartedAt).Round(time.Second))
	}
	return message.SubAgentReport{
		Label:  tools.JobLabel(job),
		Output: redact.Secrets(ctx, fmt.Sprintf("Command: %s\n%s\n\n%s", job.Command, outcome, result.Text)),
		Failed: result.Failed,
		Job:    job.ID,
	}
}
