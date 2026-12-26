package tools

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/diff"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

type ReplaceSymbolParams struct {
	Symbol      string `json:"symbol" description:"The symbol name to target (e.g., function name, method name, type name)"`
	FilePath    string `json:"file_path" description:"The path to the file containing the symbol"`
	Replacement string `json:"replacement,omitempty" description:"The replacement text. Required for 'replace' action. For 'add_before'/'add_after', the text to insert. Ignored for 'delete'."`
	Action      string `json:"action,omitempty" description:"Operation to perform: 'replace' (default, replace entire symbol), 'add_before' (insert before symbol), 'add_after' (insert after symbol), 'delete' (remove symbol entirely)"`
}

const ReplaceSymbolToolName = "lsp_replace_symbol"

//go:embed lsp_replace_symbol.md
var replaceSymbolDescription string

// ReplaceSymbolResponseMetadata carries diff data for the renderer.
type ReplaceSymbolResponseMetadata struct {
	FilePath string `json:"file_path"`
	// Diff is the change's unified diff, kept instead of both whole files.
	Diff string `json:"diff,omitempty"`
	// OldContent and NewContent are set only in sessions saved before
	// replacements kept just their diff.
	OldContent string `json:"old_content,omitempty"`
	NewContent string `json:"new_content,omitempty"`
	Action     string `json:"action"`
}

// ReplaceSymbolPermissionsParams carries diff data for the permission dialog.
type ReplaceSymbolPermissionsParams struct {
	FilePath   string `json:"file_path"`
	OldContent string `json:"old_content"`
	NewContent string `json:"new_content"`
}

func NewReplaceSymbolTool(
	lspManager *lsp.Manager,
	permissions permission.Service,
	files history.Service,
	filetracker filetracker.Service,
	workingDir string,
) fantasy.AgentTool {
	root := fsext.NewRoot(workingDir)
	return fantasy.NewAgentTool(
		ReplaceSymbolToolName,
		replaceSymbolDescription,
		func(ctx context.Context, params ReplaceSymbolParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Symbol == "" {
				return fantasy.NewTextErrorResponse("symbol is required"), nil
			}
			if params.FilePath == "" {
				return fantasy.NewTextErrorResponse("file_path is required"), nil
			}

			action := params.Action
			if action == "" {
				action = "replace"
			}
			switch action {
			case "replace", "add_before", "add_after", "delete":
			default:
				return fantasy.NewTextErrorResponse(fmt.Sprintf("invalid action %q: must be replace, add_before, add_after, or delete", action)), nil
			}
			if (action == "replace" || action == "add_before" || action == "add_after") && params.Replacement == "" {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("replacement is required for action %q", action)), nil
			}

			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, errors.New("session ID is required for replacing symbols")
			}
			if permissions == nil {
				return fantasy.ToolResponse{}, errors.New("permission service is required for replacing symbols")
			}

			filePath := filepathext.SmartJoin(workingDir, params.FilePath)
			// Refuse before asking the server: opening the file sends it the contents.
			if _, inside := root.Resolve(filePath); !inside {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("refusing to edit %s: it is outside the working directory", params.FilePath)), nil
			}
			lspManager.Start(ctx, filePath)

			client := findLSPClient(lspManager, filePath)
			if client == nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("no LSP client handles file: %s", params.FilePath)), nil
			}

			symbols, err := client.DocumentSymbols(ctx, filePath)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("failed to get document symbols: %s", err)), nil
			}

			target := findSymbolByName(symbols, params.Symbol)
			if target == nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("symbol '%s' not found in %s", params.Symbol, params.FilePath)), nil
			}

			rng := target.GetRange()
			startLine, endLine := int(rng.Start.Line)+1, int(rng.End.Line)+1
			edit := protocol.WorkspaceEdit{Changes: map[protocol.DocumentURI][]protocol.TextEdit{
				protocol.URIFromPath(filePath): {symbolLineEdit(rng, action, params.Replacement)},
			}}

			// The plan's root confines reads and writes, so a symlink cannot lead them outside the project.
			plan, err := client.PlanEdit(edit)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("refusing to edit %s: %s", params.FilePath, err)), nil
			}
			defer plan.Close()
			name := plan.Files()[0]
			path := plan.Path(name)

			// Compute the edit once, before permission, so the dialog shows the
			// diff and Apply writes exactly that diff.
			newContent, err := plan.Content(name)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to edit symbol: %s", err)), nil
			}
			oldContent, err := plan.Read(name)
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to read file: %s", err)), nil
			}

			granted, err := permissions.Request(ctx, permission.CreatePermissionRequest{
				SessionID:  sessionID,
				ToolCallID: call.ID,
				ToolName:   ReplaceSymbolToolName,
				Action:     "write",
				// The file, not the project: the service keys the grant on its
				// folder, so "allow for session" covers that folder only.
				Path:        path,
				Description: fmt.Sprintf("%s symbol '%s' in %s", action, params.Symbol, name),
				Params: ReplaceSymbolPermissionsParams{
					FilePath:   path,
					OldContent: string(oldContent),
					NewContent: string(newContent),
				},
			})
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("permission request failed: %w", err)
			}
			if !granted {
				return NewPermissionDeniedResponse(), nil
			}

			if files != nil {
				if _, err := files.CreateVersion(ctx, sessionID, path, string(oldContent)); err != nil {
					slog.Warn("Failed to create file version before replace", "path", path, "error", err)
				}
			}

			if err := plan.Apply(); err != nil {
				if errors.Is(err, lsp.ErrFileChanged) {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("File %s no longer matches what was approved (%s), so the change was not applied. Nothing was written. Run %s again to recompute the change against the current file.", path, err, ReplaceSymbolToolName)), nil
				}
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to write file %s, which may now be partly written: %s", path, err)), nil
			}

			if filetracker != nil {
				filetracker.RecordRead(ctx, sessionID, path)
			}

			pending := notifyLSPs(ctx, lspManager, path)

			var summary string
			switch action {
			case "replace":
				summary = fmt.Sprintf("Replaced symbol '%s' in %s (lines %d-%d)", params.Symbol, path, startLine, endLine)
			case "add_before":
				summary = fmt.Sprintf("Inserted before symbol '%s' in %s (before line %d)", params.Symbol, path, startLine)
			case "add_after":
				summary = fmt.Sprintf("Inserted after symbol '%s' in %s (after line %d)", params.Symbol, path, endLine)
			case "delete":
				summary = fmt.Sprintf("Deleted symbol '%s' from %s (lines %d-%d)", params.Symbol, path, startLine, endLine)
			}

			patch, _, _ := diff.GenerateDiff(string(oldContent), string(newContent), strings.TrimPrefix(path, workingDir))
			resp := fantasy.NewTextResponse(summary + "\n" + getDiagnostics(path, lspManager) + pending)
			resp = fantasy.WithResponseMetadata(resp, ReplaceSymbolResponseMetadata{
				FilePath: path,
				Diff:     patch,
				Action:   action,
			})
			return resp, nil
		},
	)
}

