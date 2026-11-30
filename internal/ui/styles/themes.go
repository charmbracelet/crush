package styles

import (
	"fmt"
	"image/color"
	"log/slog"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/tone"
)

// ThemeKeyForProvider returns a stable identifier for the theme
// associated with the given provider ID. Providers that share a theme
// yield the same key, so callers can cheaply detect when switching
// providers would not actually change the active theme and skip the
// expensive style rebuild. This is the single source of truth for the
// provider-to-theme mapping; [ThemeForProvider] builds on it.
func ThemeKeyForProvider(providerID string) string {
	switch providerID {
	case "hyper":
		return "hyper"
	default:
		return "default"
	}
}

// ThemeForProvider returns the Styles associated with the given provider
// ID. Unknown or empty provider IDs yield the default Murasaki Ink theme.
func ThemeForProvider(providerID string) Styles {
	return ThemeForKey(ThemeKeyForProvider(providerID))
}

// ThemeForKey returns the Styles for a key returned by
// [ThemeKeyForProvider]. Unknown keys yield the default Murasaki Ink theme.
func ThemeForKey(key string) Styles {
	switch key {
	case "hyper":
		return HypercrushObsidiana()
	default:
		return MurasakiInk()
	}
}

// CharmtonePantera returns the Charmtone dark theme.
func CharmtonePantera() Styles {
	return charmtoneOverrides(quickStyle(charmtoneOpts()))
}

// charmtoneOpts returns the quickStyleOpts for the Charmtone dark theme,
// using colors from the upstream charmbracelet/x/exp/charmtone package.
func charmtoneOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   tone.Charple,
		secondary: tone.Dolly,
		accent:    tone.Bok,
		keyword:   tone.Blush,

		fgBase:       tone.Sash,
		fgMoreSubtle: tone.Squid,
		fgSubtle:     tone.Smoke,
		fgMostSubtle: tone.Oyster,

		onPrimary: tone.Butter,

		bgBase:         tone.Pepper,
		bgLeastVisible: tone.BBQ,
		bgLessVisible:  tone.Char,
		bgMostVisible:  tone.Iron,

		separator: tone.Char,

		destructive:       tone.Coral,
		destructiveSubtle: tone.Salmon,
		error:             tone.Sriracha,
		warningSubtle:     tone.Zest,
		warning:           tone.Mustard,
		attention:         tone.Tang,
		busy:              tone.Citron,
		info:              tone.Malibu,
		infoMoreSubtle:    tone.Sardine,
		infoMostSubtle:    tone.Damson,
		success:           tone.Julep,
		successMoreSubtle: tone.Bok,
		successMostSubtle: tone.Guac,
		yolo:              tone.Zest,
		plan:              tone.Charple,
		planMoreSubtle:    tone.Hazy,

		// Muted diff foreground hues; the backgrounds derive from these
		// over bgBase.
		diffInsertFg: lipgloss.Color("#629657"),
		diffDeleteFg: lipgloss.Color("#a45c59"),

		button:         tone.Dolly,
		buttonSubtle:   tone.Char,
		buttonInactive: tone.Iron,
		buttonHovered:  tone.Oyster,
		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible Charmtone colors.
		ansiBlack:   tone.BBQ,
		ansiRed:     tone.Coral,
		ansiGreen:   tone.Guac,
		ansiYellow:  tone.Mustard,
		ansiBlue:    tone.Charple,
		ansiMagenta: tone.Dolly,
		ansiCyan:    tone.Malibu,
		ansiWhite:   tone.Smoke,

		ansiBrightBlack:   tone.Iron,
		ansiBrightRed:     tone.Tuna,
		ansiBrightGreen:   tone.Julep,
		ansiBrightYellow:  tone.Zest,
		ansiBrightBlue:    tone.Guppy,
		ansiBrightMagenta: tone.Blush,
		ansiBrightCyan:    tone.Sardine,
		ansiBrightWhite:   tone.Salt,
	}
}

// charmtoneOverrides applies Charmtone-specific tweaks that don't fit the
// token model of [quickStyleOpts].
func charmtoneOverrides(s Styles) Styles {
	// Bang ! prompt overrides - use Salt/Hazy/Larple colors.
	s.Editor.PromptBangIconFocused = s.Editor.PromptBangIconFocused.
		Foreground(tone.Salt).
		Background(tone.Hazy)
	s.Editor.PromptBangDotsFocused = s.Editor.PromptBangDotsFocused.
		Foreground(tone.Hazy)
	s.Editor.PromptBangDotsBlurred = s.Editor.PromptBangDotsBlurred.
		Foreground(tone.Larple)

	// Shell bar/prompt overrides - use Charple/Iron/Hazy colors.
	s.Messages.ShellBarFocused = s.Messages.ShellBarFocused.
		BorderForeground(tone.Charple)
	s.Messages.ShellBarBlurred = s.Messages.ShellBarBlurred.
		BorderForeground(tone.Iron)
	s.Messages.ShellPrompt = s.Messages.ShellPrompt.
		Foreground(tone.Hazy)
	s.Messages.ShellPromptBlurred = s.Messages.ShellPromptBlurred.
		Foreground(tone.Hazy)

	// Restore the original Charmtone syntax-highlight and markdown colors
	// where the generic quickStyle token choices diverge from the palette
	// this theme has always used.
	chroma := s.Markdown.CodeBlock.Chroma
	if chroma != nil {
		chroma.CommentPreproc.Color = hex(tone.Bengal)
		chroma.KeywordReserved.Color = hex(tone.Pony)
		chroma.KeywordNamespace.Color = hex(tone.Pony)
		chroma.KeywordType.Color = hex(tone.Guppy)
		chroma.Operator.Color = hex(tone.Salmon)
		chroma.NameTag.Color = hex(tone.Mauve)
		chroma.NameAttribute.Color = hex(tone.Hazy)
		chroma.NameClass.Color = hex(tone.Salt)
		chroma.LiteralString.Color = hex(tone.Cumin)
	}
	s.Markdown.Link.Color = hex(tone.Zinc)
	s.Markdown.Image.Color = hex(tone.Cheeky)

	// The ◆ hypercredit symbol inside subdued text (e.g. savings
	// suffixes) uses Mochi so it stays visible against its surroundings.
	s.Messages.SubduedHypercreditIcon = s.Messages.SubduedHypercreditIcon.
		Foreground(tone.Violet)

	return s
}

// HypercrushObsidiana returns the Hypercrush dark theme.
func HypercrushObsidiana() Styles {
	return CharmtonePantera()
}

// murasakiInkOpts returns the Murasaki Ink palette: a warm charcoal ground,
// washi-warm ink and a single muted violet seal. Signal hues are desaturated
// and reserved for deviations, so none of them competes with the accent.
func murasakiInkOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#A898EE"), // ink-violet seal
		secondary: lipgloss.Color("#C4B5F5"), // pale violet, gradients only
		accent:    lipgloss.Color("#A898EE"),
		keyword:   lipgloss.Color("#BCA9F2"),

		fgBase:       lipgloss.Color("#E8E3DA"), // ink-1
		fgSubtle:     lipgloss.Color("#A8A29A"), // ink-2
		fgMoreSubtle: lipgloss.Color("#6E6860"), // ink-3
		fgMostSubtle: lipgloss.Color("#4A463F"), // ink-4, meta only

		onPrimary: lipgloss.Color("#161513"),

		bgBase:         lipgloss.Color("#161513"), // ground
		bgLeastVisible: lipgloss.Color("#1E1C1A"), // surface
		bgLessVisible:  lipgloss.Color("#282521"), // raised
		bgMostVisible:  lipgloss.Color("#34302A"),

		separator: lipgloss.Color("#34312C"),

		destructive:       lipgloss.Color("#D9645A"),
		destructiveSubtle: lipgloss.Color("#8A4038"),
		error:             lipgloss.Color("#D9645A"), // rust
		warningSubtle:     lipgloss.Color("#B0802F"),
		warning:           lipgloss.Color("#D9A441"), // ochre
		attention:         lipgloss.Color("#D9A441"),
		busy:              lipgloss.Color("#A898EE"),
		info:              lipgloss.Color("#9AA9C4"),
		infoMoreSubtle:    lipgloss.Color("#6B7891"),
		infoMostSubtle:    lipgloss.Color("#454E60"),
		success:           lipgloss.Color("#8FB98B"), // sage
		successMoreSubtle: lipgloss.Color("#6D936A"),
		successMostSubtle: lipgloss.Color("#5C7F59"),
		yolo:              lipgloss.Color("#D9A441"),
		plan:              lipgloss.Color("#A898EE"),
		planMoreSubtle:    lipgloss.Color("#342D52"), // accent-fill

		diffInsertFg:       lipgloss.Color("#8FB98B"),
		diffInsertCodeBg:   lipgloss.Color("#1E2A1C"),
		diffInsertGutterBg: lipgloss.Color("#172019"),
		diffDeleteFg:       lipgloss.Color("#D9645A"),
		diffDeleteCodeBg:   lipgloss.Color("#2A1A18"),
		diffDeleteGutterBg: lipgloss.Color("#201413"),

		button:         lipgloss.Color("#A898EE"),
		buttonSubtle:   lipgloss.Color("#282521"),
		buttonInactive: lipgloss.Color("#4A463F"),
		buttonHovered:  lipgloss.Color("#C4B5F5"),

		ansiBlack:   lipgloss.Color("#161513"),
		ansiRed:     lipgloss.Color("#D9645A"),
		ansiGreen:   lipgloss.Color("#8FB98B"),
		ansiYellow:  lipgloss.Color("#D9A441"),
		ansiBlue:    lipgloss.Color("#A898EE"),
		ansiMagenta: lipgloss.Color("#B9A0E8"),
		ansiCyan:    lipgloss.Color("#8FA9B8"),
		ansiWhite:   lipgloss.Color("#A8A29A"),

		ansiBrightBlack:   lipgloss.Color("#34312C"),
		ansiBrightRed:     lipgloss.Color("#E8837A"),
		ansiBrightGreen:   lipgloss.Color("#A9CCA5"),
		ansiBrightYellow:  lipgloss.Color("#EBC06A"),
		ansiBrightBlue:    lipgloss.Color("#C4B5F5"),
		ansiBrightMagenta: lipgloss.Color("#D3BEF5"),
		ansiBrightCyan:    lipgloss.Color("#AEC7D4"),
		ansiBrightWhite:   lipgloss.Color("#E8E3DA"),
	}
}

