package tools

import (
	"fmt"
	"slices"
	"strings"
)

// whitespaceCorrectedNote tells the caller that old_string did not match
// byte-for-byte and that the edit was applied to whitespace-equivalent text
// found in the file, so it can verify the outcome.
const whitespaceCorrectedNote = "Note: old_string did not match exactly. The edit was applied to whitespace-equivalent text in the file and new_string was re-indented to match the file's style. Verify the result."

// normMatch is a line range in the original (un-normalized) content that
// matches the search pattern after whitespace normalization.
type normMatch struct{ startLine, endLine int }

// findNormalizedMatches searches content for old after collapsing each line's
// whitespace runs to single spaces. It returns the line ranges of all
// non-overlapping matches, mapped back to the original content's line numbers.
// Only matches that span whole lines are reported: replacements happen at line
// granularity, so accepting a partial-line match would discard the rest of the
// line.
func findNormalizedMatches(content, old string) []normMatch {
	contentLines := strings.Split(content, "\n")
	// A trailing newline would add a synthetic empty line that only matches at
	// EOF, hiding matches earlier in the file from the ambiguity check.
	oldLines := strings.Split(strings.TrimSuffix(old, "\n"), "\n")

	normOld := joinNormalized(oldLines)
	if strings.TrimSpace(normOld) == "" {
		return nil
	}

	normContentLines := make([]string, len(contentLines))
	for i, l := range contentLines {
		normContentLines[i] = normalizeWS(l)
	}
	normContent := strings.Join(normContentLines, "\n")

	var matches []normMatch
	searchFrom := 0
	for searchFrom <= len(normContent) {
		idx := strings.Index(normContent[searchFrom:], normOld)
		if idx == -1 {
			break
		}
		absIdx := searchFrom + idx
		end := absIdx + len(normOld)
		atLineStart := absIdx == 0 || normContent[absIdx-1] == '\n'
		atLineEnd := end == len(normContent) || normContent[end] == '\n'
		if !atLineStart || !atLineEnd {
			searchFrom = absIdx + 1
			continue
		}
		startLine := lineAtOffset(normContentLines, absIdx)
		endLine := startLine + len(oldLines) - 1
		if endLine >= len(contentLines) {
			break
		}
		matches = append(matches, normMatch{startLine, endLine})
		// Whole-line matches consume every line they cover, so resuming after
		// the match keeps the reported ranges disjoint.
		searchFrom = end + 1
	}
	return matches
}

// normalizedReplace attempts a whitespace-normalized find-and-replace when an
// exact match fails. If a unique match is found (or replaceAll is set), it
// extracts the actual text from the file, adapts new's indentation to match
// the file's style, and performs the replacement. Returns the new content and
// true on success, or ("", false) if no safe match was found.
func normalizedReplace(content, old, new string, replaceAll bool) (string, bool) {
	matches := findNormalizedMatches(content, old)
	if len(matches) == 0 {
		return "", false
	}
	// Matches are whole lines without the trailing newline, so drop it from
	// both strings to avoid inserting an extra blank line.
	if strings.HasSuffix(old, "\n") {
		old = strings.TrimSuffix(old, "\n")
		new = strings.TrimSuffix(new, "\n")
	}
	if !replaceAll && len(matches) > 1 {
		return "", false // Ambiguous; let the model disambiguate.
	}

	contentLines := strings.Split(content, "\n")
	fileUnit := detectIndentUnit(contentLines)

	// Replace in reverse order to preserve line indices.
	result := slices.Clone(contentLines)
	for _, m := range slices.Backward(matches) {
		actual := strings.Join(contentLines[m.startLine:m.endLine+1], "\n")
		adapted := adaptIndentation(actual, old, new, fileUnit)
		adaptedLines := strings.Split(adapted, "\n")
		result = slices.Concat(result[:m.startLine], adaptedLines, result[m.endLine+1:])
	}

	return strings.Join(result, "\n"), true
}

// joinNormalized normalizes each line and joins with newlines.
func joinNormalized(lines []string) string {
	norm := make([]string, len(lines))
	for i, l := range lines {
		norm[i] = normalizeWS(l)
	}
	return strings.Join(norm, "\n")
}

