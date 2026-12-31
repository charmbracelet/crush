package tools

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

// TODO: upstream to charmbracelet/x/ansi.

// stringWidth is ansi.StringWidth without segmenting runs of ASCII: a
// printable ASCII byte followed by another ASCII byte is a cluster of its
// own, one cell wide.
func stringWidth(s string) int {
	width := 0
	pstate := parser.GroundState
	for i := 0; i < len(s); i++ {
		state, action := parser.Table.Transition(pstate, s[i])
		if action == parser.PrintAction && (i+1 == len(s) || s[i+1] < utf8.RuneSelf) {
			width++
			pstate = parser.GroundState
			continue
		}
		if action == parser.PrintAction || state == parser.Utf8State {
			cluster, w := ansi.FirstGraphemeCluster(s[i:], ansi.GraphemeWidth)
			width += w
			i += len(cluster) - 1
			pstate = parser.GroundState
			continue
		}
		pstate = state
	}
	return width
}

// truncateHead is ansi.Truncate(s, length, "") for s known to be wider
// than length, which spares it measuring all of s first. For plain s it
// stops at the cut, past which ansi.Truncate keeps only escape sequences.
func truncateHead(s string, length int, plain bool) string {
	var buf strings.Builder
	curWidth := 0
	ignoring := false
	pstate := parser.GroundState
	for i := 0; i < len(s) && (!ignoring || !plain); {
		state, action := parser.Table.Transition(pstate, s[i])
		if state == parser.Utf8State {
			cluster, width := ansi.FirstGraphemeCluster(s[i:], ansi.GraphemeWidth)
			i += len(cluster)
			curWidth += width
			if ignoring {
				continue
			}
			if curWidth > length {
				ignoring = true
				continue
			}
			buf.WriteString(cluster)
			pstate = parser.GroundState
			continue
		}

		switch action {
		case parser.PrintAction:
			if curWidth >= length {
				ignoring = true
			}
			if ignoring {
				i++
				continue
			}
			curWidth++
			fallthrough
		case parser.ExecuteAction:
			if ignoring {
				i++
				continue
			}
			fallthrough
		default:
			buf.WriteByte(s[i])
			i++
		}
		pstate = state
		if curWidth > length {
			ignoring = true
		}
	}
	return buf.String()
}