// endOfLine is a character offset past the end of any line; text edits
// clamp it to the line's end.
const endOfLine = math.MaxUint32

// symbolLineEdit returns the text edit that performs action on the whole
// lines the symbol range spans.
func symbolLineEdit(rng protocol.Range, action, replacement string) protocol.TextEdit {
	lines := protocol.Range{
		Start: protocol.Position{Line: rng.Start.Line},
		End:   protocol.Position{Line: rng.End.Line, Character: endOfLine},
	}
	switch action {
	case "add_before":
		start := lines.Start
		return protocol.TextEdit{Range: protocol.Range{Start: start, End: start}, NewText: replacement + "\n"}
	case "add_after":
		end := lines.End
		return protocol.TextEdit{Range: protocol.Range{Start: end, End: end}, NewText: "\n" + replacement}
	case "delete":
		lines.End = protocol.Position{Line: rng.End.Line + 1}
		return protocol.TextEdit{Range: lines}
	default:
		return protocol.TextEdit{Range: lines, NewText: replacement}
	}
}

// findSymbolByName searches for a symbol by name in the document symbol tree.
func findSymbolByName(symbols []protocol.DocumentSymbolResult, name string) protocol.DocumentSymbolResult {
	for _, sym := range symbols {
		if sym.GetName() == name {
			return sym
		}
		if ds, ok := sym.(*protocol.DocumentSymbol); ok && len(ds.Children) > 0 {
			children := make([]protocol.DocumentSymbolResult, len(ds.Children))
			for i := range ds.Children {
				children[i] = &ds.Children[i]
			}
			if found := findSymbolByName(children, name); found != nil {
				return found
			}
		}
	}
	return nil
}
