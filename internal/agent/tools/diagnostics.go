package tools

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

type DiagnosticsParams struct {
	FilePath string `json:"file_path,omitempty" description:"Omit for the whole project"`
}

const DiagnosticsToolName = "lsp_diagnostics"

//go:embed diagnostics.md
var diagnosticsDescription string

func NewDiagnosticsTool(lspManager *lsp.Manager) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		DiagnosticsToolName,
		diagnosticsDescription,
		func(ctx context.Context, params DiagnosticsParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			// Unlike after an edit, the note does not send the model back
			// here: checking again would only wait out the same server.
			pending := pendingNote(syncLSPs(ctx, lspManager, params.FilePath), "")
			output := getDiagnostics(params.FilePath, lspManager) + pending
			return fantasy.NewTextResponse(output), nil
		},
	)
}

// lspDiagnosticsTimeout bounds how long a change waits for diagnostics.
const lspDiagnosticsTimeout = 5 * time.Second

// notifyLSPs notifies LSP servers that a file has changed and waits for
// the diagnostics they publish for it. Use this after edit operations. It
// returns a note to add to the tool output when a server has not published
// the file's diagnostics by the timeout.
// When filepath is empty, refreshes all open files across all LSP clients
// and sends a workspace-level change notification for full re-analysis.
func notifyLSPs(
	ctx context.Context,
	manager *lsp.Manager,
	filepath string,
) string {
	return pendingNote(syncLSPs(ctx, manager, filepath), " Check again with "+DiagnosticsToolName+".")
}