// adaptIndentation moves newStr from where the caller thought oldStr was to
// where the file has it, in the file's indentation (fileUnit). Each line keeps
// its nesting relative to oldStr's first line, so a wrong base or another
// style in oldStr does not flatten what newStr nests.
func adaptIndentation(actualStr, oldStr, newStr, fileUnit string) string {
	if fileUnit == "" {
		return newStr
	}

	actualLines := strings.Split(actualStr, "\n")
	oldLines := strings.Split(oldStr, "\n")
	newLines := strings.Split(newStr, "\n")

	// The caller indented oldStr just as the file does, so newStr is right.
	// Text without indentation says nothing about the caller's style.
	if detectIndentUnit(oldLines) != "" && sameIndentation(actualLines, oldLines) {
		return newStr
	}

	// Indentation that oldStr uses is known from the lines it matched. The
	// first use wins.
	known := make(map[string]string)
	for i, line := range slices.Backward(oldLines) {
		if indent := leadingWS(line); indent != line {
			known[indent] = leadingWS(actualLines[i])
		}
	}

	from, to := firstIndent(oldLines), firstIndent(actualLines)
	step := indentStep(from, slices.Concat(oldLines, newLines))
	if losesLevels(known, step) {
		clear(known)
	}
	// Measure from the level of the first line, not from its alignment.
	align := strings.Repeat(" ", indentWidth(from, step)%step)
	if strings.HasSuffix(from, align) && strings.HasSuffix(to, align) {
		from, to = strings.TrimSuffix(from, align), strings.TrimSuffix(to, align)
	}
	for i, line := range newLines {
		indent := leadingWS(line)
		if indent == line {
			continue
		}
		if matched, ok := known[indent]; ok {
			newLines[i] = matched + line[len(indent):]
			continue
		}
		offset := indentWidth(indent, step) - indentWidth(from, step)
		depth, align := offset/step, offset%step
		if step == tabOnlyStep {
			depth = strings.Count(indent, "\t") - strings.Count(from, "\t")
			align = max(strings.Count(indent, " ")-strings.Count(from, " "), 0)
		} else if align < 0 {
			depth, align = depth-1, align+step
		}
		base := to
		for ; depth < 0 && base != ""; depth++ {
			base = base[:max(len(base)-len(fileUnit), 0)]
		}
		newLines[i] = base + strings.Repeat(fileUnit, max(depth, 0)) + strings.Repeat(" ", align) + line[len(indent):]
	}
	return strings.Join(newLines, "\n")
}

// losesLevels reports whether oldStr nests lines that the file has level, by
// the indentation known maps to the file's. Its levels are then no guide to
// what newStr nests. A first line without indentation is often just cut off,
// so it does not count.
func losesLevels(known map[string]string, step int) bool {
	for outer, outerInFile := range known {
		for inner, innerInFile := range known {
			if outer != "" && indentWidth(inner, step)-indentWidth(outer, step) >= step &&
				len(outerInFile) >= len(innerInFile) {
				return true
			}
		}
	}
	return false
}

// tabOnlyStep is the step for lines that indent with tabs alone. It is wider
// than any alignment, so spaces after the tabs never add up to a level.
const tabOnlyStep = 1 << 10

// indentStep returns how many columns one level takes in lines, which the
// caller wrote around a first line indented by from. Most indents, and most
// distances from that first line, are a multiple of it. Not all are, as some
// lines are aligned to others.
func indentStep(from string, lines []string) int {
	counts := make(map[int]int)
	var widths []int
	add := func(columns int) {
		// A single column is an alignment, as in a block comment.
		if columns = max(columns, -columns); columns > 1 {
			if counts[columns] == 0 {
				widths = append(widths, columns)
			}
			counts[columns]++
		}
	}
	base := 0
	if !strings.Contains(from, "\t") {
		base = len(from)
	}
	for _, line := range lines {
		if indent := leadingWS(line); indent != line && !strings.Contains(indent, "\t") {
			add(len(indent))
			add(len(indent) - base)
		}
	}

	step, most := tabOnlyStep, 0
	// On a tie, the usual widths win over what is likely an alignment.
	for _, width := range slices.Concat([]int{4, 2, 8}, widths) {
		if counts[width] == 0 {
			continue
		}
		multiples := 0
		for columns, count := range counts {
			if columns%width == 0 {
				multiples += count
			}
		}
		if multiples > most {
			step, most = width, multiples
		}
	}
	return step
}

// indentWidth returns the columns indent takes, with a tab as one step.
func indentWidth(indent string, step int) int {
	tabs := strings.Count(indent, "\t")
	return tabs*step + len(indent) - tabs
}

