package tools

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"strings"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/permission"
)

type ReadMCPResourceParams struct {
	MCPName string `json:"mcp_name" description:"The MCP server name"`
	URI     string `json:"uri" description:"The resource URI to read"`
}

type ReadMCPResourcePermissionsParams struct {
	MCPName string `json:"mcp_name"`
	URI     string `json:"uri"`
}

const ReadMCPResourceToolName = "read_mcp_resource"

//go:embed read_mcp_resource.md
var readMCPResourceDescription string

func NewReadMCPResourceTool(mgr *mcp.Manager, permissions permission.Service, workingDir, dataDir string) fantasyagent.Tool {
	return NewParallelTool(
		ReadMCPResourceToolName,
		readMCPResourceDescription,
		func(ctx context.Context, params ReadMCPResourceParams, call fantasy.ToolCall) (fantasyagent.Result, error) {
			params.MCPName = strings.TrimSpace(params.MCPName)
			params.URI = strings.TrimSpace(params.URI)
			if params.MCPName == "" {
				return ErrorResult("mcp_name parameter is required")
			}
			if params.URI == "" {
				return ErrorResult("uri parameter is required")
			}

			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasyagent.Result{}, fmt.Errorf("session ID is required for reading MCP resources")
			}

			relPath := filepathext.SmartJoin(workingDir, cmp.Or(params.URI, "mcp-resource"))
			p, err := permissions.Request(
				ctx,
				permission.CreatePermissionRequest{
					SessionID:   sessionID,
					Path:        relPath,
					ToolCallID:  call.ID,
					ToolName:    ReadMCPResourceToolName,
					Action:      "read",
					Description: fmt.Sprintf("Read MCP resource from %s", params.MCPName),
					Params:      ReadMCPResourcePermissionsParams(params),
				},
			)
			if err != nil {
				return fantasyagent.Result{}, err
			}
			if !p {
				return NewPermissionDeniedResponse()
			}

			contents, err := mgr.ReadResource(ctx, params.MCPName, params.URI)
			if err != nil {
				return ErrorResult(err.Error())
			}
			if len(contents) == 0 {
				return TextResult(""), nil
			}

			// Resources are third-party output that rides along in every
			// later request, so bound them like MCP tool results.
			text := mcp.ResourceText(contents, dataDir)
			return TextResult(text), nil
		},
	)
}