// murasakiInkOverrides retints the two home styles that quickStyle derives
// from status and surface roles rather than from the accent token.
func murasakiInkOverrides(s Styles) Styles {
	o := murasakiInkOpts()
	s = legibleBadges(s, o)
	s.FirstScreen.Dot = s.FirstScreen.Dot.Foreground(o.primary)
	s.FirstScreen.InputEdge = s.FirstScreen.InputEdge.BorderForeground(o.separator)
	return s
}

// MurasakiInk returns the Murasaki Ink dark theme: warm charcoal ground,
// washi-warm ink and a single muted violet seal. It is the default theme.
func MurasakiInk() Styles {
	return murasakiInkOverrides(quickStyle(murasakiInkOpts()))
}

// murasakiInkLightOpts returns the Murasaki Ink light palette: washi paper
// ground, sumi ink and the same violet seal deepened for a light ground.
func murasakiInkLightOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#6A4BC0"), // deepened ink-violet seal
		secondary: lipgloss.Color("#9B86E0"), // pale violet, gradients only
		accent:    lipgloss.Color("#6A4BC0"),
		keyword:   lipgloss.Color("#7E5FD6"),

		fgBase:       lipgloss.Color("#2A2622"), // sumi ink
		fgSubtle:     lipgloss.Color("#575146"),
		fgMoreSubtle: lipgloss.Color("#857E70"),
		fgMostSubtle: lipgloss.Color("#A79F90"),

		onPrimary: lipgloss.Color("#FFFFFF"),

		bgBase:         lipgloss.Color("#F3EFE6"), // washi paper
		bgLeastVisible: lipgloss.Color("#FBF8F1"), // surface
		bgLessVisible:  lipgloss.Color("#FDFBF6"), // raised
		bgMostVisible:  lipgloss.Color("#E9E2D3"),

		separator: lipgloss.Color("#D5CCBB"),

		destructive:       lipgloss.Color("#A93F35"),
		destructiveSubtle: lipgloss.Color("#C98D85"),
		error:             lipgloss.Color("#A93F35"),
		warningSubtle:     lipgloss.Color("#C9A25A"),
		warning:           lipgloss.Color("#8A6410"),
		attention:         lipgloss.Color("#8A6410"),
		busy:              lipgloss.Color("#6A4BC0"),
		info:              lipgloss.Color("#46587C"),
		infoMoreSubtle:    lipgloss.Color("#71809B"),
		infoMostSubtle:    lipgloss.Color("#A9B2C4"),
		success:           lipgloss.Color("#4E7A46"),
		successMoreSubtle: lipgloss.Color("#7AA672"),
		successMostSubtle: lipgloss.Color("#A9C4A2"),
		yolo:              lipgloss.Color("#8A6410"),
		plan:              lipgloss.Color("#6A4BC0"),
		planMoreSubtle:    lipgloss.Color("#E3DAF9"), // selection fill

		diffInsertFg:       lipgloss.Color("#3F6B37"),
		diffInsertCodeBg:   lipgloss.Color("#DCE8D4"),
		diffInsertGutterBg: lipgloss.Color("#D2E2C8"),
		diffDeleteFg:       lipgloss.Color("#A93F35"),
		diffDeleteCodeBg:   lipgloss.Color("#F2DCD6"),
		diffDeleteGutterBg: lipgloss.Color("#EBD2CC"),

		button:         lipgloss.Color("#6A4BC0"),
		buttonSubtle:   lipgloss.Color("#E9E2D3"),
		buttonInactive: lipgloss.Color("#A79F90"),
		buttonHovered:  lipgloss.Color("#8B6FD9"),

		ansiBlack:   lipgloss.Color("#2A2622"),
		ansiRed:     lipgloss.Color("#A93F35"),
		ansiGreen:   lipgloss.Color("#4E7A46"),
		ansiYellow:  lipgloss.Color("#8A6410"),
		ansiBlue:    lipgloss.Color("#4C5FA8"),
		ansiMagenta: lipgloss.Color("#7A4FA8"),
		ansiCyan:    lipgloss.Color("#3E7A86"),
		ansiWhite:   lipgloss.Color("#A79F90"),

		ansiBrightBlack:   lipgloss.Color("#857E70"),
		ansiBrightRed:     lipgloss.Color("#C4574C"),
		ansiBrightGreen:   lipgloss.Color("#63975A"),
		ansiBrightYellow:  lipgloss.Color("#A87F1A"),
		ansiBrightBlue:    lipgloss.Color("#5F77C4"),
		ansiBrightMagenta: lipgloss.Color("#9668C4"),
		ansiBrightCyan:    lipgloss.Color("#4E93A0"),
		ansiBrightWhite:   lipgloss.Color("#FBF8F1"),
	}
}

// MurasakiInkLight returns the Murasaki Ink light theme, the washi
// counterpart of [MurasakiInk].
func MurasakiInkLight() Styles {
	return murasakiInkLightOverrides(quickStyle(murasakiInkLightOpts()))
}

// murasakiInkLightOverrides applies the same home retints as the dark
// theme, from the light palette.
func murasakiInkLightOverrides(s Styles) Styles {
	o := murasakiInkLightOpts()
	s = legibleBadges(s, o)
	s.FirstScreen.Dot = s.FirstScreen.Dot.Foreground(o.primary)
	s.FirstScreen.InputEdge = s.FirstScreen.InputEdge.BorderForeground(o.separator)
	return s
}

// gruvboxDarkOpts returns the quickStyleOpts for the Gruvbox Dark theme,
// using canonical colors from the morhetz/gruvbox palette.
func gruvboxDarkOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#fabd2f"), // yellow
		secondary: lipgloss.Color("#d3869b"), // purple
		accent:    lipgloss.Color("#b8bb26"), // green
		keyword:   lipgloss.Color("#fe8019"), // orange

		fgBase:       lipgloss.Color("#ebdbb2"), // fg
		fgMoreSubtle: lipgloss.Color("#a89984"), // fg4/gray
		fgSubtle:     lipgloss.Color("#bdae93"), // fg3
		fgMostSubtle: lipgloss.Color("#928374"), // gray

		onPrimary: lipgloss.Color("#282828"), // bg on primary

		bgBase:         lipgloss.Color("#282828"), // bg
		bgLeastVisible: lipgloss.Color("#3c3836"), // bg1
		bgLessVisible:  lipgloss.Color("#504945"), // bg2
		bgMostVisible:  lipgloss.Color("#665c54"), // bg3

		separator: lipgloss.Color("#504945"), // bg2

		destructive:       lipgloss.Color("#fb4934"), // red bright
		destructiveSubtle: lipgloss.Color("#fe8019"), // orange bright, a lighter fill
		error:             lipgloss.Color("#cc241d"), // red dark
		warningSubtle:     lipgloss.Color("#fabd2f"), // yellow bright
		warning:           lipgloss.Color("#d79921"), // yellow dark
		attention:         lipgloss.Color("#fe8019"), // orange
		busy:              lipgloss.Color("#fabd2f"), // yellow bright
		info:              lipgloss.Color("#83a598"), // blue bright
		infoMoreSubtle:    lipgloss.Color("#83a598"), // blue bright
		infoMostSubtle:    lipgloss.Color("#458588"), // blue dark
		success:           lipgloss.Color("#b8bb26"), // green bright
		successMoreSubtle: lipgloss.Color("#b8bb26"), // green bright
		successMostSubtle: lipgloss.Color("#8ec07c"), // aqua bright

		yolo:           lipgloss.Color("#fabd2f"), // yellow bright
		plan:           lipgloss.Color("#d3869b"), // purple
		planMoreSubtle: lipgloss.Color("#665c54"), // bg3

		// Diff colors derive from success/destructive over bgBase.

		button:         lipgloss.Color("#d3869b"), // purple
		buttonSubtle:   lipgloss.Color("#504945"), // bg2
		buttonInactive: lipgloss.Color("#665c54"), // bg3
		buttonHovered:  lipgloss.Color("#928374"), // gray

		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible Gruvbox colors.
		ansiBlack:   lipgloss.Color("#282828"),
		ansiRed:     lipgloss.Color("#cc241d"),
		ansiGreen:   lipgloss.Color("#98971a"),
		ansiYellow:  lipgloss.Color("#d79921"),
		ansiBlue:    lipgloss.Color("#458588"),
		ansiMagenta: lipgloss.Color("#b16286"),
		ansiCyan:    lipgloss.Color("#689d6a"),
		ansiWhite:   lipgloss.Color("#a89984"),

		ansiBrightBlack:   lipgloss.Color("#928374"),
		ansiBrightRed:     lipgloss.Color("#fb4934"),
		ansiBrightGreen:   lipgloss.Color("#b8bb26"),
		ansiBrightYellow:  lipgloss.Color("#fabd2f"),
		ansiBrightBlue:    lipgloss.Color("#83a598"),
		ansiBrightMagenta: lipgloss.Color("#d3869b"),
		ansiBrightCyan:    lipgloss.Color("#8ec07c"),
		ansiBrightWhite:   lipgloss.Color("#ebdbb2"),
	}
}

