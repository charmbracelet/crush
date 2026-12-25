package xchroma

import (
	"testing"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/stretchr/testify/require"
)

func TestBashHeredoc(t *testing.T) {
	t.Parallel()
	for name, doc := range map[string]string{
		"delimiter inside a word": "<<'E'\ns=open('README.md').read()\nE",
		"delimiter as a word":     "<<EOF\nit's not EOF yet\nEOF",
		"double quoted":           "<<\"END\"\nit's\nEND",
		"escaped":                 "<<\\END\nit's\nEND",
		"indented":                "<<-END\n\tit's\n\tEND",
		"empty":                   "<<END\nEND",
		"indented with spaces":    "<<-END\n    it's\n    END",
		"delimiter with spaces":   "<<'END OF FILE'\nit's\nEND OF FILE",
		"numeric delimiter":       "<<123\nit's\n123",
		"only <<- strips tabs":    "<<END\n\tEND\nit's\nEND",
		"punctuated delimiter":    "<<END-1.x\nit's\nEND\nEND-1.x",
		"more on the first line":  "<<END | sort\nit's\nEND",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, lexer := range []chroma.Lexer{lexers.Get("bash"), MatchLexer("script.sh")} {
				it, err := lexer.Tokenise(nil, "cat "+doc+"\necho 'a' | tail")
				require.NoError(t, err)
				tokens := it.Tokens()
				require.Contains(t, tokens, chroma.Token{Type: chroma.LiteralString, Value: doc})
				require.Contains(t, tokens, chroma.Token{Type: chroma.LiteralStringSingle, Value: "'a'"})
				for _, token := range tokens {
					require.NotEqual(t, chroma.Error, token.Type, token.Value)
				}
			}
		})
	}
}

func TestBashShiftIsNotAHeredoc(t *testing.T) {
	t.Parallel()
	it, err := lexers.Get("bash").Tokenise(nil, "echo $((1 << n))\necho 2\nn\n")
	require.NoError(t, err)
	for _, token := range it.Tokens() {
		require.NotEqual(t, chroma.LiteralString, token.Type, token.Value)
	}
}

func TestBashHeredocEnds(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]string{
		"still streaming in":  "cat <<EOF\nit's not",
		"before a subshell's": "x=$(cat <<EOF\nit's\nEOF)\necho 'a'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			it, err := lexers.Get("bash").Tokenise(nil, script)
			require.NoError(t, err)
			for _, token := range it.Tokens() {
				require.NotEqual(t, chroma.Error, token.Type, token.Value)
			}
		})
	}
}

func TestBashIsDetectedByShebang(t *testing.T) {
	t.Parallel()
	require.Same(t, lexers.Get("bash"), lexers.Analyse("#!/usr/bin/env bash\necho hi\n"))
}
