package common

import (
	"bytes"
	"image/color"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/formatters"
	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/xchroma"
)

// SyntaxHighlight applies syntax highlighting to the given source code based
// on the file name and background color. It returns the highlighted code as a
// string, or the source as it is along with the error if that fails.
func SyntaxHighlight(st *styles.Styles, source, fileName string, bg color.Color) (string, error) {
	// Determine the language lexer to use. The filename match is memoized
	// (and already coalesced) since it is expensive and stable per name.
	l := xchroma.MatchLexer(fileName)
	if l == nil {
		l = lexers.Analyse(source)
	}
	if l == nil {
		l = lexers.Fallback
	}
	return syntaxHighlight(st, source, l, bg)
}

// SyntaxHighlightLexerName applies syntax highlighting using the lexer
// registered under the given language name. It falls back to the fallback
// lexer when the name is unknown, so callers can safely request languages
// like "bash" without checking for availability.
func SyntaxHighlightLexerName(st *styles.Styles, source, lexerName string, bg color.Color) (string, error) {
	l := lexers.Get(lexerName)
	if l == nil {
		l = lexers.Fallback
	}
	return syntaxHighlight(st, source, l, bg)
}

// syntaxHighlight formats the given source using the provided lexer and the
// memoized Chroma style for the theme and background.
func syntaxHighlight(st *styles.Styles, source string, l chroma.Lexer, bg color.Color) (string, error) {
	// Get the formatter
	f := formatters.Get("terminal16m")
	if f == nil {
		f = formatters.Fallback
	}

	// Memoized: building the style per call is expensive and only depends
	// on the theme and background.
	s := ChromaStyle(st, bg)

	// Tokenize and format
	it, err := l.Tokenise(source)
	if err != nil {
		return source, err
	}

	var buf bytes.Buffer
	if err := f.Format(&buf, s, it); err != nil {
		// The lexer can give up partway, and the rest would be missing.
		return source, err
	}
	return buf.String(), nil
}