// gruvboxDarkOverrides applies Gruvbox-specific tweaks on top of the
// token-driven base styles.
func gruvboxDarkOverrides(s Styles) Styles {
	// The shared quickStyle renders inline code as the destructive
	// (bright red) color on the code background. In Gruvbox that pairing
	// (#fb4934 on #504945) is only ~2.6:1 contrast, which is hard to
	// read. Use Gruvbox orange on the darkest background instead, which
	// keeps a warm "code" feel while clearing WCAG AA (~5.8:1).
	s.Markdown.Code.Color = hex(lipgloss.Color("#fe8019"))
	s.Markdown.Code.BackgroundColor = hex(lipgloss.Color("#282828"))
	return s
}

// rosePineOpts returns the quickStyleOpts for the Rose pine base theme variant,
// using canonical colors from the rose-pine/rose-pine-theme palette.
func rosePineOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#c4a7e7"), // iris
		secondary: lipgloss.Color("#ebbcba"), // rose
		accent:    lipgloss.Color("#9ccfd8"), // foam
		keyword:   lipgloss.Color("#eb6f92"), // love

		fgBase:       lipgloss.Color("#e0def4"), // text
		fgMoreSubtle: lipgloss.Color("#6e6a86"), // muted
		fgSubtle:     lipgloss.Color("#908caa"), // subtle
		fgMostSubtle: lipgloss.Color("#524f67"), // highlight_high

		onPrimary: lipgloss.Color("#1d1923"),

		bgBase:         lipgloss.Color("#191724"), // base
		bgLeastVisible: lipgloss.Color("#23212e"),
		bgLessVisible:  lipgloss.Color("#2f2d3b"),
		bgMostVisible:  lipgloss.Color("#3f3d4c"),

		separator: lipgloss.Color("#2f2d3b"),

		destructive:       lipgloss.Color("#eb6f92"), // love
		destructiveSubtle: lipgloss.Color("#ebbcba"), // rose, brighter than love
		error:             lipgloss.Color("#eb6f92"), // love
		warningSubtle:     lipgloss.Color("#bf9662"),
		warning:           lipgloss.Color("#f6c177"), // gold
		attention:         lipgloss.Color("#f6c177"), // gold
		busy:              lipgloss.Color("#f6c177"), // gold
		info:              lipgloss.Color("#31748f"), // pine
		infoMoreSubtle:    lipgloss.Color("#4b6a7f"),
		infoMostSubtle:    lipgloss.Color("#46596d"),
		success:           lipgloss.Color("#31748f"), // pine
		successMoreSubtle: lipgloss.Color("#4c6e84"),
		successMostSubtle: lipgloss.Color("#485f72"),

		yolo:           lipgloss.Color("#f6c177"), // gold
		plan:           lipgloss.Color("#c4a7e7"), // iris
		planMoreSubtle: lipgloss.Color("#3f3d4c"),

		// Muted diff foreground hues; the backgrounds derive from these
		// over bgBase.
		diffInsertFg: lipgloss.Color("#31748f"), // pine
		diffDeleteFg: lipgloss.Color("#eb6f92"), // love

		button:         lipgloss.Color("#ebbcba"), // rose
		buttonSubtle:   lipgloss.Color("#2f2d3b"),
		buttonInactive: lipgloss.Color("#3f3d4c"),
		buttonHovered:  lipgloss.Color("#e8c6ca"),

		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible Rosé Pine colors.
		ansiBlack:   lipgloss.Color("#191724"),
		ansiRed:     lipgloss.Color("#eb6f92"),
		ansiGreen:   lipgloss.Color("#31748f"),
		ansiYellow:  lipgloss.Color("#f6c177"),
		ansiBlue:    lipgloss.Color("#31748f"),
		ansiMagenta: lipgloss.Color("#ebbcba"),
		ansiCyan:    lipgloss.Color("#9ccfd8"),
		ansiWhite:   lipgloss.Color("#908caa"),

		ansiBrightBlack:   lipgloss.Color("#524f67"),
		ansiBrightRed:     lipgloss.Color("#f092ac"),
		ansiBrightGreen:   lipgloss.Color("#6295aa"),
		ansiBrightYellow:  lipgloss.Color("#f8d098"),
		ansiBrightBlue:    lipgloss.Color("#6295aa"),
		ansiBrightMagenta: lipgloss.Color("#f0cccb"),
		ansiBrightCyan:    lipgloss.Color("#b4dbe1"),
		ansiBrightWhite:   lipgloss.Color("#e0def4"),
	}
}

// rosePineMoonOpts returns the quickStyleOpts for the Rose pine moon theme variant,
// using canonical colors from the rose-pine/rose-pine-theme palette.
func rosePineMoonOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#c4a7e7"), // iris
		secondary: lipgloss.Color("#ea9a97"), // rose
		accent:    lipgloss.Color("#9ccfd8"), // foam
		keyword:   lipgloss.Color("#eb6f92"), // love

		fgBase:       lipgloss.Color("#e0def4"), // text
		fgMoreSubtle: lipgloss.Color("#6e6a86"), // muted
		fgSubtle:     lipgloss.Color("#908caa"), // subtle
		fgMostSubtle: lipgloss.Color("#56526e"), // highlight_high

		onPrimary: lipgloss.Color("#1d1923"),

		bgBase:         lipgloss.Color("#232136"), // base
		bgLeastVisible: lipgloss.Color("#2c2a40"),
		bgLessVisible:  lipgloss.Color("#38364b"),
		bgMostVisible:  lipgloss.Color("#47455a"),

		separator: lipgloss.Color("#38364b"),

		destructive:       lipgloss.Color("#eb6f92"), // love
		destructiveSubtle: lipgloss.Color("#ebbcba"), // rose, brighter than love
		error:             lipgloss.Color("#eb6f92"), // love
		warningSubtle:     lipgloss.Color("#c19967"),
		warning:           lipgloss.Color("#f6c177"), // gold
		attention:         lipgloss.Color("#f6c177"), // gold
		busy:              lipgloss.Color("#f6c177"), // gold
		info:              lipgloss.Color("#3e8fb0"), // pine
		infoMoreSubtle:    lipgloss.Color("#547a96"),
		infoMostSubtle:    lipgloss.Color("#4f677f"),
		success:           lipgloss.Color("#3e8fb0"), // pine
		successMoreSubtle: lipgloss.Color("#467490"),
		successMostSubtle: lipgloss.Color("#516d86"),

		yolo:           lipgloss.Color("#f6c177"), // gold
		plan:           lipgloss.Color("#c4a7e7"), // iris
		planMoreSubtle: lipgloss.Color("#47455a"),

		// Muted diff foreground hues; the backgrounds derive from these
		// over bgBase.
		diffInsertFg: lipgloss.Color("#3e8fb0"), // pine
		diffDeleteFg: lipgloss.Color("#eb6f92"), // love

		button:         lipgloss.Color("#ea9a97"), // rose
		buttonSubtle:   lipgloss.Color("#38364b"),
		buttonInactive: lipgloss.Color("#47455a"),
		buttonHovered:  lipgloss.Color("#e7adb1"),

		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible Rosé Pine colors.
		ansiBlack:   lipgloss.Color("#232136"),
		ansiRed:     lipgloss.Color("#eb6f92"),
		ansiGreen:   lipgloss.Color("#3e8fb0"),
		ansiYellow:  lipgloss.Color("#f6c177"),
		ansiBlue:    lipgloss.Color("#3e8fb0"),
		ansiMagenta: lipgloss.Color("#ea9a97"),
		ansiCyan:    lipgloss.Color("#9ccfd8"),
		ansiWhite:   lipgloss.Color("#908caa"),

		ansiBrightBlack:   lipgloss.Color("#56526e"),
		ansiBrightRed:     lipgloss.Color("#f092ac"),
		ansiBrightGreen:   lipgloss.Color("#6caac3"),
		ansiBrightYellow:  lipgloss.Color("#f8d098"),
		ansiBrightBlue:    lipgloss.Color("#6caac3"),
		ansiBrightMagenta: lipgloss.Color("#efb2b0"),
		ansiBrightCyan:    lipgloss.Color("#b4dbe1"),
		ansiBrightWhite:   lipgloss.Color("#e0def4"),
	}
}

