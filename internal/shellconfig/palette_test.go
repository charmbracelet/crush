package shellconfig

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPaletteAdd(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "review.sh")
	data, err := LoadShellConfig(t.Context(), path, []byte(`palette add review \
  --title "Review a PR" \
  --description "Ask the agent to review a pull request" \
  --command 'gh pr diff "$number" > /dev/null' \
  --prompt 'Review PR $number, focusing on $focus' \
  --param number "PR number" \
  --param focus "What to focus on" \
  --required number \
  --timeout 30 \
  --env GH_REPO charmbracelet/crush \
  --disabled false`), nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"palette_commands":{"review":{
		"title":"Review a PR",
		"description":"Ask the agent to review a pull request",
		"command":"gh pr diff \"$number\" > /dev/null",
		"prompt":"Review PR $number, focusing on $focus",
		"params":{"number":"PR number","focus":"What to focus on"},
		"required":["number"],
		"timeout":30,
		"env":{"GH_REPO":"charmbracelet/crush"},
		"disabled":false,
		"source":`+quote(path)+`,
		"prompt_source":`+quote(path)+`}}}`, string(data))
}

func TestPaletteAddRecordsSourcesForWhatItSets(t *testing.T) {
	t.Parallel()

	for script, want := range map[string][]string{
		`palette add p --title T --description D --param a A --required a`: nil,
		`palette add p --prompt hi`:                                        {"prompt_source"},
		`palette add p --command date`:                                     {"source"},
		`palette add p --command date --prompt hi`:                         {"source", "prompt_source"},
	} {
		p := loadScript(t, script)["palette_commands"].(map[string]any)["p"].(map[string]any)
		require.Equal(t, want, sourceKeys(p), script)
	}
}

func TestPaletteRejectsBadFlags(t *testing.T) {
	t.Parallel()

	for script, want := range map[string]string{
		`palette add p --bogus x`:    "palette add: unknown flag --bogus",
		`palette add p --param name`: "palette: --param requires a key and value",
		`palette add p --timeout x`:  `palette: --timeout expects an integer, got "x"`,
		`palette run p`:              `palette: unknown subcommand "run" (expected add or remove)`,
		`palette add`:                "usage: palette add <name>",
		`palette remove`:             "usage: palette remove <name>",
	} {
		require.ErrorContains(t, loadScriptErr(t, script), want, script)
	}
}

func TestPaletteRemove(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `palette add a --prompt a
palette add b --prompt b
palette rm a`)
	commands := result["palette_commands"].(map[string]any)
	require.NotContains(t, commands, "a")
	require.Contains(t, commands, "b")
}
