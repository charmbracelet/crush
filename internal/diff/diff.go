package diff

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aymanbagabas/go-udiff"
)

// GenerateDiff creates a unified diff from two file contents
func GenerateDiff(beforeContent, afterContent, fileName string) (string, int, int) {
	fileName = label(fileName)

	var (
		unified   = udiff.Unified("a/"+fileName, "b/"+fileName, beforeContent, afterContent)
		additions = 0
		removals  = 0
	)

	lines := strings.SplitSeq(unified, "\n")
	for line := range lines {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			additions++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removals++
		}
	}

	return unified, additions, removals
}

// Relabel returns patch, a diff made by GenerateDiff, with its file headers
// relabelled for fileName as GenerateDiff labels them.
func Relabel(patch, fileName string) string {
	_, rest, _ := strings.Cut(patch, "\n")
	_, hunks, _ := strings.Cut(rest, "\n")
	name := label(fileName)
	return "--- a/" + name + "\n+++ b/" + name + "\n" + hunks
}

// label is fileName as a diff header names it: slash-separated and relative,
// so a path with its working directory cut off reads the same on Windows.
func label(fileName string) string {
	return strings.TrimPrefix(filepath.ToSlash(fileName), "/")
}

// Parse reads a unified diff of a single file, as GenerateDiff writes it,
// back into its hunks.
func Parse(patch string) (udiff.UnifiedDiff, error) {
	var (
		u udiff.UnifiedDiff
		h *udiff.Hunk
	)
	for line := range strings.SplitAfterSeq(patch, "\n") {
		if line == "" {
			continue
		}
		if h == nil && (strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ")) {
			continue
		}
		var l udiff.Line
		switch line[0] {
		case '@':
			from, to, err := parseHunkHeader(line)
			if err != nil {
				return u, err
			}
			h = &udiff.Hunk{FromLine: from, ToLine: to}
			u.Hunks = append(u.Hunks, h)
			continue
		case '\\':
			// The line before has no newline at the end of the file.
			if h != nil && len(h.Lines) > 0 {
				last := &h.Lines[len(h.Lines)-1]
				last.Content = strings.TrimSuffix(last.Content, "\n")
			}
			continue
		case ' ':
			l.Kind = udiff.Equal
		case '-':
			l.Kind = udiff.Delete
		case '+':
			l.Kind = udiff.Insert
		default:
			return u, fmt.Errorf("invalid diff line %q", strings.TrimSuffix(line, "\n"))
		}
		if h == nil {
			return u, fmt.Errorf("diff line %q outside a hunk", strings.TrimSuffix(line, "\n"))
		}
		l.Content = line[1:]
		h.Lines = append(h.Lines, l)
	}
	return u, nil
}

// parseHunkHeader returns the first old and new line numbers of a hunk
// header such as "@@ -1,3 +1,4 @@".
func parseHunkHeader(line string) (from, to int, err error) {
	fields := strings.Fields(line)
	if len(fields) < 4 || fields[0] != "@@" || fields[3] != "@@" {
		return 0, 0, fmt.Errorf("invalid hunk header %q", strings.TrimSpace(line))
	}
	num := func(field, sign string) (int, error) {
		start, _, _ := strings.Cut(strings.TrimPrefix(field, sign), ",")
		n, err := strconv.Atoi(start)
		if err != nil || !strings.HasPrefix(field, sign) {
			return 0, fmt.Errorf("invalid hunk header %q", strings.TrimSpace(line))
		}
		// An empty side is written as line 0 but starts at line 1.
		return max(n, 1), nil
	}
	if from, err = num(fields[1], "-"); err != nil {
		return 0, 0, err
	}
	if to, err = num(fields[2], "+"); err != nil {
		return 0, 0, err
	}
	return from, to, nil
}