// rosePineDawnOpts returns the quickStyleOpts for the Rose pine dawn theme variant,
// using canonical colors from the rose-pine/rose-pine-theme palette.
//
// Text and subtle tones step one shade deeper than the variant's own, so
// they stay readable on a light background.
func rosePineDawnOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#907aa9"), // iris
		secondary: lipgloss.Color("#d7827e"), // rose
		accent:    lipgloss.Color("#56949f"), // foam
		keyword:   lipgloss.Color("#b4637a"), // love

		fgBase:       lipgloss.Color("#464261"), // text
		fgMoreSubtle: lipgloss.Color("#797593"), // subtle
		fgSubtle:     lipgloss.Color("#575279"), // text
		fgMostSubtle: lipgloss.Color("#9893a5"), // muted

		onPrimary: lipgloss.Color("#161219"),

		bgBase:         lipgloss.Color("#faf4ed"), // base
		bgLeastVisible: lipgloss.Color("#f2e9e1"), // overlay
		bgLessVisible:  lipgloss.Color("#dfdad9"), // highlight_med
		bgMostVisible:  lipgloss.Color("#cecacd"), // highlight_high

		separator: lipgloss.Color("#cecacd"), // highlight_high

		destructive:       lipgloss.Color("#b4637a"), // love
		destructiveSubtle: lipgloss.Color("#d7827e"), // rose, brighter than love
		error:             lipgloss.Color("#b4637a"), // love
		// Gold is too light for text on base, so the muted golds below are
		// darkened; bright gold stays for badge fills, which write dark ink.
		warningSubtle:     lipgloss.Color("#9c6a2b"),
		warning:           lipgloss.Color("#ea9d34"), // gold
		attention:         lipgloss.Color("#9c6a2b"),
		busy:              lipgloss.Color("#ea9d34"), // gold
		info:              lipgloss.Color("#286983"), // pine
		infoMoreSubtle:    lipgloss.Color("#56949f"), // foam
		infoMostSubtle:    lipgloss.Color("#56949f"), // foam
		success:           lipgloss.Color("#286983"), // pine
		successMoreSubtle: lipgloss.Color("#56949f"), // foam
		successMostSubtle: lipgloss.Color("#56949f"), // foam

		yolo:           lipgloss.Color("#ea9d34"), // gold
		plan:           lipgloss.Color("#907aa9"), // iris
		planMoreSubtle: lipgloss.Color("#cecacd"), // highlight_high

		// Muted diff foreground hues; the backgrounds derive from these
		// over bgBase.
		diffInsertFg: lipgloss.Color("#286983"), // pine
		diffDeleteFg: lipgloss.Color("#b4637a"), // love

		button:         lipgloss.Color("#d7827e"), // rose
		buttonSubtle:   lipgloss.Color("#dfdad9"), // highlight_med
		buttonInactive: lipgloss.Color("#cecacd"), // highlight_high
		buttonHovered:  lipgloss.Color("#b3757d"),

		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible Rosé Pine colors.
		ansiBlack:   lipgloss.Color("#faf4ed"),
		ansiRed:     lipgloss.Color("#b4637a"),
		ansiGreen:   lipgloss.Color("#286983"),
		ansiYellow:  lipgloss.Color("#9c6a2b"),
		ansiBlue:    lipgloss.Color("#286983"),
		ansiMagenta: lipgloss.Color("#907aa9"),
		ansiCyan:    lipgloss.Color("#56949f"),
		ansiWhite:   lipgloss.Color("#797593"),

		ansiBrightBlack:   lipgloss.Color("#9893a5"),
		ansiBrightRed:     lipgloss.Color("#894b5d"),
		ansiBrightGreen:   lipgloss.Color("#1e5064"),
		ansiBrightYellow:  lipgloss.Color("#8a5f24"),
		ansiBrightBlue:    lipgloss.Color("#1e5064"),
		ansiBrightMagenta: lipgloss.Color("#7d6598"),
		ansiBrightCyan:    lipgloss.Color("#417079"),
		ansiBrightWhite:   lipgloss.Color("#464261"),
	}
}

// keanuOpts returns the quickStyleOpts for the Keanu theme, a black
// terminal with phosphor-green text in the spirit of the Matrix films'
// digital rain. Statuses keep their conventional hues (red for
// errors, amber for warnings) so they stay readable against the green.
func keanuOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#00ff41"), // neon green
		secondary: lipgloss.Color("#7dffa6"), // pale phosphor green
		accent:    lipgloss.Color("#00d78f"), // spring green
		keyword:   lipgloss.Color("#c8ff4d"), // electric lime

		fgBase:       lipgloss.Color("#00ff41"), // neon green text
		fgMoreSubtle: lipgloss.Color("#00a838"), // dim green
		fgSubtle:     lipgloss.Color("#00d447"), // mid green
		fgMostSubtle: lipgloss.Color("#008a30"), // faintest green

		onPrimary: lipgloss.Color("#001507"), // near-black ink on bright chips

		bgBase:         lipgloss.Color("#000000"), // pure black terminal
		bgLeastVisible: lipgloss.Color("#0e2415"), // darkest green surface
		bgLessVisible:  lipgloss.Color("#183c22"), // elevated green surface
		bgMostVisible:  lipgloss.Color("#24572f"), // brightest green surface

		separator: lipgloss.Color("#183c22"), // elevated green surface

		destructive:       lipgloss.Color("#ff5252"), // bright red
		destructiveSubtle: lipgloss.Color("#ff7a7a"), // bright red, softened
		error:             lipgloss.Color("#d43d3d"), // deep red
		warningSubtle:     lipgloss.Color("#d7f75b"), // lime
		warning:           lipgloss.Color("#b8d43d"), // dark lime
		attention:         lipgloss.Color("#ff9f43"), // amber
		busy:              lipgloss.Color("#c8ff4d"), // electric lime
		info:              lipgloss.Color("#00d9c3"), // teal
		infoMoreSubtle:    lipgloss.Color("#00b3a1"), // mid teal
		infoMostSubtle:    lipgloss.Color("#008f7f"), // dark teal
		success:           lipgloss.Color("#00ff41"), // neon green
		successMoreSubtle: lipgloss.Color("#00c443"), // mid green
		successMostSubtle: lipgloss.Color("#009637"), // dark green

		yolo:           lipgloss.Color("#c8ff4d"), // electric lime
		plan:           lipgloss.Color("#4dffb8"), // bright teal-green
		planMoreSubtle: lipgloss.Color("#0d332b"), // deep teal

		// Diff colors derive from success/destructive over bgBase.

		button:         lipgloss.Color("#00ff41"), // neon green
		buttonSubtle:   lipgloss.Color("#183c22"), // elevated green surface
		buttonInactive: lipgloss.Color("#24572f"), // brightest green surface
		buttonHovered:  lipgloss.Color("#00d447"), // mid green

		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible Keanu colors.
		ansiBlack:   lipgloss.Color("#0e2415"),
		ansiRed:     lipgloss.Color("#ff5252"),
		ansiGreen:   lipgloss.Color("#00d447"),
		ansiYellow:  lipgloss.Color("#d7f75b"),
		ansiBlue:    lipgloss.Color("#00b8d9"),
		ansiMagenta: lipgloss.Color("#b98cff"),
		ansiCyan:    lipgloss.Color("#00e0c3"),
		ansiWhite:   lipgloss.Color("#a8d9b8"),

		ansiBrightBlack:   lipgloss.Color("#24572f"),
		ansiBrightRed:     lipgloss.Color("#ff7a7a"),
		ansiBrightGreen:   lipgloss.Color("#00ff41"),
		ansiBrightYellow:  lipgloss.Color("#eaff66"),
		ansiBrightBlue:    lipgloss.Color("#33cfff"),
		ansiBrightMagenta: lipgloss.Color("#d1a6ff"),
		ansiBrightCyan:    lipgloss.Color("#66ffe0"),
		ansiBrightWhite:   lipgloss.Color("#e6ffe6"),
	}
}

