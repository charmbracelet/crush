package chat

import (
	"strings"

	"charm.land/glamour/v2"
)

// openFenceTail is how much of an open code block a flush re-renders before
// the lines above it are settled.
const openFenceTail = 2 << 10

// openFence caches the settled lines of a code block that is still streaming
// in. A settled chunk is highlighted on its own, so a comment or string
// spanning two chunks can be miscolored until the block closes and is
// rendered whole again.
type openFence struct {
	// opener is the line that opened the block; it reopens the block for
	// each later chunk.
	opener string
	// text continues stablePrefix and ends at a line break in the block.
	text   string
	render string
	shape  lineShape
}

// renderOpenFence renders trail, the text after stablePrefix, when it ends
// inside a long code block. It reports false when trail does not, and the
// caller must then render trail whole.
func (s *streamingMarkdown) renderOpenFence(trail string, renderer *glamour.TermRenderer) (string, bool) {
	rest, extends := strings.CutPrefix(trail, s.fence.text)
	bodyStart := 0
	if s.fence.text == "" {
		s.fence.opener, bodyStart = findOpenFence(trail)
		extends = bodyStart > 0 && len(trail) > openFenceTail
	} else if extends {
		extends = countFenceLines(rest) == 0
	}
	if !extends {
		s.fence = openFence{}
		return "", false
	}

	if len(rest) > openFenceTail {
		if cut := openFenceCut(rest, bodyStart, strings.Trim(s.fence.opener, "`~ ") == ""); cut > 0 {
			chunk, ok := s.renderFenceChunk(rest[:cut], renderer)
			if !ok {
				return "", false
			}
			// The last line is the margin of the line that comes next.
			chunk = chunk[:strings.LastIndexByte(chunk, '\n')+1]
			s.fence.text += rest[:cut]
			s.fence.render += chunk
			s.fence.shape = s.fence.shape.join(shapeOf(chunk))
			rest = rest[cut:]
		}
	}
	tail, ok := s.renderFenceChunk(rest, renderer)
	if !ok {
		return "", false
	}
	s.lastLines = s.prefixShape.join(s.fence.shape).join(shapeOf(tail)).lines()
	return strings.TrimSuffix(s.stablePrefixRender+s.fence.render+tail, "\n"), true
}

// renderFenceChunk renders the next chunk of the open block, reopening the
// block unless the chunk carries the opener itself.
func (s *streamingMarkdown) renderFenceChunk(chunk string, renderer *glamour.TermRenderer) (string, bool) {
	if s.fence.text == "" {
		return s.renderPiece(chunk, renderer)
	}
	out, err := renderer.Render(markdownSentinel + s.fence.opener + "\n" + chunk)
	// The first line is the separator above the reopened block.
	_, out, _ = strings.Cut(out, "\n")
	return out, err == nil
}

// findOpenFence returns the line opening the code block text ends in and the
// offset of the block's first line, or 0 when text is not known to end in
// one. Only an unindented opener that is the sole fence line counts, since
// anything else may be nested or already closed.
func findOpenFence(text string) (opener string, bodyStart int) {
	offset := 0
	for line := range splitLines(text) {
		next := offset + len(line) + 1
		if isFenceLine(line) {
			if bodyStart > 0 || line[0] == ' ' || deltaHasHTMLorRef(text[:offset]) {
				return "", 0
			}
			opener, bodyStart = line, next
		}
		offset = next
	}
	return opener, bodyStart
}

// openFenceCut returns where to settle code: after the last blank line
// followed by an unindented one, where a comment or string is least likely
// to be open. Plain text, which has no colors to get wrong, may be settled at
// any line break. It returns 0 when there is no such place past after.
func openFenceCut(code string, after int, plain bool) int {
	for p := blankLineBefore(code, len(code)); p > after; p = blankLineBefore(code, p-1) {
		if p < len(code) && code[p] != ' ' && code[p] != '\t' {
			return p
		}
	}
	if p := newlineBefore(code, len(code)-1); plain && p > after {
		return p
	}
	return 0
}
