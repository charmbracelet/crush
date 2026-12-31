package common

import (
	"iter"
	"testing"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

// failingLexer gives up after its first token, as Chroma does when a pattern
// takes too long.
type failingLexer struct{ chroma.Lexer }

func (failingLexer) Tokenise(string, ...chroma.TokeniseOption) (iter.Seq[chroma.Token], error) {
	return func(yield func(chroma.Token) bool) {
		yield(chroma.Token{Type: chroma.Text, Value: "first\n"})
		panic("took too long")
	}, nil
}

func TestSyntaxHighlightKeepsTheSourceWhenItFails(t *testing.T) {
	t.Parallel()
	const source = "first\nsecond\n"
	sty := styles.CharmtonePantera()
	got, err := syntaxHighlight(&sty, source, failingLexer{lexers.Fallback}, nil)
	require.Error(t, err)
	require.Equal(t, source, got)
}