// keanuOverrides applies Keanu tweaks that don't fit the token model.
// The theme is monochrome green, so the default contrast pairings
// between a bright foreground and the neon-green background collapse into
// green-on-green and need explicit dark ink instead.
func keanuOverrides(s Styles) Styles {
	// fgBase and primary are both neon green, so the shared "fgBase on
	// primary" pairings (file picker selection, question badge, plan
	// badge) would render invisible. Use the near-black onPrimary ink.
	ink := lipgloss.Color("#001507")
	s.FilePicker.Selected = s.FilePicker.Selected.Foreground(ink)
	s.Editor.PromptQuestionIconFocused = s.Editor.PromptQuestionIconFocused.Foreground(ink)
	s.Status.ModeBadgePlan = s.Status.ModeBadgePlan.Foreground(ink)
	// The banner badges were copied from the badges inside quickStyle
	// before this override ran, so re-copy the fixed plan badge; the
	// banner copy otherwise keeps the green-on-green pairing.
	s.Status.ModeBannerPlanBadge = s.Status.ModeBadgePlan

	// H1 is a badge that pairs the lime warning foreground with the neon
	// green background, which is far below WCAG AA. Use the dark ink.
	// PlanMarkdown copies Markdown before overrides run, so fix both.
	s.Markdown.H1.Color = hex(ink)
	s.PlanMarkdown.H1.Color = hex(ink)

	// Inline code defaults to the destructive red on the elevated green
	// background, which sits below WCAG AA. Use pale lime on the elevated
	// green surface instead: the chip stays legible and stands out from
	// the pure-black message background.
	codeFg := lipgloss.Color("#c8ff8f")
	codeBg := lipgloss.Color("#183c22")
	s.Markdown.Code.Color = hex(codeFg)
	s.Markdown.Code.BackgroundColor = hex(codeBg)
	s.PlanMarkdown.Code.Color = hex(codeFg)
	s.PlanMarkdown.Code.BackgroundColor = hex(codeBg)

	// Punctuation and string literals both default to the lime warning
	// hue, which blends code structure into strings. Dim punctuation to
	// the mid green the operator style already uses.
	if chroma := s.Markdown.CodeBlock.Chroma; chroma != nil {
		chroma.Punctuation.Color = hex(lipgloss.Color("#00d447"))
	}

	return s
}

// rosePineDawnOverrides restores the softer chips and inks that read
// better than the deepened text color on their fills.
func rosePineDawnOverrides(s Styles) Styles {
	ink := lipgloss.Color("#575279")
	gold := lipgloss.Color("#ea9d34")

	// The status toasts (e.g. "input mode: code") keep the pale pine chip.
	msg := s.Status.SuccessMessage.Foreground(ink).
		Background(lipgloss.Color("#8fa2b0"))
	s.Status.SuccessMessage = msg
	s.Status.InfoMessage = msg
	s.Status.UpdateMessage = msg

	// The warning pills keep their amber fills and muted ink.
	s.Status.WarnIndicator = s.Status.WarnIndicator.Foreground(ink)
	s.Status.WarnMessage = s.Status.WarnMessage.Foreground(ink).
		Background(lipgloss.Color("#a7856d"))
	s.Tool.WarnTag = s.Tool.WarnTag.Background(gold)

	// The YOLO badge keeps the muted ink on its gold fill, and the banner
	// body behind it takes the brighter gold so the two don't blend.
	yoloBadge := s.Status.ModeBadgeYolo.Foreground(ink)
	s.Status.ModeBadgeYolo = yoloBadge
	s.Status.ModeBannerYoloBadge = yoloBadge
	s.Status.ModeBannerYolo = s.Status.ModeBannerYolo.Foreground(ink).
		Background(lipgloss.Color("#f6c177"))
	s.Editor.PromptYoloIconFocused = s.Editor.PromptYoloIconFocused.Foreground(ink)

	// Tool call names pop in foam, bold so they still lead the muted
	// params and descriptions around them.
	foam := lipgloss.Color("#56949f")
	name := func(st lipgloss.Style) lipgloss.Style {
		return st.Foreground(foam).Bold(true)
	}
	s.Tool.NameNormal = name(s.Tool.NameNormal)
	s.Tool.NameNested = name(s.Tool.NameNested)
	s.Tool.JobToolName = name(s.Tool.JobToolName)
	s.Tool.MCPName = name(s.Tool.MCPName)
	s.Tool.MCPArrow = s.Tool.MCPArrow.Foreground(foam)

	// The question badge writes ink on iris, which needs the deep onPrimary
	// tone rather than the text color.
	s.Editor.PromptQuestionIconFocused = s.Editor.PromptQuestionIconFocused.
		Foreground(lipgloss.Color("#161219"))

	// These three paint a surface color as text, which is unreadable on a
	// light background. Give them the mid tone instead.
	mid := lipgloss.Color("#797593")
	s.Tool.HookDeniedReason = s.Tool.HookDeniedReason.Foreground(mid)
	s.Tool.HookRewrote = s.Tool.HookRewrote.Foreground(mid)
	s.CompactDetails.Version = s.CompactDetails.Version.Foreground(mid)

	return s
}

// kittOpts returns the quickStyleOpts for the KITT theme, a near-black
// dashboard lit by the red scanner bar and amber gauges of the Knight
// Rider car. Success and diff inserts stay green so they remain distinct
// from the red-heavy chrome.
func kittOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#ff3535"), // scanner red
		secondary: lipgloss.Color("#ffbf47"), // dash amber
		accent:    lipgloss.Color("#ff8a38"), // ember orange
		keyword:   lipgloss.Color("#ff6969"), // soft red

		fgBase:       lipgloss.Color("#f7f4f2"), // warm white
		fgSubtle:     lipgloss.Color("#d0c2c2"), // rose gray
		fgMoreSubtle: lipgloss.Color("#a18989"), // dusty rose
		fgMostSubtle: lipgloss.Color("#806565"), // dim rose

		onPrimary: lipgloss.Color("#160000"), // near-black ink on red chips

		bgBase:         lipgloss.Color("#080609"), // dashboard black
		bgLeastVisible: lipgloss.Color("#1e1015"), // darkest maroon surface
		bgLessVisible:  lipgloss.Color("#35151c"), // elevated maroon surface
		bgMostVisible:  lipgloss.Color("#592028"), // brightest maroon surface

		separator: lipgloss.Color("#7a2933"), // maroon rule

		destructive:       lipgloss.Color("#ff4545"), // bright red
		destructiveSubtle: lipgloss.Color("#7a1620"), // deep scanner red
		error:             lipgloss.Color("#ff6565"), // light red
		warningSubtle:     lipgloss.Color("#df932b"), // dark amber
		warning:           lipgloss.Color("#ffc247"), // amber
		attention:         lipgloss.Color("#ff8a38"), // ember orange
		busy:              lipgloss.Color("#ffc247"), // amber
		info:              lipgloss.Color("#ffbf47"), // dash amber
		infoMoreSubtle:    lipgloss.Color("#d58a2d"), // mid amber
		infoMostSubtle:    lipgloss.Color("#875624"), // deep amber
		success:           lipgloss.Color("#6ee5a4"), // mint green
		successMoreSubtle: lipgloss.Color("#37b879"), // mid green
		successMostSubtle: lipgloss.Color("#2e8558"), // deep green

		yolo:           lipgloss.Color("#df932b"), // dark amber
		plan:           lipgloss.Color("#6ee5a4"), // mint green
		planMoreSubtle: lipgloss.Color("#19402b"), // forest green

		diffInsertFg:       lipgloss.Color("#8aefb4"), // pale mint
		diffInsertCodeBg:   lipgloss.Color("#10291d"), // deep green
		diffInsertGutterBg: lipgloss.Color("#19402b"), // forest green
		diffDeleteFg:       lipgloss.Color("#ff7777"), // pale red
		diffDeleteCodeBg:   lipgloss.Color("#391319"), // deep maroon
		diffDeleteGutterBg: lipgloss.Color("#572028"), // maroon

		button:         lipgloss.Color("#ff3535"), // scanner red
		buttonSubtle:   lipgloss.Color("#35151c"), // elevated maroon surface
		buttonInactive: lipgloss.Color("#806565"), // dim rose
		buttonHovered:  lipgloss.Color("#ffbf47"), // dash amber

		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible KITT colors.
		ansiBlack:   lipgloss.Color("#080609"),
		ansiRed:     lipgloss.Color("#e51b35"),
		ansiGreen:   lipgloss.Color("#37b879"),
		ansiYellow:  lipgloss.Color("#df932b"),
		ansiBlue:    lipgloss.Color("#9e8496"),
		ansiMagenta: lipgloss.Color("#ce506f"),
		ansiCyan:    lipgloss.Color("#d58a2d"),
		ansiWhite:   lipgloss.Color("#d0c2c2"),

		ansiBrightBlack:   lipgloss.Color("#806565"),
		ansiBrightRed:     lipgloss.Color("#ff4545"),
		ansiBrightGreen:   lipgloss.Color("#6ee5a4"),
		ansiBrightYellow:  lipgloss.Color("#ffc247"),
		ansiBrightBlue:    lipgloss.Color("#dfc5d4"),
		ansiBrightMagenta: lipgloss.Color("#ff6969"),
		ansiBrightCyan:    lipgloss.Color("#ffbf47"),
		ansiBrightWhite:   lipgloss.Color("#f7f4f2"),
	}
}

