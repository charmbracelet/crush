package model

import (
	"context"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

const (
	defaultPrimary = "#6b50ff"
	gruvboxPrimary = "#fabd2f"
)

// newThemeUI returns a UI with a plugin and with a theme in the user's
// configuration. Plugins' themes are known to the whole process, so these
// tests can't run in parallel.
func newThemeUI(t *testing.T, configured, source string) *pluginUI {
	t.Helper()
	isolateThemeFiles(t)
	t.Cleanup(func() { styles.UsePluginThemes(func() []*lua.Theme { return nil }) })
	p := newPluginUI(t, evalPlugin+source)
	styles.UsePluginThemes(p.plugins.Themes)
	p.ws.cfg.Options.TUI.ActiveTheme = configured
	p.applyTheme(common.ThemeStylesFromConfig(p.ws.cfg))
	return p
}

func (p *pluginUI) hasPrimary(want string) {
	p.t.Helper()
	p.until("the primary color becoming "+want, func() bool { return primaryOf(p.UI) == want })
}

func TestPluginUsesATheme(t *testing.T) {
	p := newThemeUI(t, "", `
		crush.theme.add("harbor", { base = "gruvbox-dark", primary = "#010203" })
	`)
	require.Equal(t, "charmtone-panther", p.ask(`crush.theme.current()`))
	require.Equal(t, defaultPrimary, p.ask(`crush.theme.color("primary")`))
	require.Contains(t, p.ask(`crush.theme.list()`), "harbor")
	require.Contains(t, p.ask(`crush.theme.list()`), "gruvbox-dark")
	require.Contains(t, p.ask(`select(2, pcall(crush.theme.use, "harbr"))`), `there is no theme "harbr" (did you mean "harbor"?); the themes are `)

	p.ask(`crush.theme.use("Harbor")`)
	require.Equal(t, "#010203", primaryOf(p.UI), "it is there when use returns")
	require.Equal(t, "harbor", p.ask(`crush.theme.current()`))
	require.Equal(t, "#010203", p.ask(`crush.theme.color("primary")`))

	// A plugin can change its theme while it is on screen, and choose a
	// built-in one.
	p.ask(`crush.theme.add("harbor", { primary = "#040506" })`)
	p.hasPrimary("#040506")
	p.ask(`crush.theme.use("gruvbox-dark")`)
	p.hasPrimary(gruvboxPrimary)

	p.plugins.SetEnabled(t.Context(), "test", false)
	p.hasPrimary(defaultPrimary) // With the plugin goes its choice.
}

func TestThemeOnScreenGoesAwayWithItsPlugin(t *testing.T) {
	for name, leave := range map[string]func(p *pluginUI){
		"removed":  func(p *pluginUI) { p.ask(`harbor.remove()`) },
		"unloaded": func(p *pluginUI) { p.plugins.SetEnabled(context.Background(), "test", false) },
	} {
		t.Run(name, func(t *testing.T) {
			p := newThemeUI(t, "gruvbox-dark", `harbor = crush.theme.add("harbor", { primary = "#010203" })`)
			p.hasPrimary(gruvboxPrimary)
			p.ask(`crush.theme.use("harbor")`)
			p.hasPrimary("#010203")
			leave(p)
			p.hasPrimary(gruvboxPrimary)
		})
	}
}

// Plugins load before the UI, so a theme of theirs can be the configured one.
// It may also come later, or go away and come back with a reload.
func TestConfiguredThemeOfAPlugin(t *testing.T) {
	p := newThemeUI(t, "harbor", `crush.theme.add("harbor", { primary = "#010203" })`)
	require.Equal(t, "#010203", primaryOf(p.UI))
	p.plugins.SetEnabled(t.Context(), "test", false)
	p.hasPrimary(defaultPrimary)
	p.plugins.SetEnabled(t.Context(), "test", true)
	p.hasPrimary("#010203")

	late := newThemeUI(t, "late", "")
	require.Equal(t, defaultPrimary, primaryOf(late.UI))
	late.ask(`crush.theme.add("late", { primary = "#040506" })`)
	late.hasPrimary("#040506")
}

// The theme that was chosen last is on screen, by the user or by a plugin.
func TestPluginAndUserTakeTurnsWithThemes(t *testing.T) {
	p := newThemeUI(t, "", `crush.theme.add("harbor", { primary = "#010203" })`)
	p.ask(`crush.theme.use("harbor")`)
	require.NoError(t, styles.SaveThemeFile(filepath.Join(styles.ThemeDirs()[0], "mine.json"), &styles.ThemeFile{Palette: styles.Palette{Primary: "#0a0b0c"}}))
	// What the theme picker does, without writing the configuration.
	p.ws.cfg.Options.TUI.ActiveTheme = "mine"
	mine, err := styles.LoadTheme("mine")
	require.NoError(t, err)
	p.applyTheme(mine)
	p.userAppliedTheme()
	p.ask(`crush.theme.add("other", {})`)
	p.settle()
	require.Equal(t, "#0a0b0c", primaryOf(p.UI), "the user chose last")
	p.ask(`crush.theme.use("harbor")`)
	p.hasPrimary("#010203")

	// The user's own file wins over a plugin's theme with its name.
	require.NoError(t, styles.SaveThemeFile(filepath.Join(styles.ThemeDirs()[0], "harbor.json"), &styles.ThemeFile{Palette: styles.Palette{Primary: "#0d0e0f"}}))
	p.ask(`crush.theme.use("harbor")`)
	p.hasPrimary("#0d0e0f")
}

func TestPluginThemeDuringAPreview(t *testing.T) {
	p := newThemeUI(t, "", `crush.theme.add("harbor", { primary = "#010203" })`)
	p.openThemeDialog()
	p.handleDialogAction(dialog.ActionPreviewTheme{Theme: "harbor"})
	require.Equal(t, "#010203", primaryOf(p.UI))
	require.Equal(t, "harbor", p.ask(`crush.theme.current()`))
	p.ask(`crush.theme.use("gruvbox-dark")`)
	require.Equal(t, "#010203", primaryOf(p.UI), "the preview stays")
	p.handleDialogAction(dialog.ActionRevertThemePreview{})
	require.Equal(t, gruvboxPrimary, primaryOf(p.UI))
}

// Plugins add a theme and use it at once, while the UI may hear of the new one
// at any time.
func TestThemesChangeWhileAPluginChoosesOne(t *testing.T) {
	p := newThemeUI(t, "gruvbox-dark", `crush.theme.add("harbor", { primary = "#010203" })`)
	use := func(name string) tea.Cmd {
		return p.handlePluginMsg(pluginRequestMsg{
			ctx: t.Context(), request: lua.ThemeUse{Name: name, Plugin: t.Context()}, answer: make(chan pluginAnswer, 1),
		})
	}
	// loadAll runs what loads themes one after another until none is left.
	loadAll := func(load tea.Cmd) {
		for load != nil {
			load = p.handlePluginMsg(load())
		}
	}
	// The UI hears of the theme while the plugin's choice is loaded.
	chosen := use("harbor")
	p.pluginTheme.added = nil
	require.Nil(t, p.syncPluginThemes())
	loadAll(chosen)
	require.Equal(t, "#010203", primaryOf(p.UI))
	require.Len(t, p.pluginTheme.added, 1)

	// The theme on screen changes while a plugin asks for one that is not
	// there.
	p.ws.cfg.Options.TUI.ActiveTheme = "charmtone-panther"
	p.userAppliedTheme()
	p.pluginTheme.added = nil
	loading := p.syncPluginThemes()
	missing := use("nope")
	loadAll(loading)
	loadAll(missing)
	require.Equal(t, defaultPrimary, primaryOf(p.UI))
}

// Another provider's theme must not push out the one a plugin chose.
func TestPluginThemeSurvivesAModelSwitch(t *testing.T) {
	p := newThemeUI(t, "", `crush.theme.add("harbor", { primary = "#010203" })`)
	p.ask(`crush.theme.use("harbor")`)
	p.themeKey = "default"
	p.applyThemeForProvider("hyper")
	require.Equal(t, "#010203", primaryOf(p.UI))
	require.Equal(t, "hyper", p.themeKey)
	require.Equal(t, config.TUIOptions{}, *p.ws.cfg.Options.TUI, "nothing is written down")
}
