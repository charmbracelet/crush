package tools

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"charm.land/fantasy"
	"github.com/aymanbagabas/go-udiff"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/history"

	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
)

type EditParams struct {
	FilePath   string `json:"file_path" description:"The absolute path to the file to modify"`
	OldString  string `json:"old_string,omitempty" description:"The text to replace (omit when using edits)"`
	NewString  string `json:"new_string,omitempty" description:"The text to replace it with (omit when using edits)"`
	ReplaceAll bool   `json:"replace_all,omitempty" description:"Replace all occurrences of old_string (default false)"`
	// Edits batches several replacements into one call.
	Edits []MultiEditOperation `json:"edits,omitempty" description:"Several replacements for this file, applied in order and all-or-nothing. Leave old_string and new_string empty when using it."`
}

type EditPermissionsParams struct {
	FilePath   string `json:"file_path"`
	OldContent string `json:"old_content,omitempty"`
	NewContent string `json:"new_content,omitempty"`
}

type EditResponseMetadata struct {
	Additions int `json:"additions"`
	Removals  int `json:"removals"`
	// Diff is the change's unified diff, kept instead of both whole files.
	Diff string `json:"diff,omitempty"`
	// OldContent and NewContent are set only in sessions saved before edits
	// kept just their diff.
	OldContent string `json:"old_content,omitempty"`
	NewContent string `json:"new_content,omitempty"`
	// EditsApplied counts a batch's edits on success; they apply all or none.
	EditsApplied int          `json:"edits_applied,omitempty"`
	EditsFailed  []FailedEdit `json:"edits_failed,omitempty"`
}

// MultiEditResponseMetadata is how old multiedit transcripts named it.
type MultiEditResponseMetadata = EditResponseMetadata

const EditToolName = "edit"

//go:embed edit.md
var editDescription string

type editContext struct {
	ctx         context.Context
	permissions permission.Service
	files       history.Service
	filetracker filetracker.Service
	workingDir  string
	root        fsext.Root
}

func NewEditTool(
	lspManager *lsp.Manager,
	permissions permission.Service,
	files history.Service,
	filetracker filetracker.Service,
	workingDir string,
) fantasy.AgentTool {
	root := fsext.NewRoot(workingDir)
	return fantasy.NewAgentTool(
		EditToolName,
		editDescription,
		func(ctx context.Context, params EditParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.FilePath == "" {
				return fantasy.NewTextErrorResponse("file_path is required"), nil
			}

			params.FilePath = filepathext.SmartJoin(workingDir, params.FilePath)

			edits := params.Edits
			if len(edits) > 0 {
				if params.OldString != "" || params.NewString != "" || params.ReplaceAll {
					return fantasy.NewTextErrorResponse("use either old_string/new_string/replace_all or edits, not both"), nil
				}
				if err := validateEdits(edits); err != nil {
					return fantasy.NewTextErrorResponse(err.Error()), nil
				}
			} else {
				edits = []MultiEditOperation{{OldString: params.OldString, NewString: params.NewString, ReplaceAll: params.ReplaceAll}}
			}

			editCtx := editContext{ctx, permissions, files, filetracker, workingDir, root}
			var response fantasy.ToolResponse
			var err error
			if edits[0].OldString == "" {
				response, err = createFile(editCtx, params.FilePath, edits, call)
			} else {
				response, err = editFile(editCtx, params.FilePath, edits, call)
			}

			if err != nil {
				return response, err
			}
			if response.IsError {
				// Return early if there was an error during content replacement
				// This prevents unnecessary LSP diagnostics processing
				return response, nil
			}

			pending := notifyLSPs(ctx, lspManager, params.FilePath)

			text := fmt.Sprintf("<result>\n%s\n</result>\n", response.Content)
			text += getDiagnostics(params.FilePath, lspManager) + pending
			response.Content = text
			return response, nil
		},
	)
}

// findAndReplace performs a find-and-replace on content. When replaceAll is
// false it requires exactly one match. If an exact match fails, it falls back
// to whitespace-normalized matching and, failing that, returns a diagnostic
// hint describing why the replacement could not be made. The returned boolean
// reports whether the replacement relied on the whitespace-normalized
// fallback rather than an exact match.
func findAndReplace(content, old, new string, replaceAll bool) (string, bool, error) {
	if replaceAll {
		if strings.Contains(content, old) {
			return strings.ReplaceAll(content, old, new), false, nil
		}
	} else {
		index := strings.Index(content, old)
		switch {
		case index == -1:
			// Fall through to the fuzzy fallback below.
		case index != strings.LastIndex(content, old):
			return "", false, fmt.Errorf("old_string appears multiple times in the file. Please provide more context to ensure a unique match, or set replace_all to true")
		default:
			return content[:index] + new + content[index+len(old):], false, nil
		}
	}

	if result, ok := normalizedReplace(content, old, new, replaceAll); ok {
		return result, true, nil
	}
	return "", false, notFoundError(content, old)
}

// withWhitespaceNote appends the whitespace auto-correction note to a tool
// response message when the edit did not match the file byte-for-byte.
func withWhitespaceNote(message string, whitespaceCorrected bool) string {
	if !whitespaceCorrected {
		return message
	}
	return message + "\n" + whitespaceCorrectedNote
}

