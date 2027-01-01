package diffview

import (
	"image/color"
	"iter"
	"testing"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/alecthomas/chroma/v3/styles"
	"github.com/stretchr/testify/require"
)

// failingLexer gives up on every text, as Chroma does when a pattern takes too
// long, and counts how often it was asked.
type failingLexer struct {
	chroma.Lexer
	calls int
}

func (l *failingLexer) Tokenise(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error) {
	l.calls++
	return func(func(chroma.Token) bool) { panic("took too long") }, nil
}

func TestControlCharactersStayVisibleWithoutColors(t *testing.T) {
	t.Parallel()
	lexer := &failingLexer{Lexer: lexers.Fallback}
	dv := New().ChromaStyle(styles.Get("charm"))
	dv.cachedLexer = lexer

	for range 2 {
		require.Equal(t, "␛]52;c;aGk=␇ ␍echo", dv.hightlightCode("\x1b]52;c;aGk=\a \recho", color.Black))
	}
	require.Equal(t, 1, lexer.calls, "a failure is tried again")
}