// leadingWS returns the spaces and tabs line starts with.
func leadingWS(line string) string {
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

// firstIndent returns the indentation of the first line that is not blank.
func firstIndent(lines []string) string {
	for _, line := range lines {
		if indent := leadingWS(line); indent != line {
			return indent
		}
	}
	return ""
}

// sameIndentation reports whether the lines of a and b that are not blank
// start with the same whitespace.
func sameIndentation(a, b []string) bool {
	return slices.EqualFunc(a, b, func(x, y string) bool {
		return leadingWS(x) == leadingWS(y) || strings.TrimSpace(x) == "" && strings.TrimSpace(y) == ""
	})
}

// detectIndentUnit returns the indentation unit used by the given lines:
// "\t" for tab-indented files, or a string of N spaces for space-indented
// files. Returns "" if indentation cannot be determined.
func detectIndentUnit(lines []string) string {
	unit := 0
	for _, line := range lines {
		indent := leadingWS(line)
		if indent == "" || indent == line {
			continue
		}
		if strings.Contains(indent, "\t") {
			return "\t"
		}
		// The " * text" of a block comment is aligned, not indented.
		if line[1] == '*' {
			continue
		}
		if unit == 0 || len(indent) < unit {
			unit = len(indent)
		}
	}
	return strings.Repeat(" ", unit)
}

// diagnoseMismatch produces a diagnostic hint when old_string is not found
// in content and normalized matching also failed. It helps models
// self-correct by showing what the file actually contains near the best
// match.
func diagnoseMismatch(content, old string) string {
	contentLines := strings.Split(content, "\n")
	oldLines := strings.Split(old, "\n")

	if len(oldLines) == 0 {
		return ""
	}

	// Strategy 1: whitespace-normalized search.
	if hint := diagnoseWhitespaceMismatch(contentLines, oldLines); hint != "" {
		return hint
	}

	// Strategy 2: line-similarity search.
	if hint := diagnoseBestLineMatch(contentLines, oldLines); hint != "" {
		return hint
	}

	return ""
}

// normalizeWS collapses all whitespace runs to a single space.
func normalizeWS(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// diagnoseWhitespaceMismatch checks whether old matches content after
// whitespace normalization. If so, it reports the actual lines.
func diagnoseWhitespaceMismatch(contentLines, oldLines []string) string {
	matches := findNormalizedMatches(strings.Join(contentLines, "\n"), strings.Join(oldLines, "\n"))
	if len(matches) == 0 {
		return ""
	}
	return formatWhitespaceHint(contentLines, matches[0].startLine, matches[0].endLine)
}

// lineAtOffset returns the line index for a character offset in
// newline-joined lines.
func lineAtOffset(lines []string, offset int) int {
	pos := 0
	for i, line := range lines {
		if pos+len(line) >= offset {
			return i
		}
		pos += len(line) + 1 // +1 for the "\n" join separator.
	}
	return len(lines) - 1
}

func formatWhitespaceHint(contentLines []string, startLine, endLine int) string {
	var b strings.Builder
	b.WriteString("A whitespace-normalized match was found, so the text exists but with different whitespace (tabs vs spaces, or different indentation).\n")
	fmt.Fprintf(&b, "Actual file content (lines %d-%d):\n", startLine+1, endLine+1)
	for i := startLine; i <= endLine && i < len(contentLines); i++ {
		fmt.Fprintf(&b, "%6d|%s\n", i+1, visualizeWS(contentLines[i]))
	}
	b.WriteString("Use the exact whitespace shown above (→ = tab, · = space).")
	return b.String()
}

// diagnoseBestLineMatch finds the window of lines in contentLines that best
// matches oldLines (compared after trimming leading/trailing whitespace).
func diagnoseBestLineMatch(contentLines, oldLines []string) string {
	if len(oldLines) == 0 || len(contentLines) == 0 {
		return ""
	}

	// Trimmed old lines for comparison.
	trimmedOld := make([]string, len(oldLines))
	for i, l := range oldLines {
		trimmedOld[i] = strings.TrimSpace(l)
	}

	// Remove leading/trailing empty lines from the search pattern.
	for len(trimmedOld) > 0 && trimmedOld[0] == "" {
		trimmedOld = trimmedOld[1:]
	}
	for len(trimmedOld) > 0 && trimmedOld[len(trimmedOld)-1] == "" {
		trimmedOld = trimmedOld[:len(trimmedOld)-1]
	}
	if len(trimmedOld) == 0 {
		return ""
	}

	bestScore := 0
	bestStart := -1
	window := len(trimmedOld)

	for start := range len(contentLines) - window + 1 {
		score := 0
		for j := range window {
			candidate := strings.TrimSpace(contentLines[start+j])
			if candidate == trimmedOld[j] {
				score++
			}
		}
		if score > bestScore {
			bestScore = score
			bestStart = start
		}
	}

	// Require at least half the lines to match for a useful hint.
	if bestStart == -1 || bestScore < (window+1)/2 {
		return ""
	}

	endLine := bestStart + window - 1

	// Show a bit of extra context (1 line before and after).
	ctxStart := max(0, bestStart-1)
	ctxEnd := min(len(contentLines)-1, endLine+1)

	var b strings.Builder
	fmt.Fprintf(&b, "No exact match found. Closest match at lines %d-%d (%d/%d lines match after trimming whitespace):\n",
		bestStart+1, endLine+1, bestScore, window)
	for i := ctxStart; i <= ctxEnd; i++ {
		fmt.Fprintf(&b, "%6d|%s\n", i+1, visualizeWS(contentLines[i]))
	}
	b.WriteString("Use the exact text shown above (→ = tab, · = space).")
	return b.String()
}

// visualizeWS replaces tabs and leading spaces with visible markers so
// models can distinguish them. Interior spaces are left as-is to keep
// the output readable.
func visualizeWS(s string) string {
	s = strings.ReplaceAll(s, "\t", "→")
	trimmed := strings.TrimLeft(s, " ")
	leading := len(s) - len(trimmed)
	if leading > 0 {
		s = strings.Repeat("·", leading) + trimmed
	}
	return s
}
