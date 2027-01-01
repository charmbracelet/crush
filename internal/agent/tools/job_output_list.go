package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/x/ansi"
)

// JobListToolName names the retired job_list tool, whose listing job_output
// now gives when called without a shell_id. Old transcripts still hold it.
const JobListToolName = "job_list"

// maxJobListCommandWidth bounds how much of each command a listing shows.
const maxJobListCommandWidth = 80

// JobListEntry describes one background job in a listing.
type JobListEntry struct {
	ShellID     string `json:"shell_id"`
	Command     string `json:"command"`
	Description string `json:"description"`
	Running     bool   `json:"running"`
	ExitCode    int    `json:"exit_code"`
}

type JobListResponseMetadata struct {
	Jobs []JobListEntry `json:"jobs"`
}

// listJobs lists the background shells started in this session.
func listJobs(ctx context.Context, jobs BackgroundJobs) (fantasy.ToolResponse, error) {
	scope, err := jobs.Scope(ctx)
	if err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}
	shells := shell.GetBackgroundShellManager().Jobs(scope)
	if len(shells) == 0 {
		return fantasy.NewTextResponse("No background jobs in this session."), nil
	}

	now := time.Now()
	var metadata JobListResponseMetadata
	var b strings.Builder
	for _, bgShell := range shells {
		entry := jobListEntry(bgShell)
		metadata.Jobs = append(metadata.Jobs, entry)
		fmt.Fprintf(&b, "%s  %s  %s\n", entry.ShellID, jobListStatus(bgShell, entry, now), jobListCommand(ctx, entry))
	}
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(strings.TrimRight(b.String(), "\n")), metadata), nil
}

func jobListEntry(bgShell *shell.BackgroundShell) JobListEntry {
	_, _, done, err := bgShell.GetOutput()
	return JobListEntry{
		ShellID:     bgShell.ID,
		Command:     bgShell.Command,
		Description: bgShell.Description,
		Running:     !done,
		ExitCode:    shell.ExitCode(err),
	}
}

func jobListStatus(bgShell *shell.BackgroundShell, entry JobListEntry, now time.Time) string {
	if entry.Running {
		return "running for " + now.Sub(bgShell.StartedAt).Round(time.Second).String()
	}
	took := bgShell.CompletedAt().Sub(bgShell.StartedAt).Round(time.Second)
	return fmt.Sprintf("exited %d after %s", entry.ExitCode, took)
}

func jobListCommand(ctx context.Context, entry JobListEntry) string {
	// Hide secrets before the cut can leave a piece of one too short to
	// recognize.
	command, _, multiline := strings.Cut(redact.Hide(ctx, entry.Command), "\n")
	if multiline {
		command += " …"
	}
	command = ansi.Truncate(command, maxJobListCommandWidth, "…")
	if entry.Description != "" {
		command += " (" + entry.Description + ")"
	}
	return command
}
