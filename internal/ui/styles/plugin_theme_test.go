package styles

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// usePluginThemes runs a Lua plugin and makes its themes known. Where themes
// come from is shared by the whole process, so tests that call this can't run
// in parallel. It returns the directory for the user's theme files.
func usePluginThemes(t *testing.T, source string) (*lua.Manager, string) {
	t.Helper()
	dir := t.TempDir()
	setTestThemeDirs(t, []string{dir})
	m := luatest.Load(t, source, nil)
	previous := pluginThemes.Load()
	UsePluginThemes(m.Themes)
	t.Cleanup(func() { pluginThemes.Store(previous) })
	return m, dir
}

func colorsOf(t *testing.T, name string) map[string]string {
	t.Helper()
	s, err := LoadTheme(name)
	require.NoError(t, err)
	require.Equal(t, name, s.Tokens.Name)
	return s.Tokens.Hex()
}

func TestPluginThemes(t *testing.T) {
	m, dir := usePluginThemes(t, `
		crush.theme.add("harbor", { base = "gruvbox-dark", primary = "#123456", accent = 9, bg_base = "Pepper" })
		crush.theme.add("harbor-light", { base = "harbor", bg_base = "#ffffff" })
	`)
	gruvbox, harbor := colorsOf(t, "gruvbox-dark"), colorsOf(t, "harbor")
	require.Equal(t, "#123456", harbor["primary"])
	require.NotEqual(t, gruvbox["accent"], harbor["accent"])
	require.Equal(t, gruvbox["secondary"], harbor["secondary"], "what it leaves out comes from its base")
	light := colorsOf(t, "harbor-light")
	require.Equal(t, "#123456", light["primary"])
	require.Equal(t, "#ffffff", light["bg_base"])
	require.Contains(t, ListAllThemes(), ThemeInfo{Name: "harbor", Source: ThemeSourcePlugin})
	require.ErrorContains(t, ValidateThemeName("harbor"), "a theme of a plugin")
	require.ErrorContains(t, ValidateThemeRename("mine", "harbor"), "a theme of a plugin")

	// The user's files can build on it, and win over it.
	require.NoError(t, SaveThemeFile(filepath.Join(dir, "mine.json"), &ThemeFile{Base: "harbor", Palette: Palette{Accent: "#aabbcc"}}))
	mine := colorsOf(t, "mine")
	require.Equal(t, "#123456", mine["primary"])
	require.Equal(t, "#aabbcc", mine["accent"])
	require.NoError(t, SaveThemeFile(filepath.Join(dir, "harbor.json"), &ThemeFile{Palette: Palette{Primary: "#654321"}}))
	require.Equal(t, "#654321", colorsOf(t, "harbor")["primary"])
	require.Contains(t, ListAllThemes(), ThemeInfo{Name: "harbor", Source: ThemeSourcePlugin, Overridden: true})
	require.NoError(t, os.Remove(filepath.Join(dir, "harbor.json")))
	require.Equal(t, "#123456", colorsOf(t, "harbor")["primary"])

	exported, err := ExportResolvedPalette("harbor")
	require.NoError(t, err)
	require.Equal(t, "gruvbox-dark", exported.Base)
	require.Equal(t, "#123456", exported.Primary)

	m.Close()
	_, err = LoadTheme("harbor")
	require.ErrorContains(t, err, `unknown theme "harbor"`)
	for _, info := range ListAllThemes() {
		require.NotEqual(t, ThemeSourcePlugin, info.Source)
	}
}

func TestPluginThemeReplacesABuiltinOne(t *testing.T) {
	m, _ := usePluginThemes(t, `
		crush.theme.add("gruvbox-dark", { base = "gruvbox-dark", primary = "#123456", replace = true })
	`)
	require.Equal(t, "#123456", colorsOf(t, "gruvbox-dark")["primary"])
	require.Contains(t, ListAllThemes(), ThemeInfo{Name: "gruvbox-dark", Source: ThemeSourcePlugin})
	m.Close()
	require.Equal(t, "#fabd2f", colorsOf(t, "gruvbox-dark")["primary"])
}

func TestPluginThemeErrorsNameWhatIsWrong(t *testing.T) {
	setTestThemeDirs(t, []string{t.TempDir()})
	for source, want := range map[string]string{
		`crush.theme.add("a", { primry = "#fff" })`:                                       `themes have no "primry" (did you mean "primary"?); they have base, replace, primary,`,
		`crush.theme.add("a", { primary = "#ff" })`:                                       `primary: "#ff" is not a color`,
		`crush.theme.add("a", { primary = "#12345678" })`:                                 `primary: "#12345678" is not a color`,
		`crush.theme.add("a", { primary = 300 })`:                                         `primary: "300" is not a color`,
		`crush.theme.add("a", { base = "gruvbox-drk" })`:                                  `base: there is no theme "gruvbox-drk" (did you mean "gruvbox-dark"?)`,
		`crush.theme.add("a", { base = "a" })`:                                            `base: there is no theme "a"`,
		`crush.theme.add("a", {}) crush.theme.add("a", { base = "a" })`:                   `base: there is no theme "a"`,
		`crush.theme.add("../a", {})`:                                                     `"../a" can't be the name of a theme`,
		`crush.theme.add("", {})`:                                                         `can't be the name of a theme`,
		`crush.theme.add("gruvbox-dark", {})`:                                             `Crush has a theme "gruvbox-dark" already`,
		`crush.theme.add("a", {}) crush.theme.add("b", { base = "a" }) error("got here")`: `got here`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}
}

// Two themes can only become each other's base one after the other, so that
// shows when they are used.
func TestPluginThemesBasedOnEachOther(t *testing.T) {
	usePluginThemes(t, `
		crush.theme.add("a", {})
		crush.theme.add("b", { base = "a" })
		crush.theme.add("a", { base = "b" })
	`)
	_, err := LoadTheme("a")
	require.ErrorContains(t, err, "inheritance cycle")
}
