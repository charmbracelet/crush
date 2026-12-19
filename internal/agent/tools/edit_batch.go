package tools

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/diff"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/redact"
)

// MultiEditOperation is one replacement in an edit call's batch. An empty
// old_string on the first edit creates the file with new_string.
type MultiEditOperation struct {
	OldString  string `json:"old_string" description:"Exact text to find; empty on the first edit creates the file"`
	NewString  string `json:"new_string" description:"Replacement"`
	ReplaceAll bool   `json:"replace_all,omitempty" description:"Default false"`
}

type FailedEdit struct {
	Index int                `json:"index"`
	Error string             `json:"error"`
	Edit  MultiEditOperation `json:"edit"`
}

// MultiEditToolName names the retired multiedit tool, whose batches edit
// now takes. Old transcripts still hold calls under this name.
const MultiEditToolName = "multiedit"

func validateEdits(edits []MultiEditOperation) error {
	for i, edit := range edits {
		if i > 0 && edit.OldString == "" {
			return fmt.Errorf("edit %d: only the first edit can have empty old_string (for file creation)", i+1)
		}
	}
	return nil
}

// applyEditsToContent applies edits in order, collecting the ones that
// failed, and reports whether any matched only after whitespace
// normalization.
func applyEditsToContent(content string, edits []MultiEditOperation, startIndex int) (string, []FailedEdit, bool) {
	var failed []FailedEdit
	var corrected bool
	for i, edit := range edits {
		next, c, err := applyEditToContent(content, edit)
		if err != nil {
			failed = append(failed, FailedEdit{Index: startIndex + i + 1, Error: err.Error(), Edit: edit})
			continue
		}
		corrected = corrected || c
		content = next
	}
	return content, failed, corrected
}

// createFile writes a new file from the first edit's new_string with the
// rest of the batch applied.
func createFile(edit editContext, filePath string, edits []MultiEditOperation, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	if info, err := os.Stat(filePath); err == nil {
		if info.IsDir() {
			return fantasy.NewTextErrorResponse(fmt.Sprintf("path is a directory, not a file: %s", filePath)), nil
		}
		return fantasy.NewTextErrorResponse(fmt.Sprintf("file already exists: %s", filePath)), nil
	} else if !os.IsNotExist(err) {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to access file: %s", err)), nil
	}

	restored, err := restoreEditSecrets(edit.ctx, "", edits)
	if err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}
	content, failed, corrected := applyEditsToContent(restored[0].NewString, restored[1:], 1)
	if len(failed) > 0 {
		return failedEditsResponse(asWritten(failed, edits), len(edits)), nil
	}

	sessionID := GetSessionFromContext(edit.ctx)
	if sessionID == "" {
		return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for creating a new file")
	}

	patch, additions, removals := diff.GenerateDiff("", content, strings.TrimPrefix(filePath, edit.workingDir))
	meta := EditResponseMetadata{Diff: patch, Additions: additions, Removals: removals, EditsApplied: batchCount(edits)}

	shown, scope, inside := edit.root.Scope(filePath)
	description := "Create file " + shown
	if len(edits) > 1 {
		description = fmt.Sprintf("Create file %s with %d edits", shown, len(edits))
	}
	granted, err := edit.permissions.Request(edit.ctx, permission.CreatePermissionRequest{
		SessionID:   sessionID,
		Path:        scope,
		ToolCallID:  call.ID,
		ToolName:    EditToolName,
		Action:      "write",
		Description: description,
		Params:      EditPermissionsParams{FilePath: shown, NewContent: content},
	})
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if !granted {
		return NewPermissionDeniedResponse(meta), nil
	}

	// Re-check the path after approval: a directory swapped for a symlink
	// while the prompt was open must not redirect the write.
	if err := revalidateWritePath(edit.root, filePath, scope, inside); err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}

	if err := writeFileWithParents(filePath, []byte(content)); err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to write file: %s", err)), nil
	}
	if _, err := edit.files.Create(edit.ctx, sessionID, filePath, ""); err != nil {
		slog.Error("Error creating file history", "error", err)
	}
	if _, err := edit.files.CreateVersion(edit.ctx, sessionID, filePath, content); err != nil {
		slog.Error("Error creating file history version", "error", err)
	}
	edit.filetracker.RecordRead(edit.ctx, sessionID, filePath)

	message := "File created: " + filePath
	if len(edits) > 1 {
		message = fmt.Sprintf("File created with %d edits: %s", len(edits), filePath)
	}
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(withWhitespaceNote(message, corrected)), meta), nil
}

