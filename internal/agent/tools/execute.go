package tools

import (
	"context"
	_ "embed"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/codemode"
)

const ExecuteToolName = "execute"

//go:embed execute.md
var executeDescription string

// ExecuteParams defines the parameters for the execute tool. The code string
// is freeform JavaScript, mirroring OpenCode's execute tool.
type ExecuteParams struct {
	Code string `json:"code" description:"JavaScript code to run"`
}

// ExecuteResponseMetadata carries the tool calls and touched files produced by
// a program so the UI can render them without parsing the LLM-facing text.
type ExecuteResponseMetadata struct {
	ToolCalls []codemode.ToolCall `json:"toolCalls"`
	Files     []string            `json:"files"`
}

// NewExecuteTool creates a new execute tool. The catalog function is called
// lazily on every run so it can close over tools that are built later.
func NewExecuteTool(catalog func() codemode.Catalog, opts codemode.Options) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		ExecuteToolName,
		executeDescription,
		func(ctx context.Context, params ExecuteParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if strings.TrimSpace(params.Code) == "" {
				return fantasy.NewTextErrorResponse("code is required"), nil
			}

			exec, err := codemode.New(catalog(), opts).Execute(ctx, params.Code)
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}

			content := exec.Output
			if content == "" {
				content = "(no output)"
			}

			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(content),
				ExecuteResponseMetadata{
					ToolCalls: exec.ToolCalls,
					Files:     exec.Files,
				},
			), nil
		},
	)
}