// notFoundError builds the "old_string not found" error, appending a
// diagnostic hint when one is available to help the caller self-correct.
func notFoundError(content, old string) error {
	msg := "old_string not found in file. Make sure it matches exactly, including whitespace and line breaks"
	if hint := diagnoseMismatch(content, old); hint != "" {
		msg += "\n\n" + hint
	}
	return errors.New(msg)
}

// commitFileChange writes newContent to filePath, updates the file history,
// and records the read in the file tracker. Callers must convert line endings
// before calling this function.
func commitFileChange(edit editContext, sessionID, filePath, oldContent, newContent string) error {
	if err := os.WriteFile(filePath, []byte(newContent), 0o644); err != nil {
		return fmt.Errorf("failed to write file: %w", err)
	}

	file, err := edit.files.GetByPathAndSession(edit.ctx, filePath, sessionID)
	if err != nil {
		_, err = edit.files.Create(edit.ctx, sessionID, filePath, oldContent)
		if err != nil {
			slog.Error("Error creating file history", "error", err)
		}
	}
	if file.Content != oldContent {
		// User manually changed the content; store an intermediate version.
		if _, err := edit.files.CreateVersion(edit.ctx, sessionID, filePath, oldContent); err != nil {
			slog.Error("Error creating file history version", "error", err)
		}
	}
	if _, err := edit.files.CreateVersion(edit.ctx, sessionID, filePath, newContent); err != nil {
		slog.Error("Error creating file history version", "error", err)
	}

	edit.filetracker.RecordRead(edit.ctx, sessionID, filePath)
	return nil
}

func loadExistingFile(edit editContext, filePath, sessionError string) (sessionID, rawContent, oldContent string, resp fantasy.ToolResponse, err error) {
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "", fantasy.NewTextErrorResponse(fmt.Sprintf("file not found: %s", filePath)), nil
		}
		return "", "", "", fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to access file: %s", err)), nil
	}

	if fileInfo.IsDir() {
		return "", "", "", fantasy.NewTextErrorResponse(fmt.Sprintf("path is a directory, not a file: %s", filePath)), nil
	}

	sessionID = GetSessionFromContext(edit.ctx)
	if sessionID == "" {
		return "", "", "", fantasy.ToolResponse{}, fmt.Errorf("%s", sessionError)
	}

	lastRead := edit.filetracker.LastReadTime(edit.ctx, sessionID, filePath)
	if lastRead.IsZero() {
		return "", "", "", fantasy.NewTextErrorResponse("you must read the file before editing it. Use the View tool first"), nil
	}

	modTime := fileInfo.ModTime().Truncate(time.Second)
	if modTime.After(lastRead) {
		return "", "", "", fantasy.NewTextErrorResponse(
			fmt.Sprintf(
				"file %s has been modified since it was last read (mod time: %s, last read: %s)",
				filePath, modTime.Format(time.RFC3339), lastRead.Format(time.RFC3339),
			),
		), nil
	}

	content, err := os.ReadFile(filePath)
	if err != nil {
		return "", "", "", fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to read file: %s", err)), nil
	}

	rawContent = string(content)
	oldContent, _ = fsext.ToUnixLineEndings(rawContent)
	return sessionID, rawContent, oldContent, fantasy.ToolResponse{}, nil
}

// restoreLineEndings returns newContent, an edit of oldContent (the LF
// normalized form of raw), with the line endings of raw put back. Lines that
// the edit left alone keep their exact ending. Lines it rewrote keep the
// ending of the line they replace, and added lines take the ending that most
// of raw uses.
func restoreLineEndings(raw, oldContent, newContent string) string {
	crlf := strings.Count(raw, "\r\n")
	if crlf == 0 {
		return newContent
	}
	lf := strings.Count(raw, "\n")
	if crlf == lf {
		windows, _ := fsext.ToWindowsLineEndings(newContent)
		return windows
	}

	majority := "\r\n"
	if crlf*2 < lf {
		majority = "\n"
	}
	rawLines := strings.SplitAfter(raw, "\n")
	var sb strings.Builder
	line, offset := 0, 0
	for _, e := range udiff.Lines(oldContent, newContent) {
		first := line + strings.Count(oldContent[offset:e.Start], "\n")
		last := first + strings.Count(oldContent[e.Start:e.End], "\n")
		sb.WriteString(strings.Join(rawLines[line:first], ""))

		replaced := rawLines[first:last]
		for i, part := range strings.SplitAfter(e.New, "\n") {
			text, isLine := strings.CutSuffix(part, "\n")
			sb.WriteString(text)
			if !isLine {
				continue
			}
			ending := majority
			if i < len(replaced) && strings.HasSuffix(replaced[i], "\n") {
				ending = "\n"
				if strings.HasSuffix(replaced[i], "\r\n") {
					ending = "\r\n"
				}
			}
			sb.WriteString(ending)
		}
		line, offset = last, e.End
	}
	sb.WriteString(strings.Join(rawLines[line:], ""))
	return sb.String()
}