// kittOverrides applies KITT tweaks that don't fit the token model.
func kittOverrides(s Styles) Styles {
	// The markdown H1 badge pairs the dark amber warningSubtle foreground
	// with the scanner red primary background, far below WCAG AA.
	// legibleBadges switches it to the dark onPrimary ink, and keeps the
	// white text on the bold red badges, which clears the bold-text floor.
	s = legibleBadges(s, kittOpts())

	// The file picker selection is not bold, so white on scanner red is
	// too faint for regular text. Use the dark ink instead.
	ink := lipgloss.Color("#160000")
	s.FilePicker.Selected = s.FilePicker.Selected.Foreground(ink)

	// The plan prompt and badge are filled with primary by default, which
	// would make Plan, YOLO and Sysadmin all read as scanner red. Light
	// Plan mode in green instead, so YOLO stays amber and Sysadmin red.
	// The banner badge is a copy made inside quickStyle, so re-copy it.
	planGreen := kittOpts().plan
	s.Editor.PromptPlanIconFocused = s.Editor.PromptPlanIconFocused.Foreground(ink).Background(planGreen)
	s.Editor.PromptPlanDotsFocused = s.Editor.PromptPlanDotsFocused.Foreground(planGreen)
	s.Status.ModeBadgePlan = s.Status.ModeBadgePlan.Foreground(ink).Background(planGreen)
	s.Status.ModeBannerPlanBadge = s.Status.ModeBadgePlan

	return s
}

// The Kanso themes are adapters of Kanso Matcha v1.3.0 (Morning Matcha is
// the light mode, Evening Zen the dark mode). Semantic roles map to Crush's
// palette here; the syntax, terminal, diff and markdown domain tokens are
// applied in the overrides below. See kansoSyntax for the AA amendments.

// kansoEveningZenOpts returns the Evening Zen (dark) palette. Colors come
// from the design system's semantic roles: ink surfaces, matcha accents and
// bright earthy status text. ink-3 is reserved for floating surfaces, which
// is what Crush's bgMostVisible token paints.
func kansoEveningZenOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#B0C39C"), // matcha-3
		secondary: lipgloss.Color("#829875"), // matcha-2
		accent:    lipgloss.Color("#A5C5C3"), // mist
		keyword:   lipgloss.Color("#C1B1D2"), // wisteria

		fgBase:       lipgloss.Color("#E9EEE2"), // text-primary
		fgSubtle:     lipgloss.Color("#CBD3C2"), // text-secondary
		fgMoreSubtle: lipgloss.Color("#B2BBAB"), // text-muted
		fgMostSubtle: lipgloss.Color("#B2BBAB"), // text-muted

		onPrimary: lipgloss.Color("#171F18"), // ink-0 on matcha-3

		bgBase:         lipgloss.Color("#171F18"), // background / ink-0
		bgLeastVisible: lipgloss.Color("#263326"), // surface / ink-1
		bgLessVisible:  lipgloss.Color("#364735"), // surface-elevated / ink-2
		bgMostVisible:  lipgloss.Color("#4A5B45"), // ink-3, floating surface

		separator: lipgloss.Color("#3D4A3B"), // border-subtle

		destructive:       lipgloss.Color("#E1ACA4"), // danger (bright terracotta text)
		destructiveSubtle: lipgloss.Color("#D68D82"), // terracotta fill
		error:             lipgloss.Color("#E1ACA4"),
		warningSubtle:     lipgloss.Color("#D9BD7E"), // ochre
		warning:           lipgloss.Color("#D9BD7E"),
		attention:         lipgloss.Color("#C19A82"), // clay-1
		busy:              lipgloss.Color("#B0C39C"),
		info:              lipgloss.Color("#A5C5C3"),
		infoMoreSubtle:    lipgloss.Color("#A5C5C3"),
		infoMostSubtle:    lipgloss.Color("#829875"),
		success:           lipgloss.Color("#D2E4BB"),
		successMoreSubtle: lipgloss.Color("#B0C39C"),
		successMostSubtle: lipgloss.Color("#829875"),

		yolo:           lipgloss.Color("#D9BD7E"),
		plan:           lipgloss.Color("#B0C39C"),
		planMoreSubtle: lipgloss.Color("#829875"),

		// Paired diff token backgrounds; gutter tints derive over bgBase.
		diffInsertFg:     lipgloss.Color("#D2E4BB"), // diff.added
		diffInsertCodeBg: lipgloss.Color("#3B4C35"), // diff.added-bg
		diffDeleteFg:     lipgloss.Color("#E1ACA4"), // diff.removed
		diffDeleteCodeBg: lipgloss.Color("#49332F"), // diff.removed-bg

		button:         lipgloss.Color("#B0C39C"),
		buttonSubtle:   lipgloss.Color("#3B4C35"), // surface-accent
		buttonInactive: lipgloss.Color("#364735"), // surface-elevated
		buttonHovered:  lipgloss.Color("#D2E4BB"),

		// terminal.json / evening-zen.
		ansiBlack:   lipgloss.Color("#171F18"),
		ansiRed:     lipgloss.Color("#D68D82"),
		ansiGreen:   lipgloss.Color("#B0C39C"),
		ansiYellow:  lipgloss.Color("#D9BD7E"),
		ansiBlue:    lipgloss.Color("#A5C5C3"),
		ansiMagenta: lipgloss.Color("#C1B1D2"),
		ansiCyan:    lipgloss.Color("#94AF9C"),
		ansiWhite:   lipgloss.Color("#CBD3C2"),

		ansiBrightBlack:   lipgloss.Color("#A6B09D"),
		ansiBrightRed:     lipgloss.Color("#E4B5AE"),
		ansiBrightGreen:   lipgloss.Color("#D2E4BB"),
		ansiBrightYellow:  lipgloss.Color("#E6D4AB"),
		ansiBrightBlue:    lipgloss.Color("#C5D9D8"),
		ansiBrightMagenta: lipgloss.Color("#D7CCE2"),
		ansiBrightCyan:    lipgloss.Color("#B9CBBF"),
		ansiBrightWhite:   lipgloss.Color("#E9EEE2"),
	}
}

// kansoMorningMatchaOpts returns the Morning Matcha (light) palette. The
// canonical accent-primary (#89977A) only reaches 2.94:1 with paper text, so
// primary uses matcha-4 (#626D4F) with paper-0 ink instead: a minimal step
// within the same hue family, in the spirit of the design system's §8
// documented amendments.
func kansoMorningMatchaOpts() quickStyleOpts {
	return quickStyleOpts{
		primary:   lipgloss.Color("#626D4F"), // matcha-4, see note above
		secondary: lipgloss.Color("#8A6654"), // clay-2
		accent:    lipgloss.Color("#4F7075"), // mist
		keyword:   lipgloss.Color("#79658B"), // wisteria

		fgBase:       lipgloss.Color("#34382F"), // text-primary
		fgSubtle:     lipgloss.Color("#616359"), // text-secondary
		fgMoreSubtle: lipgloss.Color("#616359"), // text-muted
		fgMostSubtle: lipgloss.Color("#616359"), // text-muted (shared by design)

		onPrimary: lipgloss.Color("#FAF9F4"), // paper-0 on matcha-4

		bgBase:         lipgloss.Color("#F3F1E9"), // background / paper-1
		bgLeastVisible: lipgloss.Color("#E8E5DA"), // surface / paper-2
		bgLessVisible:  lipgloss.Color("#FAF9F4"), // surface-elevated / paper-0
		bgMostVisible:  lipgloss.Color("#D5D0C2"), // paper-3

		separator: lipgloss.Color("#D5D0C2"), // border-subtle

		destructive:       lipgloss.Color("#944E47"), // danger
		destructiveSubtle: lipgloss.Color("#9A514A"), // terracotta fill
		error:             lipgloss.Color("#944E47"),
		warningSubtle:     lipgloss.Color("#80642F"), // ochre
		warning:           lipgloss.Color("#795E2C"), // v1.1 warning text
		attention:         lipgloss.Color("#80642F"),
		busy:              lipgloss.Color("#626D4F"),
		info:              lipgloss.Color("#48676B"),
		infoMoreSubtle:    lipgloss.Color("#4F7075"),
		infoMostSubtle:    lipgloss.Color("#4F7075"),
		success:           lipgloss.Color("#5C664A"),
		successMoreSubtle: lipgloss.Color("#89977A"),
		successMostSubtle: lipgloss.Color("#626D4F"),

		yolo:           lipgloss.Color("#80642F"),
		plan:           lipgloss.Color("#626D4F"),
		planMoreSubtle: lipgloss.Color("#DCE2D1"), // matcha-1 selection wash

		// Paired diff token backgrounds; gutter tints derive over bgBase.
		diffInsertFg:     lipgloss.Color("#5C664A"), // diff.added
		diffInsertCodeBg: lipgloss.Color("#DCE2D1"), // diff.added-bg
		diffDeleteFg:     lipgloss.Color("#914B45"), // diff.removed
		diffDeleteCodeBg: lipgloss.Color("#EAD8D2"), // diff.removed-bg

		button:         lipgloss.Color("#626D4F"),
		buttonSubtle:   lipgloss.Color("#DCE2D1"), // surface-accent
		buttonInactive: lipgloss.Color("#D5D0C2"), // paper-3
		buttonHovered:  lipgloss.Color("#5C664A"), // accent-strong

		// terminal.json / morning-matcha.
		ansiBlack:   lipgloss.Color("#34382F"),
		ansiRed:     lipgloss.Color("#9A514A"),
		ansiGreen:   lipgloss.Color("#626D4F"),
		ansiYellow:  lipgloss.Color("#80642F"),
		ansiBlue:    lipgloss.Color("#4F7075"),
		ansiMagenta: lipgloss.Color("#79658B"),
		ansiCyan:    lipgloss.Color("#55756A"),
		ansiWhite:   lipgloss.Color("#E8E5DA"),

		ansiBrightBlack:   lipgloss.Color("#77796D"),
		ansiBrightRed:     lipgloss.Color("#B87970"),
		ansiBrightGreen:   lipgloss.Color("#89977A"),
		ansiBrightYellow:  lipgloss.Color("#B69A65"),
		ansiBrightBlue:    lipgloss.Color("#819BA0"),
		ansiBrightMagenta: lipgloss.Color("#9A8AAE"),
		ansiBrightCyan:    lipgloss.Color("#8BA99B"),
		ansiBrightWhite:   lipgloss.Color("#FAF9F4"),
	}
}

