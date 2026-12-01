package tools

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
)

type RenameParams struct {
	Symbol  string `json:"symbol" description:"The symbol name to rename"`
	NewName string `json:"new_name" description:"The new name for the symbol"`
	Path    string `json:"path,omitempty" description:"The directory to search in. Defaults to the current working directory."`
}

const RenameToolName = "lsp_rename"

//go:embed lsp_rename.md
var renameDescription string

func NewRenameTool(
	lspManager *lsp.Manager,
	permissions permission.Service,
	files history.Service,
	filetracker filetracker.Service,
	workingDir string,
) fantasy.AgentTool {
	root := fsext.NewRoot(workingDir)
	return fantasy.NewAgentTool(
		RenameToolName,
		renameDescription,
		func(ctx context.Context, params RenameParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Symbol == "" {
				return fantasy.NewTextErrorResponse("symbol is required"), nil
			}
			if params.NewName == "" {
				return fantasy.NewTextErrorResponse("new_name is required"), nil
			}
			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, errors.New("session ID is required for renaming symbols")
			}
			if permissions == nil {
				return fantasy.ToolResponse{}, errors.New("permission service is required for renaming symbols")
			}
			resolved, err := resolveSymbol(ctx, lspManager, root, params.Symbol, params.Path)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Symbol '%s' not found", params.Symbol)), nil
			}

			edit, err := resolved.client.Rename(ctx, resolved.path, resolved.line, resolved.char, params.NewName)
			if err != nil {
				slog.Error("Failed to rename symbol", "error", err, "symbol", params.Symbol)
				return fantasy.NewTextErrorResponse(fmt.Sprintf("rename failed: %s", err)), nil
			}
			if edit == nil {
				return fantasy.NewTextResponse(fmt.Sprintf("No rename edits generated for symbol '%s'", params.Symbol)), nil
			}

			// Refuse deletes and outside paths before prompting; the plan's root confines every write.
			plan, err := resolved.client.PlanEdit(*edit)
			if err != nil {
				slog.Warn("Refused rename edit from LSP server", "error", err, "symbol", params.Symbol)
				return fantasy.NewTextErrorResponse(fmt.Sprintf("refusing rename edits: %s", err)), nil
			}
			defer plan.Close()
			// Compute every file's new content once, before permission, so
			// Apply writes exactly what was approved and a bad edit is
			// refused without prompting.
			if err := plan.Prepare(); err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("failed to compute rename edits: %s", err)), nil
			}

			names := plan.Files()
			granted, err := permissions.Request(ctx, permission.CreatePermissionRequest{
				SessionID:  sessionID,
				ToolCallID: call.ID,
				ToolName:   RenameToolName,
				Action:     "write",
				// A rename can touch files anywhere in the project, and the
				// plan refuses any outside it, so the grant covers the
				// project. Before this was keyed on no path at all.
				Path:        plan.Path("."),
				Description: renameDescriptionFor(params, names),
			})
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("permission request failed: %w", err)
			}
			if !granted {
				return PermissionDeniedResponse(permissions, call.ID), nil
			}

			if files != nil {
				for _, name := range names {
					content, err := plan.Read(name)
					if err != nil {
						slog.Warn("Failed to read file for version tracking", "path", name, "error", err)
						continue
					}
					if _, err := files.CreateVersion(ctx, sessionID, plan.Path(name), string(content)); err != nil {
						slog.Warn("Failed to create file version", "path", name, "error", err)
					}
				}
			}

			if err := plan.Apply(); err != nil {
				if errors.Is(err, lsp.ErrFileChanged) {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("A file no longer matches what was approved (%s), so the rename was not applied. Nothing was written. Run %s again to recompute the rename against the current files.", err, RenameToolName)), nil
				}
				// A write can fail after others landed, so servers must still hear about them.
				notifyLSPs(ctx, lspManager, "")
				return fantasy.NewTextErrorResponse(fmt.Sprintf("failed to apply rename edits, some may already be applied to %s: %s", strings.Join(names, ", "), err)), nil
			}

			if filetracker != nil {
				for _, name := range names {
					filetracker.RecordRead(ctx, sessionID, plan.Path(name))
				}
			}

			notifyLSPs(ctx, lspManager, "")

			var b strings.Builder
			fmt.Fprintf(&b, "Renamed '%s' to '%s' in %d file(s):\n\n", params.Symbol, params.NewName, len(names))
			for _, name := range names {
				fmt.Fprintf(&b, "  %s\n", plan.Path(name))
			}

			text := b.String()
			if len(names) > 0 {
				text += "\n" + getDiagnostics(plan.Path(names[0]), lspManager)
			}

			return fantasy.NewTextResponse(text), nil
		},
	)
}

// renameDescriptionFor describes a rename and lists the files it touches,
// given relative to the working directory.
func renameDescriptionFor(params RenameParams, names []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Rename '%s' to '%s' in %d file(s):", params.Symbol, params.NewName, len(names))
	for _, name := range names {
		fmt.Fprintf(&b, "\n  %s", name)
	}
	return b.String()
}
