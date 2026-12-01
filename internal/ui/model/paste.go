package model

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf16"

	"charm.land/bubbles/v2/textarea"
)

// Large pastes are collapsed into a label so the composer stays readable.
// Anything with at least this many lines, or this many UTF-16 units, becomes
// a label backed by the stored text.
const (
	pasteLineThreshold = 3
	pasteUnitThreshold = 150
)

// pastedBlock is one collapsed paste. label is what the composer shows and
// text is what gets substituted back in on send, copy, or external-editor
// export. start is the byte offset where the label was inserted, used to
// recover the order of identical labels.
type pastedBlock struct {
	label string
	text  string
	start int
}

// pasteStore keeps collapsed pastes in insertion order.
type pasteStore struct {
	blocks []pastedBlock
}

// reset drops every collapsed paste.
func (p *pasteStore) reset() {
	p.blocks = nil
}

// add records a collapsed paste inserted at start.
func (p *pasteStore) add(label, text string, start int) {
	p.blocks = append(p.blocks, pastedBlock{label: label, text: text, start: start})
}

// removeAt drops the block at i, used after a label is expanded in place.
func (p *pasteStore) removeAt(i int) {
	if i < 0 || i >= len(p.blocks) {
		return
	}
	p.blocks = append(p.blocks[:i], p.blocks[i+1:]...)
}

// locatedPaste is a label found in a block of text.
type locatedPaste struct {
	index      int
	start, end int
	text       string
}

// locate finds each known label in text, in the order the labels were
// inserted. Identical labels are matched left to right, mirroring OpenCode's
// paste-placeholder expansion.
func (p *pasteStore) locate(text string) []locatedPaste {
	if len(p.blocks) == 0 {
		return nil
	}
	order := make([]int, len(p.blocks))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return p.blocks[order[a]].start < p.blocks[order[b]].start
	})

	var out []locatedPaste
	cursor := 0
	for _, i := range order {
		block := p.blocks[i]
		if block.label == "" {
			continue
		}
		idx := strings.Index(text[cursor:], block.label)
		if idx < 0 {
			continue
		}
		start := cursor + idx
		end := start + len(block.label)
		out = append(out, locatedPaste{index: i, start: start, end: end, text: block.text})
		cursor = end
	}
	return out
}

// expand replaces every label in text with its pasted text.
func (p *pasteStore) expand(text string) string {
	locs := p.locate(text)
	if len(locs) == 0 {
		return text
	}
	var b strings.Builder
	cursor := 0
	for _, l := range locs {
		b.WriteString(text[cursor:l.start])
		b.WriteString(l.text)
		cursor = l.end
	}
	b.WriteString(text[cursor:])
	return b.String()
}

// expandRange expands the labels fully contained in text[selStart:selEnd],
// returning the text a copy of that selection should yield.
func (p *pasteStore) expandRange(text string, selStart, selEnd int) string {
	selStart = max(0, min(selStart, len(text)))
	selEnd = max(0, min(selEnd, len(text)))
	if selStart >= selEnd {
		return ""
	}
	var b strings.Builder
	cursor := selStart
	for _, l := range p.locate(text) {
		if l.start < selStart || l.end > selEnd {
			continue
		}
		b.WriteString(text[cursor:l.start])
		b.WriteString(l.text)
		cursor = l.end
	}
	b.WriteString(text[cursor:selEnd])
	return b.String()
}

// pasteLabel returns the collapsed label for text when it is large enough to
// fold, and whether it should be collapsed at all.
func pasteLabel(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}
	lines := strings.Count(trimmed, "\n") + 1
	if lines < pasteLineThreshold && utf16Length(trimmed) <= pasteUnitThreshold {
		return "", false
	}
	return fmt.Sprintf("[Pasted ~%d lines]", lines), true
}

// utf16Length counts UTF-16 code units, matching OpenCode's paste threshold.
func utf16Length(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// textareaCursorOffset returns the byte offset of the textarea cursor in its
// value.
func textareaCursorOffset(ta textarea.Model) int {
	return textareaPositionOffset(ta.Value(), ta.Line(), ta.Column())
}

// textareaPositionOffset converts a textarea (row, column) position, where
// column counts runes, into a byte offset in value.
func textareaPositionOffset(value string, row, col int) int {
	lines := strings.Split(value, "\n")
	row = max(0, min(row, len(lines)-1))
	offset := 0
	for i := range row {
		offset += len(lines[i]) + 1
	}
	return offset + runeIndexToByte(lines[row], col)
}

// runeIndexToByte returns the byte index of the n-th rune in s, clamped to
// the end of the string.
func runeIndexToByte(s string, n int) int {
	if n <= 0 {
		return 0
	}
	count := 0
	for i := range s {
		if count == n {
			return i
		}
		count++
	}
	return len(s)
}
