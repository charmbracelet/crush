package tools

import (
	"context"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/x/ansi"
)

// jobLabelWidth bounds the one-line name a job goes by in a report.
const jobLabelWidth = 60

// JobResult is a background job's output and, once it has finished, how
// it ended, read in one snapshot.
type JobResult struct {
	// Text is the output, truncated with the rest spilled to a file, and
	// for a finished job any exit code or abort note.
	Text   string
	Done   bool
	Failed bool
	// Truncated is set when part of the output was cut from Text.
	Truncated bool
}

// ReadJobResult reads job's output as job_output and job reports show it.
func ReadJobResult(ctx context.Context, job *shell.BackgroundShell, spillDir string) JobResult {
	return formatJobResult(ctx, job, spillDir, false)
}

// JobReportResult is ReadJobResult for a completion report. It leaves out
// output a job_output call already returned in full at or after since, the
// earliest read the session can still see, and keeps how the job ended.
func JobReportResult(ctx context.Context, job *shell.BackgroundShell, spillDir string, since time.Time) JobResult {
	readAt := job.OutputReadAt()
	return formatJobResult(ctx, job, spillDir, !readAt.IsZero() && !readAt.Before(since))
}

func formatJobResult(ctx context.Context, job *shell.BackgroundShell, spillDir string, omitOutput bool) JobResult {
	stdout, stderr, done, err := job.GetOutput()
	if omitOutput {
		stdout, stderr = "No new output: your last job_output call already showed all of it.", ""
	}

	var parts []string
	if stdout != "" {
		parts = append(parts, stdout)
	}
	if stderr != "" {
		parts = append(parts, stderr)
	}
	msg := ""
	if done {
		msg = shell.Describe(err)
	}
	if msg != "" {
		parts = append(parts, msg)
	}

	joined := strings.Join(parts, "\n")
	text := TruncateOutput(ctx, joined, spillDir)
	truncated := text != joined
	if text == "" {
		text = BashNoOutput
	}
	return JobResult{Text: text, Done: done, Failed: msg != "", Truncated: truncated}
}

// JobLabel names a job by its description, or else its command, on one
// short line.
func JobLabel(job *shell.BackgroundShell) string {
	label := job.Description
	if label == "" {
		label = job.Command
	}
	return ansi.Truncate(strings.Join(strings.Fields(label), " "), jobLabelWidth, "…")
}
