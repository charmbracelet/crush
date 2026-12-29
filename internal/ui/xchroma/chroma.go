package xchroma

import (
	"fmt"
	"image/color"
	"io"
	"iter"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
)

// Highlighting runs while the UI draws, and code that is still streaming in can
// have patterns that never finish. Chroma waits two seconds for each by default.
func init() {
	chroma.MatchTimeout = 250 * time.Millisecond
}

// lexers.Match glob-matches the filename against every registered lexer's
// patterns, which is surprisingly expensive (hundreds of filepath.Match
// calls per lookup). The result for a given filename is stable, so we
// memoize it. This dominated resize cost in large, code-heavy sessions
// where every diff and code view re-matched on each frame.
var (
	lexerCacheMu sync.RWMutex
	lexerCache   = map[string]chroma.Lexer{}
)

// MatchLexer returns the chroma lexer for the given filename, coalesced and
// memoized. It returns nil when no lexer matches (callers can fall back to
// content analysis). The returned lexer is safe to reuse across calls.
func MatchLexer(fileName string) chroma.Lexer {
	lexerCacheMu.RLock()
	l, ok := lexerCache[fileName]
	lexerCacheMu.RUnlock()
	if ok {
		return l
	}

	l = lexers.Match(fileName)
	if l != nil {
		l = chroma.Coalesce(l)
	}

	lexerCacheMu.Lock()
	lexerCache[fileName] = l
	lexerCacheMu.Unlock()
	return l
}

// Formatter is func that returns a custom formatter for Chroma that uses
// Lip Gloss for foreground styling, while keeping a forced background color.
func Formatter(bgColor color.Color, processValue func(string) string) chroma.Formatter {
	return chroma.FormatterFunc(func(w io.Writer, style *chroma.Style, it iter.Seq[chroma.Token]) error {
		for token := range it {
			value := token.Value
			if processValue != nil {
				value = processValue(value)
			}

			entry := style.Get(token.Type)
			if entry.IsZero() {
				if _, err := fmt.Fprint(w, value); err != nil {
					return err
				}
				continue
			}

			s := lipgloss.NewStyle().
				Background(bgColor)

			if entry.Bold == chroma.Yes {
				s = s.Bold(true)
			}
			if entry.Underline == chroma.Yes {
				s = s.Underline(true)
			}
			if entry.Italic == chroma.Yes {
				s = s.Italic(true)
			}
			if entry.Colour.IsSet() {
				s = s.Foreground(lipgloss.Color(entry.Colour.String()))
			}

			if _, err := fmt.Fprint(w, renderLines(s, value)); err != nil {
				return err
			}
		}
		return nil
	})
}

// renderLines styles each line of value separately, joining them with plain
// newlines. Tokens may contain trailing or embedded newlines (e.g. Chroma's
// CommentSingle includes the line terminator), and rendering a multi-line
// string through Lip Gloss makes it equalize line widths, padding the line
// after a comment with stray spaces and corrupting its indentation.
func renderLines(s lipgloss.Style, value string) string {
	if !strings.Contains(value, "\n") {
		return s.Render(value)
	}
	lines := strings.Split(value, "\n")
	for i, line := range lines {
		lines[i] = s.Render(line)
	}
	return strings.Join(lines, "\n")
}
