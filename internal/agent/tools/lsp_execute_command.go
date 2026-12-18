package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
)

type ExecuteCommandParams struct {
	// TODO should this one target a named lsp instead of by path?
	Command   string `json:"command" description:"The LSP command identifier exactly as the server registers it (from executeCommandProvider.commands)"`
	Arguments string `json:"arguments,omitempty" description:"A JSON-encoded array of arguments for the command, e.g. [\"foo\", 3]. Omit when the command takes no arguments."`
	Path      string `json:"path,omitempty" description:"The directory used to select the LSP server. Defaults to the current working directory."`
}

const ExecuteCommandToolName = "lsp_execute_command"

//go:embed lsp_execute_command.md
var executeCommandDescription string

// ExecuteCommandResponseMetadata represents the metadata for an
// lsp_execute_command tool response.
type ExecuteCommandResponseMetadata struct {
	Command      string   `json:"command"`
	Result       string   `json:"result,omitempty"`
	ChangedFiles []string `json:"changed_files,omitempty"`
}

func NewExecuteCommandTool(
	lspManager *lsp.Manager,
	permissions permission.Service,
	files history.Service,
	filetracker filetracker.Service,
	workingDir string,
) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		ExecuteCommandToolName,
		executeCommandDescription,
		func(ctx context.Context, params ExecuteCommandParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Command == "" {
				return fantasy.NewTextErrorResponse("command is required"), nil
			}

			var args []json.RawMessage
			if strings.TrimSpace(params.Arguments) != "" {
				if err := json.Unmarshal([]byte(params.Arguments), &args); err != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("invalid arguments: expected a JSON-encoded array, got %q: %s", params.Arguments, err)), nil
				}
			}

			absDir, err := filepath.Abs(workingDir)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("invalid path: %s", err)), nil
			}

			lspManager.Start(ctx, absDir)

			client := findExecuteCommandClient(lspManager, absDir, params.Command, workingDir)
			if client == nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("no LSP server available for path %q", workingDir)), nil
			}

			sessionID := GetSessionFromContext(ctx)
			if sessionID != "" && permissions != nil {
				granted, err := permissions.Request(ctx, permission.CreatePermissionRequest{
					SessionID:   sessionID,
					ToolCallID:  call.ID,
					ToolName:    ExecuteCommandToolName,
					Description: fmt.Sprintf("Execute LSP command '%s'", params.Command),
				})
				if err != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("permission request failed: %w", err)
				}
				if !granted {
					return NewPermissionDeniedResponse(), nil
				}
			}

			result, changedFiles, err := client.ExecuteCommand(ctx, params.Command, args)
			if err != nil {
				slog.Error("Failed to execute LSP command", "error", err, "command", params.Command)
				return fantasy.NewTextErrorResponse(fmt.Sprintf("command failed: %s", err)), nil
			}

			if sessionID != "" {
				recordServerChangedFiles(ctx, files, filetracker, sessionID, changedFiles)
			}

			if len(changedFiles) > 0 {
				notifyLSPs(ctx, lspManager, "")
			}

			var b strings.Builder
			fmt.Fprintf(&b, "Executed command '%s' with %d argument(s).\n", params.Command, len(args))
			if result == nil {
				b.WriteString("Result: null\n")
			} else {
				fmt.Fprintf(&b, "Result: %s\n", result)
			}
			if len(changedFiles) > 0 {
				b.WriteString("\nChanged files:\n")
				for _, f := range changedFiles {
					fmt.Fprintf(&b, "  %s\n", f)
				}
				b.WriteString("\n" + getDiagnostics(changedFiles[0], lspManager))
			}

			metadata := ExecuteCommandResponseMetadata{
				Command:      params.Command,
				ChangedFiles: changedFiles,
			}
			if result != nil {
				metadata.Result = string(result)
			}

			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(b.String()), metadata), nil
		},
	)
}

// findExecuteCommandClient picks a ready LSP client for the given directory,
// preferring one that advertises the command in its executeCommandProvider.
func findExecuteCommandClient(lspManager *lsp.Manager, dir, command, workingDir string) *lsp.Client {
	if lspManager == nil {
		return nil
	}
	var fallback *lsp.Client
	for client := range lspManager.Clients().Seq() {
		if client.GetServerState() != lsp.StateReady {
			continue
		}
		if !fsext.HasPrefix(dir, workingDir) {
			continue
		}
		if fallback == nil {
			fallback = client
		}
		if opts := client.GetExecuteCommandOptions(); opts != nil && slices.Contains(opts.Commands, command) {
			return client
		}
	}
	return fallback
}

// recordServerChangedFiles records files changed by a server-initiated
// workspace edit in the session history and read tracker, mirroring the
// bookkeeping the edit tools perform for their own writes.
func recordServerChangedFiles(ctx context.Context, files history.Service, filetracker filetracker.Service, sessionID string, paths []string) {
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			// The file may have been renamed or deleted by the server.
			slog.Debug("Failed to read server-changed file", "path", path, "error", err)
			continue
		}
		if files != nil {
			if _, err := files.CreateVersion(ctx, sessionID, path, string(content)); err != nil {
				slog.Warn("Failed to create file version", "path", path, "error", err)
			}
		}
		if filetracker != nil {
			filetracker.RecordRead(ctx, sessionID, path)
		}
	}
}
