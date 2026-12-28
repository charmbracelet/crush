package dialog

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/stretchr/testify/require"
)

var testPlugins = []lua.Info{
	{Name: "hello", File: "/nonexistent-crush-test-dir/.crush/plugins/hello.lua", Added: map[string]int{"command": 2, "key": 1, "event handler": 3}},
	{Name: "snake", File: "/elsewhere/snake.lua", Disabled: true},
	{Name: "broken", File: "/nonexistent-crush-test-dir/.crush/plugins/broken.lua", Err: errors.New("broken.lua:12: bad argument #1 to key (\"\x1b[31mctl+x\" is not a modifier; those are ctrl, alt, shift, meta, hyper and super)")},
	{Name: "quiet", File: "/nonexistent-crush-test-dir/.crush/plugins/quiet.lua"},
}

var enter = tea.KeyPressMsg{Code: tea.KeyEnter}

func TestPluginsDialog(t *testing.T) {
	t.Parallel()
	d := NewPlugins(newPickerTestCommon(), testPlugins)
	for _, size := range [][2]int{{140, 42}, {80, 24}, {50, 16}, {40, 12}} {
		text := strings.Join(drawFits(t, d, size[0], size[1]), "\n")
		require.Contains(t, text, "broken", "the plugin that failed is selected first")
		require.Contains(t, text, "broken.lua:12:")
	}
	text := strings.Join(drawFits(t, d, 80, 24), "\n")
	require.Regexp(t, `● hello +2 commands, 3 event handlers, 1 key │`, text)
	require.Regexp(t, `● snake +off │`, text)
	require.Regexp(t, `● broken +did not load │`, text)
	require.Regexp(t, `● quiet +on │`, text)
	_, path := pluginOrigin(testPlugins[2].File, "/nonexistent-crush-test-dir")
	require.Contains(t, text, "project · "+path)
	require.Contains(t, strings.Join(strings.Fields(strings.ReplaceAll(text, "│", "")), " "), `those are ctrl, alt, shift, meta, hyper and super)`, "the reason wraps in full")

	require.Equal(t, ActionEditPlugin{File: testPlugins[2].File, Line: 12}, d.HandleMsg(keyMsg('e')))
	require.Equal(t, ActionTogglePlugin{Name: "broken"}, d.HandleMsg(enter))
	require.Contains(t, strings.Join(drawFits(t, d, 80, 24), "\n"), "Loading…")
	require.Nil(t, d.HandleMsg(keyMsg('r')), "one thing at a time")
	require.Nil(t, d.HandleMsg(enter))
	require.Equal(t, ActionClose{}, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}), "it can be left meanwhile")

	d.SetLoaded(testPlugins)
	require.Equal(t, ActionReloadPlugins{}, d.HandleMsg(keyMsg('r')))
	d.SetLoaded(testPlugins)
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Contains(t, strings.Join(drawFits(t, d, 80, 24), "\n"), "enter turn on")
	require.Equal(t, ActionTogglePlugin{Name: "snake", On: true}, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}))

	d.SetLoaded(testPlugins[:1])
	require.Contains(t, strings.Join(drawFits(t, d, 80, 24), "\n"), "enter turn off", "the selection moves when its plugin is gone")
}

func TestPluginsDialogWithoutPlugins(t *testing.T) {
	t.Parallel()
	d := NewPlugins(newPickerTestCommon(), nil)
	for _, size := range [][2]int{{140, 42}, {80, 24}, {40, 14}} {
		text := strings.Join(strings.Fields(strings.ReplaceAll(strings.Join(drawFits(t, d, size[0], size[1]), "\n"), "│", "")), " ")
		require.Contains(t, text, "There are none yet.")
		require.NotContains(t, text, "turn off")
	}
	require.Nil(t, d.HandleMsg(enter))
	require.Nil(t, d.HandleMsg(keyMsg('e')))
	require.Nil(t, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown}))
	require.Equal(t, ActionReloadPlugins{}, d.HandleMsg(keyMsg('r')))
}

func TestPluginsDialogScrolls(t *testing.T) {
	t.Parallel()
	infos := make([]lua.Info, 40)
	for i := range infos {
		infos[i] = lua.Info{Name: "plugin-" + strings.Repeat("x", i), File: "/a.lua"}
	}
	infos[30].Err = errors.New(strings.Repeat("very long reason ", 100))
	d := NewPlugins(newPickerTestCommon(), infos)
	for range 3 {
		text := strings.Join(drawFits(t, d, 80, 24), "\n")
		require.Contains(t, text, "┃")
		require.Contains(t, text, "did not load")
		require.Contains(t, text, "…")
	}
}

func TestErrorLine(t *testing.T) {
	t.Parallel()
	for reason, want := range map[string]int{
		"a.lua:12: oops":                         12,
		"a.lua ends too early":                   0,
		"b.lua:12: oops":                         0,
		"open a.lua: no such file":               0,
		"a.lua:99999999999999999999999999: oops": 0,
		"a.lua:":                                 0,
		"a.lua:7":                                7,
	} {
		require.Equal(t, want, errorLine(lua.Info{File: "/x/a.lua", Err: errors.New(reason)}), reason)
	}
	require.Zero(t, errorLine(lua.Info{File: "/x/a.lua"}))
}

