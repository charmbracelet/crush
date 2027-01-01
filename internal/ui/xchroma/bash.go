package xchroma

import (
	"strings"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
)

// heredoc matches up to the line that holds only the delimiter, or to the end
// of a command that is still streaming in. Tabs may already be spaces here.
const heredoc = `<<` + notAShift + `(-)?[ \t]*(['"])?\\?((?(2)[^'"\n]+|\w[^\s'"\\;&|<>()\]]*))(?(2)\2)(?=[\s;&|<>()\x60])(?:.*\n)+?(?:(?(1)[ \t]*)\3(?=[)\x60]|$)|.*\z)`

// notAShift fails before a "))" on the same line that was open already, as in
// ((1 << n)).
const notAShift = `(?!(?:[^()\n]|\((?:[^()\n]|\([^()\n]*\))*\)|\)(?!\)))*\)\))`

// shift matches << in arithmetic, which can go on over several lines. Chroma
// can miss the end of arithmetic, so other uses of << are left to heredoc.
const shift = `<<(?=.*\)\)|[^()]*\)\))`

// Chroma ends a heredoc at the first place its delimiter's letters appear,
// even inside a word, and then colors the rest of the script wrong.
// Remove this once a Chroma release passes these tests without it.
func init() {
	bash := lexers.Get("bash").(*chroma.RegexLexer)
	lexers.Register(chroma.MustNewLexer(bash.Config(), func() chroma.Rules {
		rules, err := bash.Rules()
		if err != nil {
			panic(err)
		}
		rules = rules.Clone()
		for i, rule := range rules["basic"] {
			if strings.HasPrefix(rule.Pattern, "<<-?") {
				rules["basic"][i].Pattern = heredoc
			}
		}
		rules["math"] = append([]chroma.Rule{{Pattern: shift, Type: chroma.Operator}}, rules["math"]...)
		return rules
	}).SetAnalyser(bash.AnalyseText))
}