// syncLSPs is [notifyLSPs], returning the servers that have not published
// the file's diagnostics by the timeout.
func syncLSPs(ctx context.Context, manager *lsp.Manager, filepath string) (pending []string) {
	if manager == nil {
		return nil
	}
	if filepath == "" {
		// No specific file — refresh all open files for all clients.
		var wg sync.WaitGroup
		for client := range manager.Clients().Seq() {
			wg.Go(func() {
				mark := client.DiagnosticsMark("")
				client.RefreshOpenFiles(ctx)
				if err := client.NotifyWorkspaceChange(ctx); err != nil {
					slog.WarnContext(ctx, "Failed to notify workspace change", "error", err)
				}
				client.WaitForDiagnostics(ctx, mark, lspDiagnosticsTimeout)
			})
		}
		wg.Wait()
		return nil
	}

	manager.Start(ctx, filepath)

	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for client := range manager.Clients().Seq() {
		if !client.HandlesFile(filepath) {
			continue
		}
		mark := client.DiagnosticsMark(filepath)
		if err := client.OpenFile(ctx, filepath); err != nil {
			continue
		}
		version, err := client.NotifyChange(ctx, filepath)
		if err != nil {
			continue
		}
		wg.Go(func() {
			if client.WaitForFileDiagnostics(ctx, filepath, mark, version, lspDiagnosticsTimeout) {
				mu.Lock()
				pending = append(pending, client.GetName())
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	sort.Strings(pending)
	return pending
}

// pendingNote tells the model that the pending servers' diagnostics are
// missing from the output, followed by advice.
func pendingNote(pending []string, advice string) string {
	if len(pending) == 0 {
		return ""
	}
	return fmt.Sprintf("\n<diagnostics_pending>\n%s did not publish diagnostics for this file within %s, so it may still have errors not shown here.%s\n</diagnostics_pending>\n",
		strings.Join(pending, ", "), lspDiagnosticsTimeout, advice)
}

func getDiagnostics(filePath string, manager *lsp.Manager) string {
	if manager == nil {
		return ""
	}

	var fileDiagnostics []string
	var projectDiagnostics []string

	for lspName, client := range manager.Clients().Seq2() {
		for location, diags := range client.GetDiagnostics() {
			path, err := location.Path()
			if err != nil {
				slog.Error("Failed to convert diagnostic location URI to path", "uri", location, "error", err)
				continue
			}
			isCurrentFile := pathsEqual(path, filePath)
			for _, diag := range diags {
				formattedDiag := formatDiagnostic(path, diag, lspName)
				if isCurrentFile {
					fileDiagnostics = append(fileDiagnostics, formattedDiag)
				} else {
					projectDiagnostics = append(projectDiagnostics, formattedDiag)
				}
			}
		}
	}

	sortDiagnostics(fileDiagnostics)
	sortDiagnostics(projectDiagnostics)

	var output strings.Builder
	writeDiagnostics(&output, "file_diagnostics", fileDiagnostics)
	writeDiagnostics(&output, "project_diagnostics", projectDiagnostics)

	if len(fileDiagnostics) > 0 || len(projectDiagnostics) > 0 {
		fileErrors := countSeverity(fileDiagnostics, "Error")
		fileWarnings := countSeverity(fileDiagnostics, "Warn")
		projectErrors := countSeverity(projectDiagnostics, "Error")
		projectWarnings := countSeverity(projectDiagnostics, "Warn")
		output.WriteString("\n<diagnostic_summary>\n")
		fmt.Fprintf(&output, "Current file: %d errors, %d warnings\n", fileErrors, fileWarnings)
		fmt.Fprintf(&output, "Project: %d errors, %d warnings\n", projectErrors, projectWarnings)
		output.WriteString("</diagnostic_summary>\n")
	}

	out := output.String()
	slog.Debug("Diagnostics", "output", out)
	return out
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS != "windows" {
		return a == b
	}

	return strings.EqualFold(cleanDiagnosticPath(a), cleanDiagnosticPath(b))
}

func cleanDiagnosticPath(path string) string {
	if strings.HasPrefix(strings.ToLower(path), "file://") {
		if parsed, err := protocol.DocumentURI(path).Path(); err == nil {
			path = parsed
		}
	}
	return filepath.Clean(path)
}

func writeDiagnostics(output *strings.Builder, tag string, in []string) {
	if len(in) == 0 {
		return
	}
	output.WriteString("\n<" + tag + ">\n")
	if len(in) > 10 {
		output.WriteString(strings.Join(in[:10], "\n"))
		fmt.Fprintf(output, "\n... and %d more diagnostics", len(in)-10)
	} else {
		output.WriteString(strings.Join(in, "\n"))
	}
	output.WriteString("\n</" + tag + ">\n")
}

func sortDiagnostics(in []string) []string {
	sort.Slice(in, func(i, j int) bool {
		iIsError := strings.HasPrefix(in[i], "Error")
		jIsError := strings.HasPrefix(in[j], "Error")
		if iIsError != jIsError {
			return iIsError // Errors come first
		}
		return in[i] < in[j] // Then alphabetically
	})
	return in
}

func formatDiagnostic(pth string, diagnostic protocol.Diagnostic, source string) string {
	severity := "Info"
	switch diagnostic.Severity {
	case protocol.SeverityError:
		severity = "Error"
	case protocol.SeverityWarning:
		severity = "Warn"
	case protocol.SeverityHint:
		severity = "Hint"
	}

	location := fmt.Sprintf("%s:%d:%d", pth, diagnostic.Range.Start.Line+1, diagnostic.Range.Start.Character+1)

	sourceInfo := source
	if diagnostic.Source != "" {
		sourceInfo += " " + diagnostic.Source
	}

	codeInfo := ""
	if diagnostic.Code != nil {
		codeInfo = fmt.Sprintf("[%v]", diagnostic.Code)
	}

	tagsInfo := ""
	if len(diagnostic.Tags) > 0 {
		var tags []string
		for _, tag := range diagnostic.Tags {
			switch tag {
			case protocol.Unnecessary:
				tags = append(tags, "unnecessary")
			case protocol.Deprecated:
				tags = append(tags, "deprecated")
			}
		}
		if len(tags) > 0 {
			tagsInfo = fmt.Sprintf(" (%s)", strings.Join(tags, ", "))
		}
	}

	return fmt.Sprintf("%s: %s [%s]%s%s %s",
		severity,
		location,
		sourceInfo,
		codeInfo,
		tagsInfo,
		diagnostic.Message)
}

func countSeverity(diagnostics []string, severity string) int {
	count := 0
	for _, diag := range diagnostics {
		if strings.HasPrefix(diag, severity) {
			count++
		}
	}
	return count
}
