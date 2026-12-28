package shellconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlugin(t *testing.T) {
	t.Parallel()
	for script, want := range map[string]string{
		`plugin set hello greeting "Yo there"`: `{"settings": {"greeting": "Yo there"}, "text": {"greeting": "Yo there"}}`,
		`plugin set hello loud`:                `{"settings": {"loud": true}, "text": {"loud": "true"}}`,
		`plugin set hello times 3`:             `{"settings": {"times": 3}, "text": {"times": "3"}}`,
		`plugin set hello paths '["a", "b"]'`:  `{"settings": {"paths": ["a", "b"]}, "text": {"paths": "[\"a\", \"b\"]"}}`,
		`plugin set hello times 3
		 plugin set hello times 4
		 plugin set hello name ""`: `{"settings": {"times": 4, "name": ""}, "text": {"times": "4", "name": ""}}`,
		`plugin disable hello`: `{"disabled": true}`,
		`plugin disable hello
		 plugin enable hello`: `{"disabled": false}`,
		`plugin set hello times 3
		 plugin disable hello`: `{"settings": {"times": 3}, "text": {"times": "3"}, "disabled": true}`,
	} {
		got, err := LoadShellConfig(t.Context(), "crushrc", []byte(script), nil)
		require.NoError(t, err, script)
		require.JSONEq(t, `{"plugins": {"hello": `+want+`}}`, string(got), script)
	}
}

func TestPluginUsage(t *testing.T) {
	t.Parallel()
	for script, want := range map[string]string{
		`plugin`:                     "usage: plugin set",
		`plugin hello`:               `unknown subcommand "hello" (expected set, disable, or enable)`,
		`plugin set`:                 "usage: plugin set <name> <setting> [value]",
		`plugin set hello`:           "usage: plugin set <name> <setting> [value]",
		`plugin set hello a b c`:     "usage: plugin set <name> <setting> [value]",
		`plugin disable`:             "usage: plugin disable <name>",
		`plugin enable hello please`: "usage: plugin enable <name>",
	} {
		_, err := LoadShellConfig(t.Context(), "crushrc", []byte(script), nil)
		require.ErrorContains(t, err, want, script)
	}
}