// kansoSyntax holds the Kanso syntax tokens needed by Crush's chroma config.
// Morning Matcha's canonical syntax hues measure 3.3–4.3:1 on surface-sunken
// (#E2DED2), below WCAG AA. Those values are stepped minimally within their
// hue families (the design system's documented amendment policy); where an
// existing semantic token already clears 4.5:1, the token is used directly.
type kansoSyntax struct {
	defaultColor color.Color
	comment      color.Color
	keyword      color.Color
	function     color.Color
	method       color.Color
	stringColor  color.Color
	number       color.Color
	constant     color.Color
	typeColor    color.Color
	property     color.Color
	tag          color.Color
	attribute    color.Color
	escape       color.Color
	inserted     color.Color
	deleted      color.Color
}

var kansoEveningSyntax = kansoSyntax{
	defaultColor: lipgloss.Color("#E9EEE2"),
	comment:      lipgloss.Color("#A6B09D"),
	keyword:      lipgloss.Color("#C1B1D2"),
	function:     lipgloss.Color("#B0C39C"),
	method:       lipgloss.Color("#99AE89"),
	stringColor:  lipgloss.Color("#D8B49B"),
	number:       lipgloss.Color("#D9BD7E"),
	constant:     lipgloss.Color("#D68D82"),
	typeColor:    lipgloss.Color("#A5C5C3"),
	property:     lipgloss.Color("#CBD3C2"),
	tag:          lipgloss.Color("#B0C39C"),
	attribute:    lipgloss.Color("#C1B1D2"),
	escape:       lipgloss.Color("#D9BD7E"),
	inserted:     lipgloss.Color("#D2E4BB"),
	deleted:      lipgloss.Color("#E1ACA4"),
}

var kansoMorningSyntax = kansoSyntax{
	defaultColor: lipgloss.Color("#34382F"),
	comment:      lipgloss.Color("#616359"), // text-muted (stone-1 is 3.29:1)
	keyword:      lipgloss.Color("#6C5A7C"), // wisteria, darkened ~11%
	function:     lipgloss.Color("#5C664A"), // accent-strong
	method:       lipgloss.Color("#4B675D"), // syntax.method, darkened ~12%
	stringColor:  lipgloss.Color("#795A4A"), // clay-2, darkened ~12%
	number:       lipgloss.Color("#7E5937"), // syntax.number, darkened ~18%
	constant:     lipgloss.Color("#855649"), // syntax.constant, darkened ~9%
	typeColor:    lipgloss.Color("#48666A"), // mist, darkened ~9%
	property:     lipgloss.Color("#606257"), // stone-2, darkened ~8%
	tag:          lipgloss.Color("#5C664A"), // accent-strong
	attribute:    lipgloss.Color("#6C5A7C"), // wisteria, darkened ~11%
	escape:       lipgloss.Color("#775D2C"), // ochre, darkened ~7%
	inserted:     lipgloss.Color("#5C664A"), // diff.added
	deleted:      lipgloss.Color("#914B45"), // diff.removed
}

// kansoApplyStyles applies the domain tokens and the shared fixes that
// quickStyle cannot express. planInk is the ink for badges filled with
// primary; bannerInk is the ink for the plan banner filled with
// planMoreSubtle; quietInk is for text that would otherwise use bgMostVisible
// as a foreground (too dim on a light surface, too dark on a dark canvas);
// focus is the essential-boundary color for pill and shell bar borders.
func kansoApplyStyles(s Styles, syn kansoSyntax, codeBg, planInk, bannerInk, quietInk, focus color.Color) Styles {
	// markdown.json: code sits in a surface-sunken well with text-primary
	// ink, in both the normal and quiet markdown variants.
	s.Markdown.Code.Color = hex(syn.defaultColor)
	s.Markdown.Code.BackgroundColor = hex(codeBg)
	s.PlanMarkdown.Code.Color = hex(syn.defaultColor)
	s.PlanMarkdown.Code.BackgroundColor = hex(codeBg)
	s.Markdown.CodeBlock.Color = hex(syn.defaultColor)
	s.QuietMarkdown.Code.Color = hex(syn.defaultColor)
	s.QuietMarkdown.Code.BackgroundColor = hex(codeBg)
	s.QuietMarkdown.CodeBlock.Color = hex(syn.defaultColor)
	s.QuietMarkdown.CodeBlock.BackgroundColor = hex(codeBg)

	chroma := s.Markdown.CodeBlock.Chroma
	if chroma != nil {
		chroma.Background.BackgroundColor = hex(codeBg)
		chroma.Text.Color = hex(syn.defaultColor)
		chroma.Comment.Color = hex(syn.comment)
		chroma.CommentPreproc.Color = hex(syn.escape)
		chroma.Keyword.Color = hex(syn.keyword)
		chroma.KeywordReserved.Color = hex(syn.keyword)
		chroma.KeywordNamespace.Color = hex(syn.keyword)
		chroma.KeywordType.Color = hex(syn.typeColor)
		chroma.Operator.Color = hex(syn.property)
		chroma.Punctuation.Color = hex(syn.property)
		chroma.Name.Color = hex(syn.property)
		chroma.NameBuiltin.Color = hex(syn.typeColor)
		chroma.NameTag.Color = hex(syn.tag)
		chroma.NameAttribute.Color = hex(syn.attribute)
		chroma.NameClass.Color = hex(syn.typeColor)
		chroma.NameConstant.Color = hex(syn.constant)
		chroma.NameDecorator.Color = hex(syn.escape)
		chroma.NameException.Color = hex(syn.typeColor)
		chroma.NameFunction.Color = hex(syn.function)
		chroma.NameOther.Color = hex(syn.property)
		chroma.Literal.Color = hex(syn.defaultColor)
		chroma.LiteralNumber.Color = hex(syn.number)
		chroma.LiteralDate.Color = hex(syn.number)
		chroma.LiteralString.Color = hex(syn.stringColor)
		chroma.LiteralStringEscape.Color = hex(syn.escape)
		chroma.GenericDeleted.Color = hex(syn.deleted)
		chroma.GenericInserted.Color = hex(syn.inserted)
		chroma.GenericSubheading.Color = hex(syn.property)
	}

	// H1 and the plan/question badges are filled with primary. quickStyle
	// paints their ink with warningSubtle / fgBase, which is unreadable here.
	s.Markdown.H1.Color = hex(planInk)
	s.PlanMarkdown.H1.Color = hex(planInk)
	s.FilePicker.Selected = s.FilePicker.Selected.Foreground(planInk)
	s.Editor.PromptQuestionIconFocused = s.Editor.PromptQuestionIconFocused.Foreground(planInk)
	s.Editor.PromptBangIconFocused = s.Editor.PromptBangIconFocused.Foreground(planInk)
	s.Status.ModeBadgePlan = s.Status.ModeBadgePlan.Foreground(planInk)
	s.Status.ModeBannerPlanBadge = s.Status.ModeBadgePlan
	s.Status.ModeBannerPlan = s.Status.ModeBannerPlan.Foreground(bannerInk)
	// Status warning pills use bgMostVisible as ink; make the pairing explicit.
	s.Status.WarnIndicator = s.Status.WarnIndicator.Foreground(planInk)
	s.Status.WarnMessage = s.Status.WarnMessage.Foreground(planInk)

	// bgMostVisible is a surface in Kanso, so it is too dim (or too dark)
	// to double as a foreground on the canvas.
	s.Tool.HookDeniedReason = s.Tool.HookDeniedReason.Foreground(quietInk)
	s.Tool.HookRewrote = s.Tool.HookRewrote.Foreground(quietInk)
	s.CompactDetails.Version = s.CompactDetails.Version.Foreground(quietInk)
	s.Resource.OfflineIcon = s.Resource.OfflineIcon.Foreground(focus)
	s.Messages.ShellBarBlurred = s.Messages.ShellBarBlurred.BorderForeground(focus)
	s.Pills.Focused = s.Pills.Focused.BorderForeground(focus)

	return s
}

