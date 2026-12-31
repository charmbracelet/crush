package lsp

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	powernap "github.com/charmbracelet/x/powernap/pkg/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

// editContent returns content with edits applied; it does not touch the filesystem.
func editContent(content []byte, edits []protocol.TextEdit, encoding powernap.OffsetEncoding) ([]byte, error) {
	// Lines keep their own "\r", so a file mixing line endings is counted the
	// way the server counts it and keeps the endings it had.
	lines := strings.Split(string(content), "\n")
	crlf := bytes.Contains(content, []byte("\r\n"))
	endsWithNewline := bytes.HasSuffix(content, []byte("\n"))

	// Check for overlapping edits
	for i, edit1 := range edits {
		for j := i + 1; j < len(edits); j++ {
			if rangesOverlap(edit1.Range, edits[j].Range) {
				return nil, fmt.Errorf("overlapping edits detected between edit %d and %d", i, j)
			}
		}
	}

	// Apply from the end, so earlier positions stay valid. Of the edits at one
	// position the last goes first, which leaves their texts in order.
	sortedEdits := slices.Clone(edits)
	slices.Reverse(sortedEdits)
	slices.SortStableFunc(sortedEdits, func(a, b protocol.TextEdit) int {
		return cmp.Or(
			cmp.Compare(b.Range.Start.Line, a.Range.Start.Line),
			cmp.Compare(b.Range.Start.Character, a.Range.Start.Character),
		)
	})

	for _, edit := range sortedEdits {
		edit.NewText = strings.ReplaceAll(edit.NewText, "\r\n", "\n")
		if line := int(edit.Range.Start.Line); line+1 < len(lines) && strings.HasSuffix(lines[line], "\r") || line+1 >= len(lines) && crlf {
			edit.NewText = strings.ReplaceAll(edit.NewText, "\n", "\r\n")
		}
		newLines, err := applyTextEdit(lines, edit, encoding)
		if err != nil {
			return nil, fmt.Errorf("failed to apply edit: %w", err)
		}
		lines = newLines
	}

	newContent := strings.Join(lines, "\n")
	if endsWithNewline && !strings.HasSuffix(newContent, "\n") {
		if crlf {
			newContent = strings.TrimSuffix(newContent, "\r") + "\r"
		}
		newContent += "\n"
	}
	return []byte(newContent), nil
}

func applyTextEdit(lines []string, edit protocol.TextEdit, encoding powernap.OffsetEncoding) ([]string, error) {
	startLine := int(edit.Range.Start.Line)
	endLine := int(edit.Range.End.Line)

	// Validate positions before accessing lines.
	if startLine < 0 || startLine >= len(lines) {
		return nil, fmt.Errorf("invalid start line: %d", startLine)
	}
	pastEnd := endLine < 0 || endLine >= len(lines)
	if pastEnd {
		endLine = len(lines) - 1
	}

	var startChar, endChar int
	switch encoding {
	case powernap.UTF8:
		// UTF-8: Character offset is already a byte offset
		startChar = int(edit.Range.Start.Character)
		endChar = int(edit.Range.End.Character)
	case powernap.UTF16:
		// UTF-16 (default): Convert to byte offset
		startLineContent := lines[startLine]
		endLineContent := lines[endLine]
		startChar = powernap.PositionToByteOffset(startLineContent, edit.Range.Start.Character)
		endChar = powernap.PositionToByteOffset(endLineContent, edit.Range.End.Character)
	default:
		// UTF-32: Character offset is codepoint count, convert to byte offset
		startLineContent := lines[startLine]
		endLineContent := lines[endLine]
		startChar = utf32ToByteOffset(startLineContent, edit.Range.Start.Character)
		endChar = utf32ToByteOffset(endLineContent, edit.Range.End.Character)
	}

	// Create result slice with initial capacity
	result := make([]string, 0, len(lines))

	// Copy lines before edit
	result = append(result, lines[:startLine]...)

	// Get the prefix of the start line
	startLineContent := lines[startLine]
	if end := len(strings.TrimSuffix(startLineContent, "\r")); startChar < 0 || startChar > end {
		startChar = end
	}
	prefix := startLineContent[:startChar]

	// Get the suffix of the end line
	endLineContent := lines[endLine]
	if end := len(strings.TrimSuffix(endLineContent, "\r")); pastEnd || endChar < 0 || endChar > end {
		endChar = end
	}
	suffix := endLineContent[endChar:]

	result = append(result, strings.Split(prefix+edit.NewText+suffix, "\n")...)

	// Add remaining lines
	if endLine+1 < len(lines) {
		result = append(result, lines[endLine+1:]...)
	}

	return result, nil
}

// utf32ToByteOffset converts a UTF-32 codepoint offset to a byte offset.
func utf32ToByteOffset(lineText string, codepointOffset uint32) int {
	if codepointOffset == 0 {
		return 0
	}

	var codepointCount uint32
	for byteOffset := range lineText {
		if codepointCount >= codepointOffset {
			return byteOffset
		}
		codepointCount++
	}
	return len(lineText)
}

// rangesOverlap checks if two LSP ranges overlap.
// Per the LSP specification, ranges are half-open intervals [start, end),
// so adjacent ranges where one's end equals another's start do NOT overlap.
// See https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/#range
func rangesOverlap(r1, r2 protocol.Range) bool {
	if r1.Start.Line > r2.End.Line || r2.Start.Line > r1.End.Line {
		return false
	}
	if r1.Start.Line == r2.End.Line && r1.Start.Character >= r2.End.Character {
		return false
	}
	if r2.Start.Line == r1.End.Line && r2.Start.Character >= r1.End.Character {
		return false
	}
	return true
}
