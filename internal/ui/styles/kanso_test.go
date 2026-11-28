package styles

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The Kanso themes are adapters of Kanso Matcha v1.3.0. These tests pin the
// semantic roles the adapter consumes and the contrast fixes layered on top
// of quickStyle (light syntax hues are stepped within their families so code
// stays readable on surface-sunken).

func kansoPaletteCases() []struct {
	name    string
	bg      string
	codeBg  string
	palette Palette
} {
	return []struct {
		name    string
		bg      string
		codeBg  string
		palette Palette
	}{
		{
			name:   "kanso-evening-zen",
			bg:     "#171F18",
			codeBg: "#10160F",
			palette: Palette{
				Primary: "#B0C39C", OnPrimary: "#171F18",
				BgBase: "#171F18", BgLeastVisible: "#263326",
				BgLessVisible: "#364735", BgMostVisible: "#4A5B45",
				FgBase: "#E9EEE2", FgSubtle: "#CBD3C2", FgMoreSubtle: "#B2BBAB",
				Separator:   "#3D4A3B",
				Destructive: "#E1ACA4", DestructiveSubtle: "#D68D82",
				Warning: "#D9BD7E", Success: "#D2E4BB", Info: "#A5C5C3",
				DiffInsertFg: "#D2E4BB", DiffInsertCodeBg: "#3B4C35",
				DiffDeleteFg: "#E1ACA4", DiffDeleteCodeBg: "#49332F",
				AnsiBlack: "#171F18", AnsiBrightGreen: "#D2E4BB", AnsiBrightWhite: "#E9EEE2",
			},
		},
		{
			name:   "kanso-morning-matcha",
			bg:     "#F3F1E9",
			codeBg: "#E2DED2",
			palette: Palette{
				Primary: "#626D4F", OnPrimary: "#FAF9F4",
				BgBase: "#F3F1E9", BgLeastVisible: "#E8E5DA",
				BgLessVisible: "#FAF9F4", BgMostVisible: "#D5D0C2",
				FgBase: "#34382F", FgSubtle: "#616359", FgMoreSubtle: "#616359",
				Separator:   "#D5D0C2",
				Destructive: "#944E47", DestructiveSubtle: "#9A514A",
				Warning: "#795E2C", Success: "#5C664A", Info: "#48676B",
				DiffInsertFg: "#5C664A", DiffInsertCodeBg: "#DCE2D1",
				DiffDeleteFg: "#914B45", DiffDeleteCodeBg: "#EAD8D2",
				AnsiBlack: "#34382F", AnsiBrightGreen: "#89977A", AnsiBrightWhite: "#FAF9F4",
			},
		},
	}
}

func TestKansoThemes_RegisterAndLoad(t *testing.T) {
	t.Parallel()
	names := BuiltinThemeNames()
	for _, tc := range kansoPaletteCases() {
		require.Contains(t, names, tc.name)
		require.True(t, IsBuiltinTheme(tc.name))

		s, err := LoadTheme(tc.name)
		require.NoError(t, err)
		require.Equal(t, strings.ToLower(tc.bg), colorToHex(s.Background))
		require.Equal(t, strings.ToLower(tc.palette.Primary), colorToHex(s.WorkingGradFromColor))
	}
}

func TestKansoThemes_PaletteTokens(t *testing.T) {
	t.Parallel()
	for _, tc := range kansoPaletteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ThemePalette(tc.name)
			require.NoError(t, err)
			for _, field := range PaletteFields() {
				want := field.Get(tc.palette)
				if want == "" {
					continue
				}
				require.Equal(t, strings.ToLower(want), field.Get(got), "palette.%s", field.Name)
			}
		})
	}
}

func TestKansoThemes_CodeWells(t *testing.T) {
	t.Parallel()
	for _, tc := range kansoPaletteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, err := LoadTheme(tc.name)
			require.NoError(t, err)

			// markdown.json binds code and code-bg to text-primary and
			// surface-sunken, in all three markdown variants.
			bg := strings.ToLower(tc.codeBg)
			require.Equal(t, bg, *s.Markdown.Code.BackgroundColor)
			require.Equal(t, bg, *s.PlanMarkdown.Code.BackgroundColor)
			require.Equal(t, bg, *s.QuietMarkdown.Code.BackgroundColor)
			require.Equal(t, bg, *s.QuietMarkdown.CodeBlock.BackgroundColor)

			require.NotNil(t, s.Markdown.CodeBlock.Chroma)
			require.Equal(t, bg, *s.Markdown.CodeBlock.Chroma.Background.BackgroundColor)
		})
	}
}

func TestKansoThemes_SyntaxContrastOnCodeBackground(t *testing.T) {
	t.Parallel()
	for _, tc := range kansoPaletteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, err := LoadTheme(tc.name)
			require.NoError(t, err)
			chroma := s.Markdown.CodeBlock.Chroma
			require.NotNil(t, chroma)

			// Every chroma foreground that host themes may set must clear
			// WCAG AA on the surface-sunken code well.
			for _, field := range SyntaxFields() {
				color := field.Style(chroma).Color
				if color == nil {
					continue
				}
				require.GreaterOrEqual(t, contrastRatio(*color, tc.codeBg), 4.5,
					"syntax.%s on %s", field.Name, tc.codeBg)
			}
		})
	}
}

func TestKansoThemes_BadgeContrast(t *testing.T) {
	t.Parallel()
	for _, tc := range kansoPaletteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, err := LoadTheme(tc.name)
			require.NoError(t, err)
			p, err := ThemePalette(tc.name)
			require.NoError(t, err)

			// Bold badges and banners need 3:1; ordinary text needs 4.5:1.
			for _, pair := range []struct {
				name        string
				fg, bg      string
				minContrast float64
			}{
				{"h1", *s.Markdown.H1.Color, p.Primary, 4.5},
				{"plan badge", colorToHex(s.Status.ModeBadgePlan.GetForeground()), p.Primary, 4.5},
				{"plan banner", colorToHex(s.Status.ModeBannerPlan.GetForeground()), p.PlanMoreSubtle, 3},
				{"warning pill", colorToHex(s.Status.WarnIndicator.GetForeground()), p.Warning, 3},
				{"sysadmin banner", colorToHex(s.Status.ModeBannerSysadmin.GetForeground()), p.DestructiveSubtle, 3},
				{"error toast", colorToHex(s.Status.ErrorMessage.GetForeground()), p.Error, 4.5},
				{"file picker selection", colorToHex(s.FilePicker.Selected.GetForeground()), p.Primary, 4.5},
				{"hook rewritten", colorToHex(s.Tool.HookRewrote.GetForeground()), p.BgBase, 4.5},
			} {
				require.GreaterOrEqual(t, contrastRatio(pair.fg, pair.bg), pair.minContrast, pair.name)
			}
		})
	}
}
