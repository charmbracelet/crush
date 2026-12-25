package xchroma

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// heredoc matches up to the line that holds only the delimiter, or to the end
// of a command that is still streaming in. Tabs may already be spaces here.
const heredoc = `<<(?!.*\)\))(-)?[ \t]*(['"])?\\?((?(2)[^'"\n]+|\w[^\s'"\\;&|<>()]*))(?(2)\2)(?=[\s;&|<>()])(?:.*\n)+?(?:(?(1)[ \t]*)\3(?=\)|$)|.*\z)`

// Chroma ends a heredoc at the first place its delimiter's letters appear,
// even inside a word, and then colors the rest of the script wrong.
// Remove this once Crush is on Chroma v3 and its rule passes these tests.
func init() {
	bash := lexers.Get("bash").(*chroma.RegexLexer)
	lexers.Register(chroma.MustNewLexer(bash.Config(), func() chroma.Rules {
		rules := bash.MustRules().Clone()
		for i, rule := range rules["basic"] {
			if strings.HasPrefix(rule.Pattern, "<<-?") {
				rules["basic"][i].Pattern = heredoc
			}
		}
		return rules
	}).SetAnalyser(bash.AnalyseText))
}
