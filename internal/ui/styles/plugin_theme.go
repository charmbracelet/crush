package styles

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/crush/internal/lua"
)

// pluginThemes lists the themes that Lua plugins added, oldest first.
var pluginThemes atomic.Pointer[func() []*lua.Theme]

func init() { lua.CheckTheme = checkPluginTheme }

// UsePluginThemes makes the themes of Lua plugins available by name, next to
// the built-in ones and the user's. list is called whenever a theme is looked
// up, so themes come and go with their plugins.
func UsePluginThemes(list func() []*lua.Theme) { pluginThemes.Store(&list) }

func listPluginThemes() []*lua.Theme {
	if list := pluginThemes.Load(); list != nil {
		return (*list)()
	}
	return nil
}

func findPluginTheme(name string) *lua.Theme {
	for _, theme := range slices.Backward(listPluginThemes()) {
		if theme.Name == name {
			return theme
		}
	}
	return nil
}

// FindTheme returns what defines the named theme besides Crush itself: the
// user's file or else a plugin. It returns nil if neither does.
func FindTheme(name string) (*ThemeFile, error) {
	if path, err := FindThemeFile(name); err == nil {
		return LoadThemeFile(path)
	}
	if theme := findPluginTheme(normalizeThemeName(name)); theme != nil {
		return pluginThemeFile(theme)
	}
	return nil, nil
}

// checkPluginTheme implements [lua.CheckTheme].
func checkPluginTheme(theme *lua.Theme, others []*lua.Theme) error {
	if err := validateThemeNameFormat(theme.Name); err != nil {
		return fmt.Errorf("%q can't be the name of a theme: %w", theme.Name, err)
	}
	if IsBuiltinTheme(theme.Name) && !theme.Replace {
		return fmt.Errorf("Crush has a theme %q already; use another name, or replace = true to put yours in its place", theme.Name) //nolint:staticcheck // Starts with a name.
	}
	if _, err := pluginThemeFile(theme); err != nil {
		return err
	}
	if theme.Base == "" || IsBuiltinTheme(theme.Base) {
		return nil
	}
	var names []string
	for _, info := range ListAllThemes() {
		names = append(names, info.Name)
	}
	for _, other := range others {
		names = append(names, other.Name)
	}
	// A theme can't be its own base, unless it replaces a built-in one.
	names = slices.DeleteFunc(names, func(name string) bool { return name == theme.Name })
	if !slices.Contains(names, theme.Base) {
		return fmt.Errorf("base: %w", UnknownThemeError(theme.Base, names))
	}
	return nil
}

// UnknownThemeError says that there is no theme called name, and which there
// are.
func UnknownThemeError(name string, names []string) error {
	names = slices.Compact(slices.Sorted(slices.Values(names)))
	return fmt.Errorf("there is no theme %q%s; the themes are %s", name, lua.Suggest(name, names), strings.Join(names, ", "))
}

// pluginThemeFile returns the theme file that says the same as a plugin's
// theme.
func pluginThemeFile(theme *lua.Theme) (*ThemeFile, error) {
	tf := &ThemeFile{Base: theme.Base}
	fields := PaletteFields()
	for _, name := range slices.Sorted(maps.Keys(theme.Colors)) {
		i := slices.IndexFunc(fields, func(f PaletteField) bool { return f.Name == name })
		if i < 0 {
			names := []string{"base", "replace"}
			for _, field := range fields {
				names = append(names, field.Name)
			}
			return nil, fmt.Errorf("themes have no %q%s; they have %s", name, lua.Suggest(name, names), strings.Join(names, ", "))
		}
		if !isValidHostColor(theme.Colors[name]) {
			return nil, fmt.Errorf("%s: %q is not a color; use one like \"#ff5f87\", a number from 0 to 255, or a name like \"Charple\"", name, theme.Colors[name])
		}
		fields[i].Set(&tf.Palette, theme.Colors[name])
	}
	return tf, nil
}
