package shellconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

func TestWidgetAdd(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "clock.sh")
	data, err := LoadShellConfig(t.Context(), path, []byte(`widget add clock \
  --slot above-prompt \
  --align right \
  --color "#ff6ac1" \
  --command 'date +%H:%M' \
  --every " 30s " \
  --timeout 5 \
  --env TZ UTC \
  --disabled false`), nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"widgets":{"clock":{
		"slot":"above-prompt",
		"align":"right",
		"color":"#ff6ac1",
		"command":"date +%H:%M",
		"every":"30s",
		"timeout":5,
		"env":{"TZ":"UTC"},
		"disabled":false,
		"source":`+quote(path)+`}}}`, string(data))
}

func TestWidgetFrames(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `widget frame heart --duration 150ms <<'EOF'
  _ _
 ( V )
  \ /
   V
EOF
widget frame heart --color red --text '<3'
widget frame heart --text ''
widget add heart --align center`)
	heart := result["widgets"].(map[string]any)["heart"].(map[string]any)
	require.Equal(t, []any{
		map[string]any{"text": "  _ _\n ( V )\n  \\ /\n   V", "duration": "150ms"},
		map[string]any{"text": "<3", "color": "red"},
		map[string]any{"text": ""},
	}, heart["frames"])
	require.Equal(t, "center", heart["align"])
	require.NotContains(t, heart, "source", "frames run nothing, so they claim no source")
}

func TestWidgetFrameStripsOneNewline(t *testing.T) {
	t.Parallel()

	for script, want := range map[string]string{
		`printf ' a\nb\n' | widget frame w`:    " a\nb",
		`printf 'a\r\nb\r\n' | widget frame w`: "a\r\nb",
		`printf 'a\n\n' | widget frame w`:      "a\n",
		`printf ' a ' | widget frame w`:        " a ",
		`printf '\n' | widget frame w`:         "",
		`widget frame w <<< "  x"`:             "  x",
		`widget frame w --text $'a\n'`:         "a\n",
	} {
		t.Run(script, func(t *testing.T) {
			t.Parallel()
			result := loadScript(t, script)
			frames := result["widgets"].(map[string]any)["w"].(map[string]any)["frames"].([]any)
			require.Equal(t, want, frames[0].(map[string]any)["text"])
		})
	}
}

func TestWidgetFrameNeedsText(t *testing.T) {
	t.Parallel()

	for _, script := range []string{
		`widget frame w`,
		`widget frame w --duration 1s`,
		`printf '' | widget frame w`,
	} {
		err := loadScriptErr(t, script)
		require.ErrorContains(t, err, "widget frame: give the frame's text with --text or on stdin", script)
	}
}

func TestWidgetRejectsBadFlags(t *testing.T) {
	t.Parallel()

	for script, want := range map[string]string{
		`widget add w --bogus x`:                  "widget add: unknown flag --bogus",
		`widget frame w --bogus x`:                "widget frame: unknown flag --bogus",
		`widget add w --slot sidebar`:             "widget add: --slot must be one of: above-prompt",
		`widget add w --align middle`:             "widget add: --align must be one of: left, center, right",
		`widget add w --every 5`:                  `widget: --every expects a duration like 30s or 5m, got "5"`,
		`widget frame w --duration soon --text x`: `widget: --duration expects a duration like 30s or 5m, got "soon"`,
		`widget add w --timeout soon`:             `widget: --timeout expects an integer, got "soon"`,
		`widget frame w --text`:                   "widget: --text requires a value",
		`widget show w`:                           `widget: unknown subcommand "show" (expected add, frame, or remove)`,
		`widget add`:                              "usage: widget add <name>",
	} {
		require.ErrorContains(t, loadScriptErr(t, script), want, script)
	}
}

func TestWidgetEveryCanBeCleared(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `widget add w --command date --every 5s
widget add w --every ""`)
	w := result["widgets"].(map[string]any)["w"].(map[string]any)
	require.Equal(t, "", w["every"])
}

func TestWidgetAddPartialDoesNotClaimSource(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `widget add w --color red --every 5s --disabled true`)
	w := result["widgets"].(map[string]any)["w"].(map[string]any)
	require.NotContains(t, w, "source", "an override that sets no command must not redirect CRUSH_PLUGIN_FILE")
}

func TestWidgetRemove(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `widget add a --command date
widget frame b --text b
widget rm a
widget frame c --text c
widget remove c`)
	widgets := result["widgets"].(map[string]any)
	require.NotContains(t, widgets, "a")
	require.NotContains(t, widgets, "c")
	require.Contains(t, widgets, "b")
}

// TestPluginBuiltinsAreNoOpsOutsideConfig keeps the plugin builtins inert in
// the bash tool, where there is no config to write: they take no flags and
// leave stdin to the commands after them.
func TestPluginBuiltinsAreNoOpsOutsideConfig(t *testing.T) {
	t.Parallel()

	var stdout strings.Builder
	err := shell.Run(t.Context(), shell.RunOptions{
		Command: `set -e
widget frame w
widget add w --bogus
schedule add s --cron nonsense
palette add p --bogus
read -r line
printf %s "$line"`,
		Cwd:    t.TempDir(),
		Env:    os.Environ(),
		Stdin:  strings.NewReader("still here\n"),
		Stdout: &stdout,
	})
	require.NoError(t, err)
	require.Equal(t, "still here", stdout.String())
}
