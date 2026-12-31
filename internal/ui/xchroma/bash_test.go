package xchroma

import (
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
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
				it, err := lexer.Tokenise("cat " + doc + "\necho 'a' | tail")
				require.NoError(t, err)
				tokens := slices.Collect(it)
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
	for _, shift := range []string{
		"echo $((1 << n))", "x=$((\n  1 << n\n))", "echo $((1 << (n)))", "((x = 1 << n))",
		"for ((i = 1 << n; i; i--)); do :; done", "echo $[1<<n]",
	} {
		it, err := lexers.Get("bash").Tokenise(shift + "\necho 2\nn\necho 'a'\n")
		require.NoError(t, err)
		tokens := slices.Collect(it)
		require.Contains(t, tokens, chroma.Token{Type: chroma.LiteralStringSingle, Value: "'a'"}, shift)
		for _, token := range tokens {
			require.NotEqual(t, chroma.LiteralString, token.Type, shift)
		}
	}
}

func TestBashHeredocEnds(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]string{
		"still streaming in":                          "cat <<EOF\nit's not",
		"before a backtick":                           "x=`cat <<EOF\nit's\nEOF`\necho 'a'",
		"nested parentheses":                          "cat <<EOF > $(dirname $(pwd))/x\nit's\nEOF\necho 'a'",
		"comment with )) ":                            "cat <<EOF # note (see (a))\nit's\nEOF\necho 'a'",
		"after a subshell that looks like arithmetic": "x=$((git describe || echo v0) 2>/dev/null)\ncat <<EOF\nit's\nEOF\necho 'a'",
		"before a subshell's":                         "x=$(cat <<EOF\nit's\nEOF)\necho 'a'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			it, err := lexers.Get("bash").Tokenise(script)
			require.NoError(t, err)
			tokens := slices.Collect(it)
			for _, token := range tokens {
				require.NotEqual(t, chroma.Error, token.Type, token.Value)
			}
			if strings.Contains(script, "'a'") {
				require.Contains(t, tokens, chroma.Token{Type: chroma.LiteralStringSingle, Value: "'a'"})
			}
		})
	}
}

func TestBashIsDetectedByShebang(t *testing.T) {
	t.Parallel()
	require.Same(t, lexers.Get("bash"), lexers.Analyse("#!/usr/bin/env bash\necho hi\n"))
}
