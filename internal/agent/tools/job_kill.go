package tools

import (
	"context"
	_ "embed"
	"fmt"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/shell"
)

const (
	JobKillToolName = "job_kill"
)

//go:embed job_kill.md
var jobKillDescription string

type JobKillParams struct {
	ShellID string `json:"shell_id"`
}

type JobKillResponseMetadata struct {
	Instance    string `json:"instance,omitempty"`
	ShellID     string `json:"shell_id"`
	Command     string `json:"command"`
	Description string `json:"description"`
}

func NewJobKillTool(jobs BackgroundJobs) fantasyagent.Tool {
	return NewTool(
		JobKillToolName,
		jobKillDescription,
		func(ctx context.Context, params JobKillParams, call fantasy.ToolCall) (fantasyagent.Result, error) {
			if params.ShellID == "" {
				return ErrorResult("missing shell_id")
			}

			bgManager := shell.GetBackgroundShellManager()

			scope, err := jobs.Scope(ctx)
			if err != nil {
				return ErrorResult(err.Error())
			}
			bgShell, ok := bgManager.Lookup(scope, params.ShellID)
			if !ok {
				return ErrorResult(fmt.Sprintf("background shell not found: %s", params.ShellID))
			}

			metadata := JobKillResponseMetadata{
				Instance:    jobs.instance,
				ShellID:     params.ShellID,
				Command:     bgShell.Command,
				Description: bgShell.Description,
			}

			if err := bgManager.Kill(ctx, params.ShellID); err != nil {
				return ErrorResult(err.Error(), metadata)
			}

			result := fmt.Sprintf("Background shell %s terminated successfully", params.ShellID)
			return WithMetadata(TextResult(result), metadata), nil
		},
	)
}
