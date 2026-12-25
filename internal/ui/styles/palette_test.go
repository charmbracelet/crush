package styles

import (
	"encoding/json"
	"fmt"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/stretchr/testify/require"
)

func TestSelectedRowHintsMatchRowText(t *testing.T) {
	t.Parallel()
	for _, name := range BuiltinThemeNames() {
		s, err := LoadTheme(name)
		require.NoError(t, err)
		row := colorToHex(s.Dialog.SelectedItem.GetForeground())
		require.Equal(t, row, colorToHex(s.Dialog.ListItem.InfoFocused.GetForeground()), name)
		require.Equal(t, row, colorToHex(s.Dialog.Sessions.InfoFocused.GetForeground()), name)
	}
}

func TestPaletteFromOpts_RoundTrip(t *testing.T) {
	t.Parallel()
	opts := charmtoneOpts()
	p := PaletteFromOpts(opts)

	require.NotEmpty(t, p.Primary)
	require.NotEmpty(t, p.BgBase)
	require.NotEmpty(t, p.FgBase)
	require.NotEmpty(t, p.Success)

	recovered := p.ToQuickStyleOpts(quickStyleOpts{})
	require.Equal(t, colorToHex(opts.primary), colorToHex(recovered.primary))
	require.Equal(t, colorToHex(opts.secondary), colorToHex(recovered.secondary))
	require.Equal(t, colorToHex(opts.bgBase), colorToHex(recovered.bgBase))
	require.Equal(t, colorToHex(opts.fgBase), colorToHex(recovered.fgBase))
}

func TestPalette_DestructiveSubtle(t *testing.T) {
	setTestThemeDirs(t, []string{t.TempDir()})
	p := Palette{DestructiveSubtle: "#112233"}

	// The token should survive a palette round trip like every other color.
	recovered := PaletteFromOpts(p.ToQuickStyleOpts(charmtoneOpts()))
	require.Equal(t, "#112233", recovered.DestructiveSubtle)

	s, err := LoadPaletteTheme("gruvbox-dark", p)
	require.NoError(t, err)
	require.Equal(t, "#112233", colorToHex(s.Status.ModeBannerSysadmin.GetBackground()))
}

func TestPaletteFromOpts_GruvboxDark(t *testing.T) {
	t.Parallel()
	opts := gruvboxDarkOpts()
	p := PaletteFromOpts(opts)

	require.Equal(t, "#fabd2f", p.Primary)
	require.Equal(t, "#d3869b", p.Secondary)
	require.Equal(t, "#282828", p.BgBase)
	require.Equal(t, "#ebdbb2", p.FgBase)
}

func TestPaletteFromOpts_RosePineVariants(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		optsFn  func() quickStyleOpts
		primary string
		bgBase  string
		fgBase  string
	}{
		{"rose-pine", rosePineOpts, "#c4a7e7", "#191724", "#e0def4"},
		{"rose-pine-moon", rosePineMoonOpts, "#c4a7e7", "#232136", "#e0def4"},
		{"rose-pine-dawn", rosePineDawnOpts, "#907aa9", "#faf4ed", "#464261"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := PaletteFromOpts(tc.optsFn())
			require.Equal(t, tc.primary, p.Primary)
			require.Equal(t, tc.bgBase, p.BgBase)
			require.Equal(t, tc.fgBase, p.FgBase)
			require.NoError(t, p.Validate())
		})
	}
}

func TestThemePalette_RosePineVariants(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		primary string
		bgBase  string
	}{
		{"rose-pine", "#c4a7e7", "#191724"},
		{"rose-pine-moon", "#c4a7e7", "#232136"},
		{"rose-pine-dawn", "#907aa9", "#faf4ed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, err := ThemePalette(tc.name)
			require.NoError(t, err)
			require.Equal(t, tc.primary, p.Primary)
			require.Equal(t, tc.bgBase, p.BgBase)
			require.NoError(t, p.Validate())
		})
	}
}

func TestPalette_ToQuickStyleOpts_PartialOverride(t *testing.T) {
	t.Parallel()
	base := charmtoneOpts()
	override := Palette{
		Primary: "#FF0000",
		BgBase:  "#000000",
	}

	result := override.ToQuickStyleOpts(base)

	require.Equal(t, lipgloss.Color("#FF0000"), result.primary)
	require.Equal(t, lipgloss.Color("#000000"), result.bgBase)
	require.Equal(t, base.secondary, result.secondary)
	require.Equal(t, base.fgBase, result.fgBase)
	require.Equal(t, base.success, result.success)
}