// editFile applies a batch of replacements to an existing file, writing
// nothing unless every one applies.
func editFile(edit editContext, filePath string, edits []MultiEditOperation, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	sessionID, rawContent, oldContent, resp, err := loadExistingFile(edit, filePath, "session ID is required for editing a file")
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if resp.Content != "" || resp.IsError {
		return resp, nil
	}

	restored, err := restoreEditSecrets(edit.ctx, oldContent, edits)
	if err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}
	newContent, failed, corrected := applyEditsToContent(oldContent, restored, 0)
	failed = asWritten(failed, edits)
	switch {
	case len(failed) == 1 && len(edits) == 1:
		return fantasy.NewTextErrorResponse(failed[0].Error), nil
	case len(failed) > 0:
		return failedEditsResponse(failed, len(edits)), nil
	case newContent == oldContent:
		return fantasy.NewTextErrorResponse("new content is the same as old content. No changes made."), nil
	}
	if err := redact.Exposes(edit.ctx, oldContent, newContent); err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}

	patch, additions, removals := diff.GenerateDiff(oldContent, newContent, strings.TrimPrefix(filePath, edit.workingDir))
	meta := EditResponseMetadata{Diff: patch, Additions: additions, Removals: removals, EditsApplied: batchCount(edits)}

	shown, scope, inside := edit.root.Scope(filePath)
	description, message := fmt.Sprintf("Apply %d edits to file %s", len(edits), shown), fmt.Sprintf("Applied %d edits to file: %s", len(edits), filePath)
	if len(edits) == 1 {
		description, message = "Replace content in file "+shown, "Content replaced in file: "+filePath
		if edits[0].NewString == "" {
			description, message = "Delete content from file "+shown, "Content deleted from file: "+filePath
		}
	}
	granted, err := edit.permissions.Request(edit.ctx, permission.CreatePermissionRequest{
		SessionID:   sessionID,
		Path:        scope,
		ToolCallID:  call.ID,
		ToolName:    EditToolName,
		Action:      "write",
		Description: description,
		Params:      EditPermissionsParams{FilePath: shown, OldContent: oldContent, NewContent: newContent},
	})
	if err != nil {
		return fantasy.ToolResponse{}, err
	}
	if !granted {
		return NewPermissionDeniedResponse(meta), nil
	}

	writeContent := restoreLineEndings(rawContent, oldContent, newContent)

	// Re-check the path after approval: a directory swapped for a symlink
	// while the prompt was open must not redirect the write.
	if err := revalidateWritePath(edit.root, filePath, scope, inside); err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}

	if err := commitFileChange(edit, sessionID, filePath, rawContent, writeContent); err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to write file: %s", err)), nil
	}
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(withWhitespaceNote(message, corrected)), meta), nil
}

// batchCount is how many edits a batch applied, zero for a single edit so
// its metadata reads as before.
func batchCount(edits []MultiEditOperation) int {
	if len(edits) == 1 {
		return 0
	}
	return len(edits)
}

// failedEditsResponse refuses the whole call when any edit did not apply,
// so a file is never left with only some of its edits.
func failedEditsResponse(failed []FailedEdit, total int) fantasy.ToolResponse {
	var b strings.Builder
	fmt.Fprintf(&b, "no changes made: %d of %d edits did not apply, so none were written. Edits after a failed one may fail only because it did not apply. Fix these and resend all edits:", len(failed), total)
	for _, f := range failed {
		fmt.Fprintf(&b, "\n- edit %d: %s", f.Index, f.Error)
	}
	return fantasy.WithResponseMetadata(fantasy.NewTextErrorResponse(b.String()), EditResponseMetadata{EditsFailed: failed})
}

// applyEditToContent applies a single edit, reporting whether it only matched
// after whitespace normalization.
func applyEditToContent(content string, edit MultiEditOperation) (string, bool, error) {
	if edit.OldString == "" && edit.NewString == "" {
		return content, false, nil
	}
	if edit.OldString == "" {
		return "", false, fmt.Errorf("old_string cannot be empty for content replacement")
	}
	return findAndReplace(content, edit.OldString, edit.NewString, edit.ReplaceAll)
}

// restoreEditSecrets returns a copy of edits with the secrets of content
// that they only name by their redaction placeholders put back.
func restoreEditSecrets(ctx context.Context, content string, edits []MultiEditOperation) ([]MultiEditOperation, error) {
	restore := redact.Restorer(ctx, content)
	restored := slices.Clone(edits)
	for i := range restored {
		for _, t := range []*string{&restored[i].OldString, &restored[i].NewString} {
			v, err := restore(*t)
			if err != nil {
				return nil, err
			}
			*t = v
		}
	}
	return restored, nil
}

// asWritten reports failed edits as the model wrote them, placeholders and
// all, so restored secrets stay out of the metadata.
func asWritten(failed []FailedEdit, edits []MultiEditOperation) []FailedEdit {
	for i, f := range failed {
		failed[i].Edit = edits[f.Index-1]
	}
	return failed
}

// restoreSecrets puts back, in each of texts, the secrets of content that
// the model only saw as redaction placeholders, so edits it copied from
// redacted output apply to the real file.
func restoreSecrets(ctx context.Context, content string, texts ...*string) error {
	restore := redact.Restorer(ctx, content)
	for _, t := range texts {
		restored, err := restore(*t)
		if err != nil {
			return err
		}
		*t = restored
	}
	return nil
}
