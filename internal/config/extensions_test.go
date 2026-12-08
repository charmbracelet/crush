package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestPluginAddsExtensions is the TUI half of the plugin system: a script
// hands Crush a widget, a scheduled job, and a palette command.
func TestPluginAddsExtensions(t *testing.T) {
	isolateConfig(t)
	workDir := t.TempDir()
	writePlugin(t, workDir, "team.sh", `widget add heart --align right --color "#ff6ac1" --command 'date +%H:%M' --every 30s --timeout 5 --env TZ UTC
widget frame heart --duration 150ms --text '<3'
widget frame heart --color red <<'EOF'
 <3
<3
EOF
schedule add standup --cron "0 9 * * 1-5" --prompt 'Summarize $(git log --oneline -5)' --timeout 120
palette add review --title "Review a PR" --description "Ask for a review" --command 'gh pr diff "$number"' --prompt 'Review PR $number' --param number "PR number" --param focus "What to focus on" --required number`)

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	cfg := store.Config()
	source := filepath.Join(workDir, ".crush", "plugins", "team.sh")

	require.Equal(t, config.WidgetConfig{
		Align: config.WidgetAlignRight,
		Color: "#ff6ac1",
		Frames: []config.WidgetFrame{
			{Text: "<3", Duration: "150ms"},
			{Text: " <3\n<3", Color: "red"},
		},
		Command: "date +%H:%M",
		Every:   "30s",
		Timeout: 5,
		Env:     map[string]string{"TZ": "UTC"},
		Source:  source,
	}, cfg.Widgets["heart"])
	require.Equal(t, config.ScheduleConfig{
		Cron:         "0 9 * * 1-5",
		Prompt:       "Summarize $(git log --oneline -5)",
		Timeout:      120,
		PromptSource: source,
	}, cfg.Schedules["standup"])
	require.Equal(t, config.PaletteCommandConfig{
		Title:        "Review a PR",
		Description:  "Ask for a review",
		Command:      `gh pr diff "$number"`,
		Prompt:       "Review PR $number",
		Params:       map[string]string{"number": "PR number", "focus": "What to focus on"},
		Required:     []string{"number"},
		Source:       source,
		PromptSource: source,
	}, cfg.PaletteCommands["review"])
}

// TestWidgetBuiltinAcceptsEverySlotAndAlignment keeps the widget builtin in
// step with the config: the builtin cannot import config, so it lists the
// slots and alignments again.
func TestWidgetBuiltinAcceptsEverySlotAndAlignment(t *testing.T) {
	isolateConfig(t)
	workDir := t.TempDir()
	var script strings.Builder
	for _, slot := range config.WidgetSlots {
		for _, align := range config.WidgetAligns {
			fmt.Fprintf(&script, "widget add %[1]s-%[2]s --slot %[1]s --align %[2]s --command date\n", slot, align)
		}
	}
	writePlugin(t, workDir, "all.sh", script.String())

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	require.Len(t, store.Config().Widgets, len(config.WidgetSlots)*len(config.WidgetAligns))
}

func TestInvalidPluginExtensionFailsLoad(t *testing.T) {
	for name, tc := range map[string]struct{ script, err string }{
		"widget name":            {`widget frame "has space" --text x`, `widget "has space": name must match`},
		"schedule name":          {`schedule add "has space" --every 1h --prompt hi`, `schedule "has space": name must match`},
		"palette name":           {`palette add "has space" --prompt hi`, `palette command "has space": name must match`},
		"every and cron":         {`schedule add s --every 1h --cron "0 9 * * *" --prompt hi`, "use either every or cron, not both"},
		"neither every nor cron": {`schedule add s --prompt hi`, "every or cron is required"},
		"schedule too often":     {`schedule add s --every 30s --command date`, "30s is shorter than the minimum of 1m0s"},
		"widget too often":       {`widget add w --command date --every 500ms`, "500ms is shorter than the minimum of 1s"},
		"cron never matches":     {`schedule add s --cron "0 0 30 2 *" --prompt hi`, `cron: "0 0 30 2 *" never matches`},
		"every without command": {`widget frame w --text x
widget add w --every 5s`, "every needs a command to run"},
		"uppercase param":     {`palette add p --prompt hi --param PATH path`, `parameter "PATH" must match`},
		"undeclared required": {`palette add p --prompt hi --param a A --required b`, `required parameter "b" is not declared`},
	} {
		t.Run(name, func(t *testing.T) {
			isolateConfig(t)
			workDir := t.TempDir()
			writePlugin(t, workDir, "bad.sh", tc.script)
			_, err := config.Load(t.Context(), workDir, t.TempDir(), false)
			require.ErrorContains(t, err, "invalid plugin configuration")
			require.ErrorContains(t, err, tc.err)
		})
	}
}

// TestInvalidExtensionJSONFailsLoad covers what the builtins already refuse
// to write but a crush.json can still say.
func TestInvalidExtensionJSONFailsLoad(t *testing.T) {
	for name, tc := range map[string]struct{ json, err string }{
		"unknown slot":       {`{"widgets":{"w":{"slot":"sidebar","frames":[{"text":"x"}]}}}`, `widget "w": unknown slot "sidebar"`},
		"unknown alignment":  {`{"widgets":{"w":{"align":"middle","frames":[{"text":"x"}]}}}`, `widget "w": unknown alignment "middle"`},
		"bad frame duration": {`{"widgets":{"w":{"frames":[{"text":"x"},{"text":"y","duration":"soon"}]}}}`, `widget "w" frame 2: duration: "soon" is not a duration`},
	} {
		t.Run(name, func(t *testing.T) {
			isolateConfig(t)
			workDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(workDir, "crush.json"), []byte(tc.json), 0o644))
			_, err := config.Load(t.Context(), workDir, t.TempDir(), false)
			require.ErrorContains(t, err, "invalid plugin configuration")
			require.ErrorContains(t, err, tc.err)
		})
	}
}