func TestPalette_ToQuickStyleOpts_EmptyFallsBackToBase(t *testing.T) {
	t.Parallel()
	base := charmtoneOpts()
	empty := Palette{}

	result := empty.ToQuickStyleOpts(base)

	require.Equal(t, base.primary, result.primary)
	require.Equal(t, base.bgBase, result.bgBase)
	require.Equal(t, base.fgBase, result.fgBase)
}

func TestPalette_Validate_Valid(t *testing.T) {
	t.Parallel()
	p := Palette{
		Primary: "#FF0000",
		BgBase:  "#00FF00",
	}
	require.NoError(t, p.Validate())
}

func TestPalette_Validate_EmptyIsValid(t *testing.T) {
	t.Parallel()
	p := Palette{}
	require.NoError(t, p.Validate())
}

func TestPalette_Validate_InvalidColor(t *testing.T) {
	t.Parallel()
	p := Palette{
		Primary: "not-a-color",
	}
	err := p.Validate()
	require.Error(t, err)
	require.Contains(t, err.Error(), "primary")
}

func TestPalette_JSON_Serialization(t *testing.T) {
	t.Parallel()
	p := Palette{
		Primary:   "#FF0000",
		Secondary: "#00FF00",
		BgBase:    "#1A1A2E",
	}

	data, err := json.Marshal(p)
	require.NoError(t, err)

	var decoded Palette
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)

	require.Equal(t, p.Primary, decoded.Primary)
	require.Equal(t, p.Secondary, decoded.Secondary)
	require.Equal(t, p.BgBase, decoded.BgBase)
	require.Empty(t, decoded.Accent)
}

func TestPalette_JSON_DiffFields(t *testing.T) {
	t.Parallel()
	input := `{
		"diff_insert_fg": "#112233",
		"diff_insert_code_bg": "#223344",
		"diff_insert_gutter_bg": "#334455",
		"diff_delete_fg": "#445566",
		"diff_delete_code_bg": "#556677",
		"diff_delete_gutter_bg": "#667788"
	}`
	var palette Palette
	require.NoError(t, json.Unmarshal([]byte(input), &palette))
	require.NoError(t, palette.Validate())

	recovered := PaletteFromOpts(palette.ToQuickStyleOpts(quickStyleOpts{}))
	data, err := json.Marshal(recovered)
	require.NoError(t, err)
	require.JSONEq(t, input, string(data))

	styles, err := LoadPaletteTheme("gruvbox-dark", palette)
	require.NoError(t, err)
	require.Equal(t, "#112233", colorToHex(styles.Diff.InsertLine.Symbol.GetForeground()))
	require.Equal(t, "#112233", colorToHex(styles.Diff.InsertLine.LineNumber.GetForeground()))
	require.Equal(t, "#223344", colorToHex(styles.Diff.InsertLine.Code.GetBackground()))
	require.Equal(t, "#223344", colorToHex(styles.Diff.InsertLine.Symbol.GetBackground()))
	require.Equal(t, "#334455", colorToHex(styles.Diff.InsertLine.LineNumber.GetBackground()))
	require.Equal(t, "#445566", colorToHex(styles.Diff.DeleteLine.Symbol.GetForeground()))
	require.Equal(t, "#445566", colorToHex(styles.Diff.DeleteLine.LineNumber.GetForeground()))
	require.Equal(t, "#556677", colorToHex(styles.Diff.DeleteLine.Code.GetBackground()))
	require.Equal(t, "#556677", colorToHex(styles.Diff.DeleteLine.Symbol.GetBackground()))
	require.Equal(t, "#667788", colorToHex(styles.Diff.DeleteLine.LineNumber.GetBackground()))
}

func TestPalette_JSON_OmitsEmpty(t *testing.T) {
	t.Parallel()
	p := Palette{Primary: "#FF0000"}

	data, err := json.Marshal(p)
	require.NoError(t, err)

	var m map[string]any
	err = json.Unmarshal(data, &m)
	require.NoError(t, err)

	require.Contains(t, m, "primary")
	require.NotContains(t, m, "secondary")
	require.NotContains(t, m, "bg_base")
}