// kansoEveningZenOverrides applies Evening Zen's syntax and surface fixes.
func kansoEveningZenOverrides(s Styles) Styles {
	return kansoApplyStyles(
		s,
		kansoEveningSyntax,
		lipgloss.Color("#10160F"), // surface-sunken
		lipgloss.Color("#171F18"), // ink-0 on matcha-3
		lipgloss.Color("#171F18"), // ink-0 on matcha-2 banner
		lipgloss.Color("#CBD3C2"), // text-secondary on the canvas
		lipgloss.Color("#829875"), // border-strong
	)
}

// kansoMorningMatchaOverrides applies Morning Matcha's syntax and the extra
// light-surface fixes that the rose-pine-dawn theme also needs.
func kansoMorningMatchaOverrides(s Styles) Styles {
	s = kansoApplyStyles(
		s,
		kansoMorningSyntax,
		lipgloss.Color("#E2DED2"), // surface-sunken
		lipgloss.Color("#FAF9F4"), // paper-0 on matcha-4
		lipgloss.Color("#34382F"), // text-primary on the matcha-1 banner
		lipgloss.Color("#616359"), // text-secondary on the canvas
		lipgloss.Color("#626D4F"), // focus
	)

	// Tool names pop in accent-strong so they lead the muted params.
	name := func(st lipgloss.Style) lipgloss.Style {
		return st.Foreground(lipgloss.Color("#5C664A")).Bold(true)
	}
	s.Tool.NameNormal = name(s.Tool.NameNormal)
	s.Tool.NameNested = name(s.Tool.NameNested)
	s.Tool.JobToolName = name(s.Tool.JobToolName)
	s.Tool.MCPName = name(s.Tool.MCPName)
	s.Tool.MCPArrow = s.Tool.MCPArrow.Foreground(lipgloss.Color("#5C664A"))

	return s
}

// builtinThemes maps theme names to their quickStyleOpts palette definitions.
var builtinThemes = map[string]func() quickStyleOpts{
	"charmtone-panther":    charmtoneOpts,
	"gruvbox-dark":         gruvboxDarkOpts,
	"keanu":                keanuOpts,
	"rose-pine":            rosePineOpts,
	"rose-pine-moon":       rosePineMoonOpts,
	"rose-pine-dawn":       rosePineDawnOpts,
	"kitt":                 kittOpts,
	"kanso-morning-matcha": kansoMorningMatchaOpts,
	"kanso-evening-zen":    kansoEveningZenOpts,
	"murasaki-ink":         murasakiInkOpts,
	"murasaki-ink-light":   murasakiInkLightOpts,
}

// builtinThemeOverrides maps theme names to functions that apply
// theme-specific style tweaks on top of the styles produced by
// [quickStyle]. Themes without overrides are absent from the map.
var builtinThemeOverrides = map[string]func(Styles) Styles{
	"charmtone-panther":    charmtoneOverrides,
	"gruvbox-dark":         gruvboxDarkOverrides,
	"keanu":                keanuOverrides,
	"rose-pine-dawn":       rosePineDawnOverrides,
	"kitt":                 kittOverrides,
	"kanso-morning-matcha": kansoMorningMatchaOverrides,
	"kanso-evening-zen":    kansoEveningZenOverrides,
	"murasaki-ink":         murasakiInkOverrides,
	"murasaki-ink-light":   murasakiInkLightOverrides,
}

// deprecatedThemeNames maps legacy built-in theme names to their current
// names so existing configs and user theme files keep resolving.
var deprecatedThemeNames = map[string]string{
	"charmtone": "charmtone-panther",
}

// normalizeThemeName lowercases a theme name and maps deprecated built-in
// names to their current equivalents.
func normalizeThemeName(name string) string {
	key := strings.ToLower(name)
	if renamed, ok := deprecatedThemeNames[key]; ok {
		return renamed
	}
	return key
}

// BuiltinThemeNames returns the names of all built-in themes, sorted.
func BuiltinThemeNames() []string {
	names := make([]string, 0, len(builtinThemes))
	for name := range builtinThemes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// LoadTheme loads a theme by name. Global user theme files take precedence
// over built-in themes of the same name. Empty names use the default
// Murasaki Ink theme. Returns an error if the name is not recognized as
// either a user file or a built-in.
func LoadTheme(name string) (Styles, error) {
	if name == "" {
		return MurasakiInk(), nil
	}
	key := normalizeThemeName(name)

	if path, err := FindThemeFile(key); err == nil {
		tf, err := LoadThemeFile(path)
		if err != nil {
			return Styles{}, err
		}
		return LoadPaletteTheme(tf.Base, tf.Palette)
	}

	optsFn, ok := builtinThemes[key]
	if !ok {
		return Styles{}, fmt.Errorf("unknown theme %q; available themes: %s", name, strings.Join(BuiltinThemeNames(), ", "))
	}
	s := quickStyle(optsFn())
	if override, ok := builtinThemeOverrides[key]; ok {
		s = override(s)
	}
	return s, nil
}

// ThemeFromConfig resolves the configured theme name, falling back to the
// default Murasaki Ink theme when the config value is empty or invalid. The
// fallback is logged so a missing or broken theme file is not silently
// replaced by different colors.
func ThemeFromConfig(name string) Styles {
	s, err := LoadTheme(name)
	if err != nil {
		slog.Warn("Falling back to the default theme", "configured_theme", name, "reason", err)
		return MurasakiInk()
	}
	return s
}

// ThemeSource indicates where a theme definition comes from.
type ThemeSource int

const (
	// ThemeSourceBuiltin is a theme compiled into the binary.
	ThemeSourceBuiltin ThemeSource = iota
	// ThemeSourceUser is a theme file in ~/.config/crush/themes/.
	ThemeSourceUser
)

// String returns a human-readable label for the theme source.
func (s ThemeSource) String() string {
	if s == ThemeSourceUser {
		return "user"
	}
	return "builtin"
}

// ThemeInfo describes an available theme for listing purposes.
type ThemeInfo struct {
	Name       string
	Source     ThemeSource
	Overridden bool // true if a user file shadows a builtin
}

// ListAllThemes returns all available themes (built-in + global user files),
// sorted by name. Built-in themes shadowed by a user file are marked as
// Overridden.
func ListAllThemes() []ThemeInfo {
	userThemes, _ := ListUserThemes()
	userSet := make(map[string]bool, len(userThemes))
	for _, n := range userThemes {
		userSet[n] = true
	}

	// Determine which user themes shadow builtins.
	overridden := make(map[string]bool)
	for _, n := range userThemes {
		if _, ok := builtinThemes[n]; ok {
			overridden[n] = true
		}
	}

	var infos []ThemeInfo

	// Add built-in themes (mark overridden ones).
	for _, name := range BuiltinThemeNames() {
		infos = append(infos, ThemeInfo{
			Name:       name,
			Source:     ThemeSourceBuiltin,
			Overridden: overridden[name],
		})
	}

	// Add user themes that don't shadow a builtin.
	for _, name := range userThemes {
		if _, isBuiltin := builtinThemes[name]; isBuiltin {
			continue
		}
		infos = append(infos, ThemeInfo{
			Name:   name,
			Source: ThemeSourceUser,
		})
	}

	sort.Slice(infos, func(i, j int) bool {
		return infos[i].Name < infos[j].Name
	})
	return infos
}

// ExportResolvedPalette resolves a theme fully (all palette tokens
// filled) and returns it as a ThemeFile suitable for writing to disk.
// This is used when forking a built-in theme or exporting the current
// palette. The returned ThemeFile has Base set to the source theme name
// and all Palette fields populated with resolved color values.
// ExportResolvedPalette resolves a theme fully and returns it as a ThemeFile
// suitable for writing to disk.
func ExportResolvedPalette(name string) (*ThemeFile, error) {
	key := strings.ToLower(name)
	palette, root, err := resolveThemePalette(key, map[string]bool{})
	if err != nil {
		return nil, err
	}
	rootOpts, err := builtinThemeOpts(root)
	if err != nil {
		return nil, err
	}
	opts := palette.ToQuickStyleOpts(rootOpts)
	opts.deriveDiffColors()
	return &ThemeFile{Base: root, Palette: PaletteFromOpts(opts)}, nil
}

// IsBuiltinTheme reports whether the given name matches a built-in theme.
// Deprecated names still count as built-in.
func IsBuiltinTheme(name string) bool {
	_, ok := builtinThemes[normalizeThemeName(name)]
	return ok
}