// TestLeftoverExtensionOverridesAreIgnored keeps Crush starting when a
// crushrc still adjusts a widget, job, or palette command whose plugin was
// removed or lives in another project.
func TestLeftoverExtensionOverridesAreIgnored(t *testing.T) {
	isolated := isolateConfig(t)
	require.NoError(t, os.WriteFile(filepath.Join(isolated, ".config", "crush", "crushrc"), []byte(`widget add ghost --disabled true
schedule add standup --every 2h
palette add review --title "Review" --param number "PR number" --required number`), 0o644))

	store, err := config.Load(t.Context(), t.TempDir(), t.TempDir(), false)
	require.NoError(t, err)
	cfg := store.Config()
	require.Empty(t, cfg.Widgets)
	require.Empty(t, cfg.Schedules)
	require.Empty(t, cfg.PaletteCommands)
}

// TestGlobalCrushrcOverridesPluginExtensions keeps the user in charge of what
// a plugin adds to the TUI from the global crushrc, as for its tools, even
// though a plugin outranks the global config otherwise; a project crushrc
// still has the last word.
func TestGlobalCrushrcOverridesPluginExtensions(t *testing.T) {
	isolated := isolateConfig(t)
	workDir := t.TempDir()
	writePlugin(t, workDir, "team.sh", `schedule add standup --every 30m --prompt hi
widget add w --color "#00ff00" --command date
palette add p --prompt hi`)
	require.NoError(t, os.WriteFile(filepath.Join(isolated, ".config", "crush", "crushrc"), []byte(`schedule add standup --every 2h
widget add w --color "#ff0000"
palette add p --disabled true`), 0o644))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	cfg := store.Config()
	source := filepath.Join(workDir, ".crush", "plugins", "team.sh")
	require.Equal(t, "2h", cfg.Schedules["standup"].Every)
	require.Equal(t, "hi", cfg.Schedules["standup"].Prompt)
	require.Equal(t, source, cfg.Schedules["standup"].PromptSource)
	require.Equal(t, "#ff0000", cfg.Widgets["w"].Color)
	require.Equal(t, "date", cfg.Widgets["w"].Command)
	require.Equal(t, source, cfg.Widgets["w"].Source)
	require.True(t, cfg.PaletteCommands["p"].Disabled)

	// An empty --every clears the interval, so a cron schedule can take over.
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crushrc"), []byte(`schedule add standup --cron "0 9 * * 1-5" --every ""`), 0o644))
	store, err = config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	standup := store.Config().Schedules["standup"]
	require.Empty(t, standup.Every)
	require.Equal(t, "0 9 * * 1-5", standup.Cron)
	require.Equal(t, "hi", standup.Prompt)
}

// TestCrushrcRewordingPluginPromptKeepsCommandSource keeps a plugin's command
// finding its helper files when a project crushrc only rewords the job's
// prompt: the prompt comes from the crushrc, the command still from the
// plugin.
func TestCrushrcRewordingPluginPromptKeepsCommandSource(t *testing.T) {
	isolateConfig(t)
	workDir := t.TempDir()
	writePlugin(t, workDir, "standup.sh", `schedule add standup --every 1h --command '"$CRUSH_PLUGIN_DIR/fetch.sh"' --prompt 'Summarize $(git log --oneline -5)'`)
	crushrc := filepath.Join(workDir, "crushrc")
	require.NoError(t, os.WriteFile(crushrc, []byte(`schedule add standup --prompt 'Summarize in French: $(git log --oneline -5)'`), 0o644))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	standup := store.Config().Schedules["standup"]
	require.Equal(t, `"$CRUSH_PLUGIN_DIR/fetch.sh"`, standup.Command)
	require.Equal(t, "Summarize in French: $(git log --oneline -5)", standup.Prompt)
	require.Equal(t, filepath.Join(workDir, ".crush", "plugins", "standup.sh"), standup.Source)
	require.Equal(t, crushrc, standup.PromptSource)
}

// TestGlobalCrushrcListsMergeOnceWithPlugins keeps the global crushrc's lists
// from doubling when a plugin loads: its plugin sections move past the
// plugins instead of applying twice.
func TestGlobalCrushrcListsMergeOnceWithPlugins(t *testing.T) {
	isolated := isolateConfig(t)
	workDir := t.TempDir()
	writePlugin(t, workDir, "other.sh", `schedule add other --every 1h --prompt hi`)
	require.NoError(t, os.WriteFile(filepath.Join(isolated, ".config", "crush", "crushrc"), []byte(`widget frame mine --text a
widget frame mine --text b
palette add q --prompt hi --param n N --required n
tool add my_tool --description d --command c --param n N --required n`), 0o644))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	cfg := store.Config()
	require.Contains(t, cfg.Schedules, "other", "the plugin must load for the global sections to move")
	require.Equal(t, []config.WidgetFrame{{Text: "a"}, {Text: "b"}}, cfg.Widgets["mine"].Frames)
	require.Equal(t, []string{"n"}, cfg.PaletteCommands["q"].Required)
	require.Equal(t, []string{"n"}, cfg.CustomTools["my_tool"].Required)
}

func TestPaletteParamNames(t *testing.T) {
	t.Parallel()

	p := config.PaletteCommandConfig{
		Params:   map[string]string{"zeta": "z", "alpha": "a", "number": "n", "branch": "b"},
		Required: []string{"number", "ghost", "branch", "number"},
	}
	require.Equal(t, []string{"number", "branch", "alpha", "zeta"}, p.ParamNames())
	require.Empty(t, config.PaletteCommandConfig{}.ParamNames())
}