func TestThemePalette_Builtin(t *testing.T) {
	t.Parallel()
	for _, name := range BuiltinThemeNames() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, err := ThemePalette(name)
			require.NoError(t, err)
			require.NotEmpty(t, p.Primary)
			require.NotEmpty(t, p.BgBase)
			require.NoError(t, p.Validate())
		})
	}
}

func TestThemePalette_Unknown(t *testing.T) {
	t.Parallel()
	_, err := ThemePalette("nonexistent")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown theme")
}

func TestThemePalette_CaseInsensitive(t *testing.T) {
	t.Parallel()
	p, err := ThemePalette("Gruvbox-Dark")
	require.NoError(t, err)
	require.Equal(t, "#fabd2f", p.Primary)
}

func TestLoadPaletteTheme_PartialOverride(t *testing.T) {
	t.Parallel()
	s, err := LoadPaletteTheme("gruvbox-dark", Palette{Primary: "#ff0000"})
	require.NoError(t, err)
	require.Equal(t, lipgloss.Color("#ff0000"), s.WorkingGradFromColor)
}

func TestLoadPaletteTheme_UnknownBase(t *testing.T) {
	t.Parallel()
	_, err := LoadPaletteTheme("nonexistent", Palette{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown theme")
}

func TestLoadPaletteTheme_InvalidPalette(t *testing.T) {
	t.Parallel()
	_, err := LoadPaletteTheme("charmtone-panther", Palette{Primary: "not-a-color"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "primary")
}

func TestColorToHex_Nil(t *testing.T) {
	t.Parallel()
	require.Empty(t, colorToHex(nil))
}

// luminance parses a "#rrggbb" hex color and returns the average channel
// value; non-hex colors return -1.
func luminance(s string) float64 {
	var r, g, b int
	if _, err := fmt.Sscanf(s, "#%02x%02x%02x", &r, &g, &b); err != nil {
		return -1
	}
	return float64(r+g+b) / 3
}

func TestLoadPaletteTheme_BgBaseOverrideDerivesDiffTints(t *testing.T) {
	t.Parallel()

	// Regression: derived diff backgrounds used to be baked into the
	// base palette before user overrides merged, so overriding bg_base
	// on a dark built-in theme kept the built-in theme's dark tints.
	builtin := quickStyle(charmtoneOpts())
	light, err := LoadPaletteTheme("charmtone-panther", Palette{BgBase: "#ffffff"})
	require.NoError(t, err)

	builtinInsert := colorToHex(builtin.Diff.InsertLine.Code.GetBackground())
	builtinDelete := colorToHex(builtin.Diff.DeleteLine.Code.GetBackground())
	insert := colorToHex(light.Diff.InsertLine.Code.GetBackground())
	del := colorToHex(light.Diff.DeleteLine.Code.GetBackground())

	require.NotEqual(t, builtinInsert, insert, "insert background should re-derive from the overridden bg_base")
	require.NotEqual(t, builtinDelete, del, "delete background should re-derive from the overridden bg_base")
	require.Greater(t, luminance(insert), 180.0, "insert background on white should be light, got %s", insert)
	require.Greater(t, luminance(del), 180.0, "delete background on white should be light, got %s", del)
}

func TestLoadPaletteTheme_SuccessOverrideDerivesDiffInsertFg(t *testing.T) {
	t.Parallel()

	// Regression: derived diff foregrounds used to be baked into the
	// base palette, so overriding success on a built-in theme left the
	// insert foreground at the built-in theme's old green.
	s, err := LoadPaletteTheme("gruvbox-dark", Palette{Success: "#ff0000"})
	require.NoError(t, err)
	require.Equal(t, "#ff0000", colorToHex(s.Diff.InsertLine.Symbol.GetForeground()))
}

func TestMergePalette_BgBaseOverrideDerivesLightDiffTints(t *testing.T) {
	t.Parallel()
	p, err := MergePalette("charmtone-panther", Palette{BgBase: "#ffffff"})
	require.NoError(t, err)
	require.Equal(t, "#ffffff", p.BgBase)
	require.Greater(t, luminance(p.DiffInsertCodeBg), 180.0, "diff_insert_code_bg %s should be light on white bg", p.DiffInsertCodeBg)
	require.Greater(t, luminance(p.DiffInsertGutterBg), 180.0, "diff_insert_gutter_bg %s should be light on white bg", p.DiffInsertGutterBg)
	require.Greater(t, luminance(p.DiffDeleteCodeBg), 180.0, "diff_delete_code_bg %s should be light on white bg", p.DiffDeleteCodeBg)
	require.Greater(t, luminance(p.DiffDeleteGutterBg), 180.0, "diff_delete_gutter_bg %s should be light on white bg", p.DiffDeleteGutterBg)
}

func TestMergePalette_SuccessOverrideDerivesDiffInsertFg(t *testing.T) {
	t.Parallel()
	p, err := MergePalette("gruvbox-dark", Palette{Success: "#ff0000"})
	require.NoError(t, err)
	require.Equal(t, "#ff0000", p.DiffInsertFg)
}

func TestMergePalette_CompletesDiffTokens(t *testing.T) {
	t.Parallel()
	p, err := MergePalette("gruvbox-dark", Palette{})
	require.NoError(t, err)
	for _, f := range []struct {
		name string
		got  string
	}{
		{"diff_insert_fg", p.DiffInsertFg},
		{"diff_insert_code_bg", p.DiffInsertCodeBg},
		{"diff_insert_gutter_bg", p.DiffInsertGutterBg},
		{"diff_delete_fg", p.DiffDeleteFg},
		{"diff_delete_code_bg", p.DiffDeleteCodeBg},
		{"diff_delete_gutter_bg", p.DiffDeleteGutterBg},
	} {
		require.NotEmpty(t, f.got, "%s should be derived in a fully resolved palette", f.name)
	}
}

func TestResolveColor_EmptyReturnsFallback(t *testing.T) {
	t.Parallel()
	fallback := lipgloss.Color("#AABBCC")
	result := resolveColor("", fallback)
	require.Equal(t, fallback, result)
}

func TestResolveColor_NonEmptyParsesHex(t *testing.T) {
	t.Parallel()
	fallback := lipgloss.Color("#AABBCC")
	result := resolveColor("#FF0000", fallback)
	require.Equal(t, lipgloss.Color("#FF0000"), result)
	require.NotEqual(t, fallback, result)
}

func TestIsValidColor_ShortHex(t *testing.T) {
	t.Parallel()
	require.True(t, IsValidColor("#f00"))
	require.True(t, IsValidColor("#FFF"))
	require.True(t, IsValidColor("#abc"))
	require.False(t, IsValidColor("#gg0"))
	require.False(t, IsValidColor("#12"))
}

func TestIsValidColor_FullHex(t *testing.T) {
	t.Parallel()
	require.True(t, IsValidColor("#ff0000"))
	require.True(t, IsValidColor("#FF0000"))
	require.True(t, IsValidColor("#aabbcc"))
	require.False(t, IsValidColor("#gggggg"))
	require.False(t, IsValidColor("#12345"))
}

func TestIsValidColor_ANSI16(t *testing.T) {
	t.Parallel()
	require.True(t, IsValidColor("0"))
	require.True(t, IsValidColor("7"))
	require.True(t, IsValidColor("15"))
}

func TestIsValidColor_ANSI256(t *testing.T) {
	t.Parallel()
	require.True(t, IsValidColor("16"))
	require.True(t, IsValidColor("100"))
	require.True(t, IsValidColor("255"))
	require.False(t, IsValidColor("256"))
	require.False(t, IsValidColor("-1"))
}

func TestIsValidColor_CharmtoneNames(t *testing.T) {
	t.Parallel()
	require.True(t, IsValidColor("Charple"))
	require.True(t, IsValidColor("charple"))
	require.True(t, IsValidColor("CHARPLE"))
	require.True(t, IsValidColor("Dolly"))
	require.True(t, IsValidColor("Pepper"))
	require.True(t, IsValidColor("BBQ"))
	require.True(t, IsValidColor("Ash"))      // alias for Sash
	require.True(t, IsValidColor("Charcoal")) // alias for Char
	require.False(t, IsValidColor("Notacolor"))
}

func TestIsValidColor_Invalid(t *testing.T) {
	t.Parallel()
	require.False(t, IsValidColor(""))
	require.False(t, IsValidColor("not-a-color"))
	require.False(t, IsValidColor("red"))
	require.False(t, IsValidColor("#"))
	require.False(t, IsValidColor("256"))
}

func TestParseColor_Hex(t *testing.T) {
	t.Parallel()
	require.Equal(t, "#f00", ParseColor("#f00"))
	require.Equal(t, "#ff0000", ParseColor("#ff0000"))
	require.Equal(t, "#FF0000", ParseColor("#FF0000"))
	require.Empty(t, ParseColor("#xyz"))
}

func TestParseColor_HexNormalizesToCharmtone(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Charple", ParseColor("#6b50ff"))
	require.Equal(t, "Charple", ParseColor("#6B50FF"))
	require.Equal(t, "Pepper", ParseColor("#201f26"))
	require.Equal(t, "Dolly", ParseColor("#ff60ff"))
}

func TestParseColor_ANSI(t *testing.T) {
	t.Parallel()
	require.Equal(t, "0", ParseColor("0"))
	require.Equal(t, "15", ParseColor("15"))
	require.Equal(t, "200", ParseColor("200"))
	require.Equal(t, "255", ParseColor("255"))
	require.Empty(t, ParseColor("256"))
}

func TestParseColor_CharmtoneNames(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Charple", ParseColor("Charple"))

	// Case-insensitive.
	require.Equal(t, ParseColor("charple"), ParseColor("Charple"))
	require.Equal(t, ParseColor("CHARPLE"), ParseColor("Charple"))

	// Aliases resolve to canonical name.
	require.Equal(t, "Sash", ParseColor("Ash"))
	require.Equal(t, "Char", ParseColor("Charcoal"))
}

func TestParseColor_Invalid(t *testing.T) {
	t.Parallel()
	require.Empty(t, ParseColor(""))
	require.Empty(t, ParseColor("not-a-color"))
	require.Empty(t, ParseColor("#xyz"))
	require.Empty(t, ParseColor("999"))
}

func TestPalette_Validate_ANSIColors(t *testing.T) {
	t.Parallel()
	p := Palette{
		Primary: "200",
		BgBase:  "0",
	}
	require.NoError(t, p.Validate())
}

func TestPalette_Validate_CharmtoneNames(t *testing.T) {
	t.Parallel()
	p := Palette{
		Primary: "Charple",
		BgBase:  "Pepper",
		Accent:  "Dolly",
	}
	require.NoError(t, p.Validate())
}

func TestPalette_Validate_MixedFormats(t *testing.T) {
	t.Parallel()
	p := Palette{
		Primary:   "#ff0000",
		Secondary: "Charple",
		Accent:    "100",
		Keyword:   "#f00",
	}
	require.NoError(t, p.Validate())
}

func TestResolveColor_CharmtoneName(t *testing.T) {
	t.Parallel()
	fallback := lipgloss.Color("#000000")
	result := resolveColor("Charple", fallback)
	require.NotEqual(t, fallback, result)
}

func TestResolveColor_ANSI(t *testing.T) {
	t.Parallel()
	fallback := lipgloss.Color("#000000")
	result := resolveColor("200", fallback)
	require.NotEqual(t, fallback, result)
}

func TestTokens(t *testing.T) {
	setTestThemeDirs(t, []string{t.TempDir()})
	for _, name := range BuiltinThemeNames() {
		s, err := LoadTheme(name)
		require.NoError(t, err)
		for _, field := range PaletteFields() {
			require.NotNil(t, s.Tokens.Color(field.Name), "%s in %s", field.Name, name)
		}
	}
	s, err := LoadPaletteTheme("", Palette{Primary: "#123456"})
	require.NoError(t, err)
	for _, tokens := range []*Tokens{s.Tokens, nil} {
		require.Equal(t, lipgloss.Color("#abcdef"), tokens.Color("#abcdef"))
		require.Equal(t, lipgloss.Color("3"), tokens.Color("3"))
		require.NotNil(t, tokens.Color("Charple"))
		require.Nil(t, tokens.Color("primaryy"))
		require.Nil(t, tokens.Color(""))
	}
	require.Equal(t, lipgloss.Color("#123456"), s.Tokens.Color("primary"))
}

func TestTokensInkIsReadable(t *testing.T) {
	setTestThemeDirs(t, []string{t.TempDir()})
	for _, name := range BuiltinThemeNames() {
		s, err := LoadTheme(name)
		require.NoError(t, err)
		for _, fill := range []string{"primary", "success", "warning", "error", "info", "#000000", "#ffffff"} {
			c := s.Tokens.Color(fill)
			require.Greater(t, wcagContrast(s.Tokens.Ink(c), c), minBadgeInkContrast, "%s in %s", fill, name)
		}
	}
}