func TestPluginOrigin(t *testing.T) {
	t.Parallel()
	global := plugins.GlobalRoot(config.GlobalConfig())
	work, err := filepath.Abs("/work/app") // On Windows it needs a drive.
	require.NoError(t, err)
	for _, tt := range []struct{ file, origin, path string }{
		{filepath.Join(work, ".crush", "plugins", "a.lua"), "project", filepath.Join(".crush", "plugins", "a.lua")},
		{"/work/.crush/plugins/charm__clock/init.lua", "project, from github.com/charm/clock", "/work/.crush/plugins/charm__clock/init.lua"},
		{filepath.Join(global, "a.lua"), "global", ""},
		{filepath.Join(global, "charm__clock", "init.lua"), "global, from github.com/charm/clock", ""},
		{filepath.Join(global, "clock", "init.lua"), "global", ""},
		{"/tmp/try.lua", "", "/tmp/try.lua"},
	} {
		origin, path := pluginOrigin(tt.file, work)
		require.Equal(t, tt.origin, origin, tt.file)
		if tt.path != "" {
			require.Equal(t, tt.path, path)
		}
	}
}

func TestRefreshStyles_Plugins(t *testing.T) {
	t.Parallel()
	requireRestyled(t, func(com *common.Common) Dialog {
		com.Workspace = pickerTestWorkspace{}
		return NewPlugins(com, testPlugins)
	})
}

// paletteWithPlugins opens the palette with a few commands of plugins.
func paletteWithPlugins(t *testing.T) *Commands {
	t.Helper()
	c := newPickerTestCommands(t)
	c.SetPlugins([]lua.Command{
		{Name: "deploy-all", Description: "Deploy everything", Plugin: "a-plugin-with-a-very-long-name"},
		{Name: "deploy", Description: "Ship the branch", Plugin: "ship", Key: "ctrl+x d", Args: []lua.CommandArg{{Name: "env", Required: true}}},
		{Name: "standup", Plugin: "ship"},
	}, testPlugins, map[string]string{"sessions": "f2", "toggle_yolo": ""})
	return c
}

func typeText(d Dialog, text string) {
	for _, r := range text {
		d.HandleMsg(keyMsg(r))
	}
}

func TestPaletteShowsPluginCommands(t *testing.T) {
	t.Parallel()
	c := paletteWithPlugins(t)
	drawFits(t, c, 100, 30)
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	text := strings.Join(drawFits(t, c, 100, 30), "\n")
	require.Regexp(t, `Quit +ctrl\+c .*\n.*deploy-all  Deploy everything +a-plugin-with… .*\n.*deploy  Ship the branch +ctrl\+x d .*\n.*standup +ship `, text)
	require.Regexp(t, `Plugins +1 failed `, text)

	typeText(c, "Se")
	text = strings.Join(drawFits(t, c, 100, 30), "\n")
	require.Regexp(t, `Sessions +f2 `, text, "a key that a plugin changed")
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyBackspace})
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyBackspace})
	typeText(c, "yolo")
	require.NotContains(t, strings.Join(drawFits(t, c, 100, 30), "\n"), "ctrl+y")

	require.NotContains(t, strings.Join(drawFits(t, newPickerTestCommands(t), 100, 60), "\n"), "Plugins", "a client of a server has none")
}

func TestPaletteRunsPluginCommands(t *testing.T) {
	t.Parallel()
	for typed, want := range map[string]struct{ name, text string }{
		"standup":              {"standup", ""},
		"dep":                  {"deploy", ""},
		"deploy":               {"deploy", ""},
		"deploy  staging now ": {"deploy", "staging now"},
		"/deploy staging":      {"deploy", "staging"},
		"ship branch":          {"deploy", ""},
	} {
		c := paletteWithPlugins(t)
		typeText(c, typed)
		drawFits(t, c, 100, 30)
		action, ok := c.HandleMsg(enter).(ActionRunPluginCommand)
		require.True(t, ok, typed)
		require.Equal(t, want.name, action.Command.Name, typed)
		require.Equal(t, want.text, action.Text, typed)
		require.False(t, action.Typed)
	}
	c := paletteWithPlugins(t)
	typeText(c, "sessions")
	require.Equal(t, ActionOpenDialog{SessionsID}, c.HandleMsg(enter))
	require.Equal(t, ActionOpenDialog{SessionsID}, paletteWithPlugins(t).HandleMsg(tea.KeyPressMsg{Code: tea.KeyF2}))
}

// The user's own commands are looked for as before.
func TestPaletteFilterInOtherTabs(t *testing.T) {
	t.Parallel()
	c := paletteWithPlugins(t)
	c.SetCustomCommands([]commands.CustomCommand{{ID: "a", Name: "user:deploy staging"}, {ID: "b", Name: "user:deploy"}})
	c.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	typeText(c, "deploy staging")
	require.Len(t, c.list.FilteredItems(), 1)
	c.rebuildCommandItems()
	require.Len(t, c.list.FilteredItems(), 1)
}

// Plugins can add commands at any time, which must not disturb the user.
func TestPaletteKeepsItsStateWhenPluginsChange(t *testing.T) {
	t.Parallel()
	c := paletteWithPlugins(t)
	typeText(c, "standup")
	c.SetPlugins([]lua.Command{{Name: "standup-notes"}, {Name: "standup"}}, nil, nil)
	require.Equal(t, "standup", c.input.Value())
	require.Equal(t, "standup", c.HandleMsg(enter).(ActionRunPluginCommand).Command.Name)
}

func TestPluginRowsFitTheirWidth(t *testing.T) {
	t.Parallel()
	for _, w := range []int{100, 60, 30} {
		c := paletteWithPlugins(t)
		c.plugins.commands[0].Description = strings.Repeat("a long story 漢字 ", 20)
		c.rebuildCommandItems()
		typeText(c, "deploy")
		drawFits(t, c, w, 24)
	}
}
