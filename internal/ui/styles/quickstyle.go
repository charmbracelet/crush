package styles

import (
	"image/color"
	"math"

	"charm.land/bubbles/v2/filepicker"
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/diffview"
	uv "github.com/charmbracelet/ultraviolet"
)

// quickStyleOpts is the palette of colors used by quickStyle to simplify the
// process of building a theme.
type quickStyleOpts struct {
	// Brand.
	primary   color.Color
	secondary color.Color
	accent    color.Color
	keyword   color.Color

	// Default foreground and background colors.
	fgBase color.Color
	bgBase color.Color

	// Low-contrast dividers, separators, and rule lines.
	separator color.Color

	fgSubtle     color.Color
	fgMoreSubtle color.Color
	fgMostSubtle color.Color

	// Contrast pairings: foregrounds designed to sit on top of a
	// matching background role.
	onPrimary color.Color // foreground on primary backgrounds.

	bgMostVisible  color.Color
	bgLessVisible  color.Color
	bgLeastVisible color.Color

	// Statuses.
	destructive       color.Color
	destructiveSubtle color.Color
	error             color.Color
	warning           color.Color
	warningSubtle     color.Color
	attention         color.Color
	busy              color.Color
	info              color.Color
	infoMoreSubtle    color.Color
	infoMostSubtle    color.Color
	success           color.Color
	successMoreSubtle color.Color
	successMostSubtle color.Color
	yolo              color.Color
	plan              color.Color
	planMoreSubtle    color.Color

	// Diff view. Inserted (positive) and deleted (negative) lines. Each
	// line paints two background bands: the gutter (line-number column)
	// uses the darker gutter background, and the code band, which the
	// sign column sits inside, uses the lighter one. The foreground is
	// ink for everything outside the code itself, that is the signs and
	// the line numbers.
	//
	// All six are optional: unset foregrounds default to the success and
	// destructive hues, and unset backgrounds blend the foreground over
	// bgBase (see deriveDiffColors).
	diffInsertFg       color.Color // diff insert signs and line-number ink.
	diffInsertCodeBg   color.Color // diff insert code and sign band background.
	diffInsertGutterBg color.Color // diff insert line-number band background.
	diffDeleteFg       color.Color // diff delete signs and line-number ink.
	diffDeleteCodeBg   color.Color // diff delete code and sign band background.
	diffDeleteGutterBg color.Color // diff delete line-number band background.

	// Buttons. Backgrounds for each button state; the foregrounds are
	// derived from onPrimary / fgBase.
	button         color.Color // focused/primary button background.
	buttonSubtle   color.Color // blurred button background.
	buttonInactive color.Color // inactive (unfocused pane) button background.
	buttonHovered  color.Color // hovered button background.

	// ANSI 16-color palette. These remap the basic terminal colors that
	// programs emit (e.g. bang-mode shell output) onto legible, on-brand
	// colors instead of leaving them to the user's terminal defaults.
	// Normal intensity.
	ansiBlack   color.Color
	ansiRed     color.Color
	ansiGreen   color.Color
	ansiYellow  color.Color
	ansiBlue    color.Color
	ansiMagenta color.Color
	ansiCyan    color.Color
	ansiWhite   color.Color

	// Bright intensity.
	ansiBrightBlack   color.Color
	ansiBrightRed     color.Color
	ansiBrightGreen   color.Color
	ansiBrightYellow  color.Color
	ansiBrightBlue    color.Color
	ansiBrightMagenta color.Color
	ansiBrightCyan    color.Color
	ansiBrightWhite   color.Color
}

// Diff tint blend ratios: the fraction of the insert/delete foreground
// hue blended over bgBase for the code area and the line-number gutter.
// The gutter stays subtler than the code area, and the delete tints are
// more muted than the insert ones. These approximate the tints the
// built-in themes used when they were picked by hand; no single set of
// CIELAB ratios can reproduce those per-theme RGB choices exactly, so
// these are fitted to land closest to both built-in themes.
const (
	diffInsertCodeBlend   = 0.20
	diffInsertGutterBlend = 0.13
	diffDeleteCodeBlend   = 0.15
	diffDeleteGutterBlend = 0.08
)

// queuedWashBlend is how much of the warning hue tints the card behind a
// queued prompt: enough to set it apart, little enough to keep its text
// legible.
const queuedWashBlend = 0.22

// deriveDiffColors fills unset diff tokens: foregrounds default to the
// success and destructive hues, and backgrounds blend the foreground
// over bgBase.
func (o *quickStyleOpts) deriveDiffColors() {
	if o.diffInsertFg == nil {
		o.diffInsertFg = o.success
	}
	if o.diffDeleteFg == nil {
		o.diffDeleteFg = o.destructive
	}
	if o.diffInsertCodeBg == nil && o.diffInsertFg != nil && o.bgBase != nil {
		o.diffInsertCodeBg = blendTint(o.diffInsertFg, o.bgBase, diffInsertCodeBlend)
	}
	if o.diffInsertGutterBg == nil && o.diffInsertFg != nil && o.bgBase != nil {
		o.diffInsertGutterBg = blendTint(o.diffInsertFg, o.bgBase, diffInsertGutterBlend)
	}
	if o.diffDeleteCodeBg == nil && o.diffDeleteFg != nil && o.bgBase != nil {
		o.diffDeleteCodeBg = blendTint(o.diffDeleteFg, o.bgBase, diffDeleteCodeBlend)
	}
	if o.diffDeleteGutterBg == nil && o.diffDeleteFg != nil && o.bgBase != nil {
		o.diffDeleteGutterBg = blendTint(o.diffDeleteFg, o.bgBase, diffDeleteGutterBlend)
	}
}

// blendTint blends fg over bg in CIELAB (via lipgloss.Blend1D) with the
// given fraction of fg: 0 returns bg, 1 returns fg.
func blendTint(fg, bg color.Color, fraction float64) color.Color {
	const steps = 101
	gradient := lipgloss.Blend1D(steps, fg, bg)
	// Blend1D's first stop is pure fg, so the gradient index counts fg
	// share down from 1.
	i := min(int(math.Round((1-fraction)*(steps-1))), steps-1)
	return gradient[i]
}

// attachmentHighlightBlend is how far a highlighted attachment chip moves
// toward the background color.
const attachmentHighlightBlend = 0.4

// hoverStep is how far the pointer shades what it is over. One amount
// everywhere keeps hover the same across the UI.
const hoverStep = 0.08

// HoverColor returns background c as it looks under the pointer: a step
// darker on a light theme and a step lighter on a dark one, so hover moves
// toward the text and never washes out to white. A cell without a
// background shows the theme's own.
func (s *Styles) HoverColor(c color.Color) color.Color {
	if c == nil {
		c = s.Background
	}
	if wcagContrast(s.Background, color.Black) > wcagContrast(s.Background, color.White) {
		return lipgloss.Darken(c, hoverStep)
	}
	return lipgloss.Lighten(c, hoverStep)
}

// PressColor returns background c as it looks while a press is held on it:
// one hover step past its hover, so a held press stands out from a hover.
func (s *Styles) PressColor(c color.Color) color.Color {
	return s.HoverColor(s.HoverColor(c))
}

// minBadgeInkContrast is the WCAG contrast below which [badgeInk] looks for
// a more legible ink: the 3:1 floor for bold and large text.
const minBadgeInkContrast = 3.0

// badgeInk returns the text color for a badge filled with fill. Status
// badges, toasts and attachment chips write a background role on a bright
// status fill: dark on bright on a dark theme, but light on bright on a
// light one. ink is kept unless it falls below [minBadgeInkContrast] on fill
// and alt reads better; every built-in theme keeps its ink.
func badgeInk(fill, ink, alt color.Color) color.Color {
	if fill == nil || ink == nil || alt == nil {
		return ink
	}
	c := wcagContrast(ink, fill)
	if c >= minBadgeInkContrast || wcagContrast(alt, fill) <= c {
		return ink
	}
	return alt
}

// legibleBadges picks the text of the badges filled with primary (the plan
// mode badge, the question prompt icon, the file picker selection and the
// markdown H1) and of the plan banner with [badgeInk], with onPrimary as
// the alternative. Unlike the badges quickStyle settles itself, these would
// change built-in themes (gruvbox-dark's H1 and plan badge, charmtone-panther's
// plan banner), so it only runs for palettes that are not an untouched
// built-in: the ones that skip the built-in overrides.
func legibleBadges(s Styles, o quickStyleOpts) Styles {
	ink := badgeInk(o.primary, o.fgBase, o.onPrimary)
	s.Status.ModeBadgePlan = s.Status.ModeBadgePlan.Foreground(ink)
	s.Status.ModeBannerPlanBadge = s.Status.ModeBadgePlan
	s.Status.ModeBannerPlan = s.Status.ModeBannerPlan.Foreground(badgeInk(o.planMoreSubtle, o.fgBase, o.onPrimary))
	s.Editor.PromptQuestionIconFocused = s.Editor.PromptQuestionIconFocused.Foreground(ink)
	s.FilePicker.Selected = s.FilePicker.Selected.Foreground(ink)
	// PlanMarkdown is a copy of Markdown, so set both.
	h1 := hex(badgeInk(o.primary, o.warningSubtle, o.onPrimary))
	s.Markdown.H1.Color = h1
	s.PlanMarkdown.H1.Color = h1
	return s
}

// wcagContrast returns the WCAG 2 contrast ratio between two colors.
func wcagContrast(a, b color.Color) float64 {
	la, lb := wcagLuminance(a), wcagLuminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// wcagLuminance returns the WCAG 2 relative luminance of c.
func wcagLuminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	channel := func(v uint32) float64 {
		s := float64(v) / 0xffff
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(r) + 0.7152*channel(g) + 0.0722*channel(b)
}

// quickStyle builds the default Styles (that is, the default theme, Charmtone
// Pantera) from a palette of semi-semanticly-named colors.
//
// The idea here is that you can do most of the work on a theme with quickStyle,
// then add overrides as needed.
func quickStyle(o quickStyleOpts) Styles {
	o.deriveDiffColors()

	// destructive_subtle is optional: only Charmtone names a softer hue, and
	// a theme that leaves it unset should still get a banner body instead of
	// a nil fill that renders as an empty line.
	if o.destructiveSubtle == nil {
		o.destructiveSubtle = o.destructive
	}

	var (
		base   = lipgloss.NewStyle().Foreground(o.fgBase)
		muted  = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
		subtle = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
		s      Styles
	)

	s.Background = o.bgBase
	s.Tokens = newTokens(o)

	// The terminal's background is restored before the banner is printed.
	// Keep text on its default foreground so it stays readable after exit.
	s.ExitBanner.Text = lipgloss.NewStyle()
	s.ExitBanner.Label = lipgloss.NewStyle().Bold(true)

	// Populate color fields
	s.WorkingGradFromColor = o.primary
	s.WorkingGradToColor = o.secondary
	s.WorkingTimerColor = o.fgMostSubtle
	s.WorkingLabelColor = s.WorkingTimerColor
	s.CanceledLabelColor = o.fgMoreSubtle

	s.TextInput = textinput.Styles{
		Focused: textinput.StyleState{
			Text:        base,
			Placeholder: base.Foreground(o.fgMostSubtle),
			Prompt:      base.Foreground(o.accent),
			Suggestion:  base.Foreground(o.fgMostSubtle),
		},
		Blurred: textinput.StyleState{
			Text:        base.Foreground(o.fgMoreSubtle),
			Placeholder: base.Foreground(o.fgMostSubtle),
			Prompt:      base.Foreground(o.fgMoreSubtle),
			Suggestion:  base.Foreground(o.fgMostSubtle),
		},
		Cursor: textinput.CursorStyle{
			Color: o.secondary,
			Shape: tea.CursorBlock,
			Blink: true,
		},
	}

	s.Editor.Textarea = textarea.Styles{
		Focused: textarea.StyleState{
			Base:             base,
			Text:             base,
			LineNumber:       base.Foreground(o.fgMostSubtle),
			CursorLine:       base,
			CursorLineNumber: base.Foreground(o.fgMostSubtle),
			Placeholder:      base.Foreground(o.fgMostSubtle),
			Prompt:           base.Foreground(o.accent),
			Selection:        base.Foreground(o.onPrimary).Background(o.secondary),
		},
		Blurred: textarea.StyleState{
			Base:             base,
			Text:             base.Foreground(o.fgMoreSubtle),
			LineNumber:       base.Foreground(o.fgMoreSubtle),
			CursorLine:       base,
			CursorLineNumber: base.Foreground(o.fgMoreSubtle),
			Placeholder:      base.Foreground(o.fgMostSubtle),
			Prompt:           base.Foreground(o.fgMoreSubtle),
			Selection:        base.Foreground(o.onPrimary).Background(o.secondary),
		},
		Cursor: textarea.CursorStyle{
			Color: o.secondary,
			Shape: tea.CursorBlock,
			Blink: true,
		},
	}

	s.Markdown = ansi.StyleConfig{
		Document: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				// BlockPrefix: "\n",
				// BlockSuffix: "\n",
				Color: hex(o.fgSubtle),
			},
			// Margin: new(uint(defaultMargin)),
		},
		BlockQuote: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{},
			Indent:         new(uint(1)),
			IndentToken:    new("│ "),
		},
		List: ansi.StyleList{
			LevelIndent: defaultListIndent,
		},
		Heading: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockSuffix: "\n",
				Color:       hex(o.info),
				Bold:        new(true),
			},
		},
		H1: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          " ",
				Suffix:          " ",
				Color:           hex(o.warningSubtle),
				BackgroundColor: hex(o.primary),
				Bold:            new(true),
			},
		},
		H2: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "## ",
			},
		},
		H3: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "### ",
			},
		},
		H4: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "#### ",
			},
		},
		H5: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "##### ",
			},
		},
		H6: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix: "###### ",
				Color:  hex(o.successMostSubtle),
				Bold:   new(false),
			},
		},
		Strikethrough: ansi.StylePrimitive{
			CrossedOut: new(true),
		},
		Emph: ansi.StylePrimitive{
			Italic: new(true),
		},
		Strong: ansi.StylePrimitive{
			Bold: new(true),
		},
		HorizontalRule: ansi.StylePrimitive{
			Color:  hex(o.separator),
			Format: "\n--------\n",
		},
		Item: ansi.StylePrimitive{
			BlockPrefix: "• ",
		},
		Enumeration: ansi.StylePrimitive{
			BlockPrefix: ". ",
		},
		Task: ansi.StyleTask{
			StylePrimitive: ansi.StylePrimitive{},
			Ticked:         "[✓] ",
			Unticked:       "[ ] ",
		},
		Link: ansi.StylePrimitive{
			Color:     hex(o.info),
			Underline: new(true),
		},
		LinkText: ansi.StylePrimitive{
			Color: hex(o.successMostSubtle),
			Bold:  new(true),
		},
		Image: ansi.StylePrimitive{
			Color:     hex(o.accent),
			Underline: new(true),
		},
		ImageText: ansi.StylePrimitive{
			Color:  hex(o.fgMoreSubtle),
			Format: "Image: {{.text}} →",
		},
		Code: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				// Pad inline code with a no-break-space sentinel instead of
				// a plain space. It displays identically, but selection
				// copies turn it back into the original backticks (see
				// [CodespanPadding] and list.HighlightContent); a plain
				// space is indistinguishable from real text, so copies lost
				// the backticks ("this is  code "). The sentinel carries a
				// variation selector so copies can tell it apart from a
				// real no-break space in the message text, and being
				// non-breaking it keeps word wrap from tearing a codespan
				// between its padding and its text.
				Prefix:          CodespanPadding,
				Suffix:          CodespanPadding,
				Color:           hex(o.destructive),
				BackgroundColor: hex(o.bgLessVisible),
			},
		},
		CodeBlock: ansi.StyleCodeBlock{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color: hex(o.bgLessVisible),
				},
				Margin: new(uint(defaultMargin)),
			},
			Chroma: &ansi.Chroma{
				Text: ansi.StylePrimitive{
					Color: hex(o.fgSubtle),
				},
				Error: ansi.StylePrimitive{
					Color:           hex(o.onPrimary),
					BackgroundColor: hex(o.error),
				},
				Comment: ansi.StylePrimitive{
					Color: hex(o.fgMostSubtle),
				},
				CommentPreproc: ansi.StylePrimitive{
					Color: hex(o.accent),
				},
				Keyword: ansi.StylePrimitive{
					Color: hex(o.info),
				},
				KeywordReserved: ansi.StylePrimitive{
					Color: hex(o.keyword),
				},
				KeywordNamespace: ansi.StylePrimitive{
					Color: hex(o.keyword),
				},
				KeywordType: ansi.StylePrimitive{
					Color: hex(o.infoMoreSubtle),
				},
				Operator: ansi.StylePrimitive{
					Color: hex(o.fgSubtle),
				},
				Punctuation: ansi.StylePrimitive{
					Color: hex(o.warningSubtle),
				},
				Name: ansi.StylePrimitive{
					Color: hex(o.fgSubtle),
				},
				NameBuiltin: ansi.StylePrimitive{
					Color: hex(o.accent),
				},
				NameTag: ansi.StylePrimitive{
					Color: hex(o.secondary),
				},
				NameAttribute: ansi.StylePrimitive{
					Color: hex(o.infoMoreSubtle),
				},
				NameClass: ansi.StylePrimitive{
					Color:     hex(o.primary),
					Underline: new(true),
					Bold:      new(true),
				},
				NameDecorator: ansi.StylePrimitive{
					Color: hex(o.attention),
				},
				NameFunction: ansi.StylePrimitive{
					Color: hex(o.successMostSubtle),
				},
				LiteralNumber: ansi.StylePrimitive{
					Color: hex(o.success),
				},
				LiteralString: ansi.StylePrimitive{
					Color: hex(o.warningSubtle),
				},
				LiteralStringEscape: ansi.StylePrimitive{
					Color: hex(o.successMoreSubtle),
				},
				GenericDeleted: ansi.StylePrimitive{
					Color: hex(o.destructive),
				},
				GenericEmph: ansi.StylePrimitive{
					Italic: new(true),
				},
				GenericInserted: ansi.StylePrimitive{
					Color: hex(o.successMostSubtle),
				},
				GenericStrong: ansi.StylePrimitive{
					Bold: new(true),
				},
				GenericSubheading: ansi.StylePrimitive{
					Color: hex(o.fgMoreSubtle),
				},
				Background: ansi.StylePrimitive{
					BackgroundColor: hex(o.bgLessVisible),
				},
			},
		},
		Table: ansi.StyleTable{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{},
			},
		},
		DefinitionDescription: ansi.StylePrimitive{
			BlockPrefix: "\n ",
		},
	}

	// PlanMarkdown keeps the rich markdown colors for the plan card. H2–H5 in
	// s.Markdown only set Prefix and rely on glamour inheriting Color/Bold
	// from the base Heading style; copy them explicitly so section headings
	// stand out inside the card.
	planMD := s.Markdown
	headingColor := hex(o.info)
	headingBold := new(true)
	for _, h := range []*ansi.StyleBlock{&planMD.H2, &planMD.H3, &planMD.H4, &planMD.H5} {
		if h.Color == nil {
			h.Color = headingColor
		}
		if h.Bold == nil {
			h.Bold = headingBold
		}
	}
	// Replace raw markdown prefixes ("## ", "### ", …) with clean indentation so
	// the plan card doesn't show literal ## / ### characters. H1 keeps its own
	// distinct box styling; H2 gets no prefix (top-level sections stand on their
	// own with bold+color); H3–H5 use increasing indentation for hierarchy.
	planMD.H2.Prefix = ""
	planMD.H3.Prefix = "  "
	planMD.H4.Prefix = "    "
	planMD.H5.Prefix = "      "
	planMD.Code.Color = hex(o.destructive)
	planMD.Code.Bold = new(true)
	planMD.CodeBlock.Color = hex(o.fgBase)
	s.PlanMarkdown = planMD

	// QuietMarkdown style - muted colors on subtle background for thinking content.
	plainBg := hex(o.bgLeastVisible)
	plainFg := hex(o.fgMoreSubtle)
	s.QuietMarkdown = ansi.StyleConfig{
		Document: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		BlockQuote: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Indent:      new(uint(1)),
			IndentToken: new("│ "),
		},
		List: ansi.StyleList{
			LevelIndent: defaultListIndent,
		},
		Heading: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				BlockSuffix:     "\n",
				Bold:            new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		H1: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          " ",
				Suffix:          " ",
				Bold:            new(true),
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		H2: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "## ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		H3: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "### ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		H4: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "#### ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		H5: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "##### ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		H6: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          "###### ",
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
		},
		Strikethrough: ansi.StylePrimitive{
			CrossedOut:      new(true),
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		Emph: ansi.StylePrimitive{
			Italic:          new(true),
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		Strong: ansi.StylePrimitive{
			Bold:            new(true),
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		HorizontalRule: ansi.StylePrimitive{
			Format:          "\n--------\n",
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		Item: ansi.StylePrimitive{
			BlockPrefix:     "• ",
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		Enumeration: ansi.StylePrimitive{
			BlockPrefix:     ". ",
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		Task: ansi.StyleTask{
			StylePrimitive: ansi.StylePrimitive{
				Color:           plainFg,
				BackgroundColor: plainBg,
			},
			Ticked:   "[✓] ",
			Unticked: "[ ] ",
		},
		Link: ansi.StylePrimitive{
			Underline:       new(true),
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		LinkText: ansi.StylePrimitive{
			Bold:            new(true),
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		Image: ansi.StylePrimitive{
			Underline:       new(true),
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		ImageText: ansi.StylePrimitive{
			Format:          "Image: {{.text}} →",
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
		// Inline code is the one primitive that must NOT take plainFg/plainBg:
		// with both matching the surrounding text it renders identically to it,
		// leaving only the Prefix/Suffix spaces to hint at a code span. A step up
		// in background (and a slightly brighter foreground) keeps the quiet
		// palette while making the chip readable.
		Code: ansi.StyleBlock{
			StylePrimitive: ansi.StylePrimitive{
				Prefix:          CodespanPadding,
				Suffix:          CodespanPadding,
				Color:           hex(o.fgSubtle),
				BackgroundColor: hex(o.bgLessVisible),
			},
		},
		CodeBlock: ansi.StyleCodeBlock{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
				Margin: new(uint(defaultMargin)),
			},
		},
		Table: ansi.StyleTable{
			StyleBlock: ansi.StyleBlock{
				StylePrimitive: ansi.StylePrimitive{
					Color:           plainFg,
					BackgroundColor: plainBg,
				},
			},
		},
		DefinitionDescription: ansi.StylePrimitive{
			BlockPrefix:     "\n ",
			Color:           plainFg,
			BackgroundColor: plainBg,
		},
	}

	s.Help = help.Styles{
		ShortKey:       base.Foreground(o.fgMoreSubtle),
		ShortDesc:      base.Foreground(o.fgMostSubtle),
		ShortSeparator: base.Foreground(o.separator),
		Ellipsis:       base.Foreground(o.separator),
		FullKey:        base.Foreground(o.fgMoreSubtle),
		FullDesc:       base.Foreground(o.fgMostSubtle),
		FullSeparator:  base.Foreground(o.separator),
	}

	s.Diff = diffview.Style{
		DividerLine: diffview.LineStyle{
			LineNumber: lipgloss.NewStyle().
				Foreground(o.fgSubtle).
				Background(o.bgLeastVisible),
			Code: lipgloss.NewStyle().
				Foreground(o.fgSubtle).
				Background(o.bgLeastVisible),
		},
		MissingLine: diffview.LineStyle{
			LineNumber: lipgloss.NewStyle().
				Background(o.bgLeastVisible),
			Code: lipgloss.NewStyle().
				Background(o.bgLeastVisible),
		},
		EqualLine: diffview.LineStyle{
			LineNumber: lipgloss.NewStyle().
				Foreground(o.fgMoreSubtle).
				Background(o.bgBase),
			Code: lipgloss.NewStyle().
				Foreground(o.fgMoreSubtle).
				Background(o.bgBase),
		},
		InsertLine: diffview.LineStyle{
			LineNumber: lipgloss.NewStyle().
				Foreground(o.diffInsertFg).
				Background(o.diffInsertGutterBg),
			Symbol: lipgloss.NewStyle().
				Foreground(o.diffInsertFg).
				Background(o.diffInsertCodeBg),
			Code: lipgloss.NewStyle().
				Background(o.diffInsertCodeBg),
		},
		DeleteLine: diffview.LineStyle{
			LineNumber: lipgloss.NewStyle().
				Foreground(o.diffDeleteFg).
				Background(o.diffDeleteGutterBg),
			Symbol: lipgloss.NewStyle().
				Foreground(o.diffDeleteFg).
				Background(o.diffDeleteCodeBg),
			Code: lipgloss.NewStyle().
				Background(o.diffDeleteCodeBg),
		},
		Filename: diffview.LineStyle{
			LineNumber: lipgloss.NewStyle().
				Foreground(o.fgSubtle).
				Background(o.bgLeastVisible),
			Code: lipgloss.NewStyle().
				Foreground(o.fgSubtle).
				Background(o.bgLeastVisible),
		},
	}

	s.FilePicker = filepicker.Styles{
		DisabledCursor:   base.Foreground(o.fgMoreSubtle),
		Cursor:           base.Foreground(o.fgBase),
		Symlink:          base.Foreground(o.fgMostSubtle),
		Directory:        base.Foreground(o.primary),
		File:             base.Foreground(o.fgBase),
		DisabledFile:     base.Foreground(o.fgMoreSubtle),
		DisabledSelected: base.Background(o.bgMostVisible).Foreground(o.fgMoreSubtle),
		Permission:       base.Foreground(o.fgMoreSubtle),
		Selected:         base.Background(o.primary).Foreground(o.fgBase),
		FileSize:         base.Foreground(o.fgMoreSubtle),
		EmptyDirectory:   base.Foreground(o.fgMoreSubtle).PaddingLeft(2).SetString("Empty directory"),
	}

	// borders
	s.ToolCallSuccess = lipgloss.NewStyle().Foreground(o.success).SetString(ToolSuccess)

	s.Header.Charm = base.Foreground(o.secondary)
	s.Header.Diagonals = base.Foreground(o.primary)
	s.Header.Percentage = muted
	s.Header.HypercreditIcon = base.Foreground(o.secondary)
	s.Header.Keystroke = muted
	s.Header.KeystrokeTip = subtle
	s.Header.WorkingDir = muted
	s.Header.GitBranch = muted
	s.Header.Separator = subtle
	s.Header.Wrapper = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Header.LogoGradCanvas = lipgloss.NewStyle()
	s.Header.LogoGradFromColor = o.secondary
	s.Header.LogoGradToColor = o.primary

	s.CompactDetails.Title = base
	s.CompactDetails.View = base.Padding(0, 1, 1, 1).Border(lipgloss.RoundedBorder()).BorderForeground(o.primary)
	s.CompactDetails.Version = lipgloss.NewStyle().Foreground(o.separator)

	// Tool rendering styles
	s.Tool.IconPending = base.Foreground(o.successMostSubtle).SetString(ToolPending)
	s.Tool.IconSuccess = base.Foreground(o.success).SetString(ToolSuccess)
	s.Tool.IconError = base.Foreground(o.error).SetString(ToolError)
	s.Tool.IconCancelled = muted.SetString(ToolPending)

	s.Tool.NameNormal = base.Foreground(o.info)
	s.Tool.NameNested = base.Foreground(o.info)

	s.Tool.ParamMain = subtle
	s.Tool.ParamKey = subtle
	s.Tool.Description = base

	// Content rendering - prepared styles that accept width parameter
	s.Tool.ContentLine = muted.Background(o.bgLeastVisible)
	s.Tool.ContentTruncation = muted.Background(o.bgLeastVisible)
	s.Tool.ContentCodeLine = base.Background(o.bgBase).PaddingLeft(2)
	s.Tool.ContentCodeTruncation = muted.Background(o.bgBase).PaddingLeft(2)
	s.Tool.ContentCodeBg = o.bgBase
	s.Tool.Body = base.PaddingLeft(2)

	// Deprecated - kept for backward compatibility
	s.Tool.ContentBg = muted.Background(o.bgLeastVisible)
	s.Tool.ContentText = muted
	s.Tool.ContentLineNumber = base.Foreground(o.fgMoreSubtle).Background(o.bgBase).PaddingRight(1).PaddingLeft(1)

	s.Tool.StateWaiting = base.Foreground(o.fgMostSubtle)
	s.Tool.StateCancelled = base.Foreground(o.fgMostSubtle)

	s.Tool.ErrorTag = base.Padding(0, 1).Background(o.destructive).Foreground(o.onPrimary)
	s.Tool.ErrorMessage = base.Foreground(o.fgSubtle)

	s.Tool.WarnTag = base.Padding(0, 1).Background(o.attention).Foreground(o.bgBase).Bold(true)
	s.Tool.WarnMessage = base.Foreground(o.fgSubtle)

	// Diff and multi-edit styles
	s.Tool.DiffTruncation = muted.Background(o.bgLeastVisible).PaddingLeft(2)
	s.Tool.NoteTag = base.Padding(0, 1).Background(o.info).Foreground(o.onPrimary)
	s.Tool.NoteMessage = base.Foreground(o.fgSubtle)

	// Job header styles
	s.Tool.JobIconPending = base.Foreground(o.successMostSubtle)
	s.Tool.JobIconError = base.Foreground(o.error)
	s.Tool.JobIconSuccess = base.Foreground(o.success)
	s.Tool.JobToolName = base.Foreground(o.info)
	s.Tool.JobAction = base.Foreground(o.infoMostSubtle)
	s.Tool.JobPID = muted
	s.Tool.JobDescription = subtle

	// Terminal tool header styles. The action chip is colored by what the
	// agent did to the session; keystrokes it sent get their own accent.
	s.Tool.TerminalActionStart = base.Foreground(o.success)
	s.Tool.TerminalActionWrite = base.Foreground(o.info)
	s.Tool.TerminalActionRead = base.Foreground(o.fgMoreSubtle)
	s.Tool.TerminalActionKill = base.Foreground(o.destructive)
	s.Tool.TerminalKeys = base.Foreground(o.secondary)

	// Agent task styles
	s.Tool.AgentTaskTag = base.Bold(true).Padding(0, 1).MarginLeft(2).Background(o.infoMoreSubtle).Foreground(o.onPrimary)
	s.Tool.AgentPrompt = muted
	s.Tool.AgentName = base.Foreground(o.infoMostSubtle)
	s.Tool.AgentLabel = base.Foreground(o.fgMostSubtle)
	s.Tool.AgentMessage = muted

	// Agentic fetch styles
	s.Tool.AgenticFetchPromptTag = base.Bold(true).Padding(0, 1).MarginLeft(2).Background(o.success).Foreground(badgeInk(o.success, o.separator, o.fgBase))

	// Todo styles
	s.Tool.TodoRatio = base.Foreground(o.infoMostSubtle)
	s.Tool.TodoCompletedIcon = base.Foreground(o.success)
	s.Tool.TodoInProgressIcon = base.Foreground(o.successMostSubtle)
	s.Tool.TodoPendingIcon = base.Foreground(o.fgMoreSubtle)
	s.Tool.TodoStatusNote = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Tool.TodoItem = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Tool.TodoJustStarted = lipgloss.NewStyle().Foreground(o.fgBase)

	// MCP styles
	s.Tool.MCPName = base.Foreground(o.info)
	s.Tool.MCPToolName = base.Foreground(o.infoMostSubtle)
	s.Tool.MCPArrow = base.Foreground(o.info).SetString(ArrowRightIcon)

	// Loading indicators for images, skills
	s.Tool.ResourceLoadedText = base.Foreground(o.success)
	s.Tool.ResourceLoadedIndicator = base.Foreground(o.successMostSubtle)
	s.Tool.ResourceName = base
	s.Tool.MediaType = base
	s.Tool.ResourceSize = base.Foreground(o.fgMoreSubtle)

	// Hook styles
	s.Tool.HookLabel = base.Foreground(o.successMoreSubtle)
	s.Tool.HookName = base
	s.Tool.HookMatcher = base.Foreground(o.fgMoreSubtle)
	s.Tool.HookArrow = base.Foreground(o.successMoreSubtle)
	s.Tool.HookDetail = base.Foreground(o.fgMoreSubtle)
	s.Tool.HookOK = base.Foreground(o.successMostSubtle)
	s.Tool.HookDenied = base.Foreground(o.error)
	s.Tool.HookDeniedLabel = base.Foreground(o.destructive)
	s.Tool.HookDeniedReason = base.Foreground(o.bgMostVisible)
	s.Tool.HookRewrote = base.Foreground(o.bgMostVisible)

	// Tool-call action verbs and result-list styling.
	s.Tool.ActionCreate = lipgloss.NewStyle().Foreground(o.successMoreSubtle)
	s.Tool.ActionDestroy = lipgloss.NewStyle().Foreground(o.destructive)
	s.Tool.ResultEmpty = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Tool.ResultTruncation = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Tool.ResultItemName = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Tool.ResultItemDesc = lipgloss.NewStyle().Foreground(o.fgMostSubtle)

	// Buttons
	s.Button.Focused = lipgloss.NewStyle().Foreground(o.onPrimary).Background(o.button)
	s.Button.Blurred = lipgloss.NewStyle().Foreground(o.fgBase).Background(o.buttonSubtle)
	s.Button.Inactive = lipgloss.NewStyle().Foreground(o.fgBase).Background(o.buttonInactive)
	s.Button.Hovered = lipgloss.NewStyle().Foreground(badgeInk(o.buttonHovered, o.onPrimary, o.fgBase)).Background(o.buttonHovered)
	s.Button.Negative = lipgloss.NewStyle().Foreground(o.onPrimary).Background(o.error)

	// Editor
	s.Editor.PromptNormalIconFocused = lipgloss.NewStyle().Foreground(o.success).Bold(true).SetString("  > ")
	s.Editor.PromptNormalIconBlurred = s.Editor.PromptNormalIconFocused.Foreground(o.fgMoreSubtle).Bold(false)
	s.Editor.PromptNormalFocused = lipgloss.NewStyle().Foreground(o.successMostSubtle).SetString("::: ")
	s.Editor.PromptNormalBlurred = s.Editor.PromptNormalFocused.Foreground(o.fgMoreSubtle)
	// The bullet is 1 cell everywhere (unlike ⏸, whose rendered width is
	// terminal-dependent), so the badge fills the 4-cell prompt column
	// exactly and stays flush with the ":::" continuation dots.
	s.Editor.PromptPlanIconFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.onPrimary).Background(o.primary).Bold(true).SetString(" ⏸ ")
	s.Editor.PromptPlanIconBlurred = s.Editor.PromptPlanIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.PromptPlanDotsFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.primary).SetString(":::")
	s.Editor.PromptPlanDotsBlurred = s.Editor.PromptPlanDotsFocused.Foreground(o.fgMoreSubtle)
	s.Editor.PromptYoloIconFocused = lipgloss.NewStyle().MarginRight(1).Foreground(badgeInk(o.busy, o.bgBase, o.fgBase)).Background(o.busy).Bold(true).SetString(" ! ")
	s.Editor.PromptYoloIconBlurred = s.Editor.PromptYoloIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.PromptYoloDotsFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.warningSubtle).SetString(":::")
	s.Editor.PromptYoloDotsBlurred = s.Editor.PromptYoloDotsFocused.Foreground(o.fgMoreSubtle)
	s.Editor.PromptBangIconFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.onPrimary).Background(o.primary).Bold(true).SetString(" ! ")
	s.Editor.PromptBangIconBlurred = s.Editor.PromptBangIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.PromptBangDotsFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.primary).SetString(":::")
	s.Editor.PromptBangDotsBlurred = s.Editor.PromptBangDotsFocused.Foreground(o.fgMoreSubtle)
	s.Editor.PromptQuestionIconFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.fgBase).Background(o.primary).Bold(true).SetString(" ? ")
	s.Editor.PromptQuestionIconBlurred = s.Editor.PromptQuestionIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.QuestionSelected = lipgloss.NewStyle().Foreground(o.secondary).Bold(true)
	s.Editor.QuestionUnselected = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Editor.QuestionBody = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Editor.QuestionConfirm = lipgloss.NewStyle().Foreground(o.primary).Bold(true)
	s.Editor.QuestionNote = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Editor.QuestionCursorBar = lipgloss.NewStyle().Foreground(o.secondary)
	s.Editor.QuestionRadioOn = lipgloss.NewStyle().Foreground(o.secondary).SetString(RadioOn)
	s.Editor.QuestionRadioOff = lipgloss.NewStyle().Foreground(o.fgSubtle).SetString(RadioOff)
	s.Editor.QuestionCheckOn = lipgloss.NewStyle().Foreground(o.secondary).SetString(RadioOn)
	s.Editor.QuestionCheckOff = lipgloss.NewStyle().Foreground(o.fgSubtle).SetString(RadioOff)
	// Sysadmin
	s.Editor.PromptSysadminIconFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.bgBase).Background(o.destructive).Bold(true).SetString(" # ")
	s.Editor.PromptSysadminIconBlurred = s.Editor.PromptSysadminIconFocused.Foreground(o.bgBase).Background(o.fgMoreSubtle)
	s.Editor.PromptSysadminDotsFocused = lipgloss.NewStyle().MarginRight(1).Foreground(o.destructive).SetString(":::")
	s.Editor.PromptSysadminDotsBlurred = s.Editor.PromptSysadminDotsFocused.Foreground(o.fgMoreSubtle)

	s.Radio.On = lipgloss.NewStyle().Foreground(o.fgSubtle).SetString(RadioOn)
	s.Radio.Off = lipgloss.NewStyle().Foreground(o.fgSubtle).SetString(RadioOff)
	s.Radio.Label = lipgloss.NewStyle().Foreground(o.fgSubtle)

	// What the pointer is on lights in this color.
	lit := lipgloss.Blend1D(3, o.secondary, o.fgBase)[1]

	// Tabs for batch question forms. All borders use charple
	// (primary). Active tab has an open bottom that merges with
	// the content area; inactive tabs have a closed bottom. First
	// tab gets a right-angle bottom-left corner at draw time.
	borderColor := uv.Style{Fg: o.primary}
	inactiveBorder := uv.RoundedBorder().Style(borderColor)
	inactiveBorder.BottomLeft = uv.Side{Content: "┴", Style: borderColor}
	inactiveBorder.BottomRight = uv.Side{Content: "┴", Style: borderColor}
	activeBorder := uv.RoundedBorder().Style(borderColor)
	activeBorder.Bottom = uv.Side{Content: " ", Style: borderColor}
	activeBorder.BottomLeft = uv.Side{Content: "┘", Style: borderColor}
	activeBorder.BottomRight = uv.Side{Content: "└", Style: borderColor}

	s.Tab.ActiveBorder = activeBorder
	s.Tab.InactiveBorder = inactiveBorder

	blurredBorderColor := uv.Style{Fg: o.fgMoreSubtle}
	inactiveBorderBlurred := uv.RoundedBorder().Style(blurredBorderColor)
	inactiveBorderBlurred.BottomLeft = uv.Side{Content: "┴", Style: blurredBorderColor}
	inactiveBorderBlurred.BottomRight = uv.Side{Content: "┴", Style: blurredBorderColor}
	activeBorderBlurred := uv.RoundedBorder().Style(blurredBorderColor)
	activeBorderBlurred.Bottom = uv.Side{Content: " ", Style: blurredBorderColor}
	activeBorderBlurred.BottomLeft = uv.Side{Content: "┘", Style: blurredBorderColor}
	activeBorderBlurred.BottomRight = uv.Side{Content: "└", Style: blurredBorderColor}
	s.Tab.ActiveBorderBlurred = activeBorderBlurred
	s.Tab.InactiveBorderBlurred = inactiveBorderBlurred

	s.Tab.ActiveStyle = uv.Style{Fg: o.fgBase}
	s.Tab.InactiveStyle = uv.Style{Fg: o.fgMoreSubtle}

	// Logo
	s.Logo.FieldColor = o.primary
	s.Logo.TitleColorA = o.secondary
	s.Logo.TitleColorB = o.primary
	s.Logo.CharmColor = o.secondary
	s.Logo.VersionColor = o.primary
	s.Logo.SmallCharm = lipgloss.NewStyle().Foreground(o.secondary)
	s.Logo.SmallDiagonals = lipgloss.NewStyle().Foreground(o.primary)
	s.Logo.GradCanvas = lipgloss.NewStyle()
	s.Logo.SmallGradFromColor = o.secondary
	s.Logo.SmallGradToColor = o.primary

	// Section
	s.Section.Title = subtle
	s.Section.Line = base.Foreground(o.separator)

	// Initialize
	s.Initialize.Header = base
	s.Initialize.Content = muted
	s.Initialize.Accent = base.Foreground(o.successMostSubtle)

	// ResourceGroup (LSP/MCP/skills sidebar lists).
	s.Resource.Heading = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.Name = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Resource.StatusText = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.OfflineIcon = lipgloss.NewStyle().Foreground(o.bgMostVisible).SetString("●")
	s.Resource.BusyIcon = s.Resource.OfflineIcon.Foreground(o.busy)
	s.Resource.ErrorIcon = s.Resource.OfflineIcon.Foreground(o.destructive)
	s.Resource.OnlineIcon = s.Resource.OfflineIcon.Foreground(o.successMostSubtle)
	s.Resource.OnlineText = lipgloss.NewStyle().Foreground(o.successMostSubtle)
	// Same green as OnlineIcon but with no preset glyph, for callers that
	// supply their own (e.g. an animated spinner).
	s.Resource.WorkingIcon = lipgloss.NewStyle().Foreground(o.successMostSubtle)
	s.Resource.NeedsAuthIcon = s.Resource.OfflineIcon.Foreground(o.attention)
	s.Resource.DisabledIcon = lipgloss.NewStyle().Foreground(o.fgMoreSubtle).SetString("●")
	s.Resource.AdditionalText = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.CapabilityCount = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Resource.RowTitleBase = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Resource.RowDescBase = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Resource.DefaultTitleFg = o.fgMoreSubtle
	s.Resource.DefaultDescFg = o.fgMostSubtle

	// LSP
	s.LSP.ErrorDiagnostic = base.Foreground(o.error)
	s.LSP.WarningDiagnostic = base.Foreground(o.warningSubtle)
	s.LSP.HintDiagnostic = base.Foreground(o.fgSubtle)
	s.LSP.InfoDiagnostic = base.Foreground(o.info)

	// Files
	s.Files.Path = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Files.Additions = lipgloss.NewStyle().Foreground(o.successMostSubtle)
	s.Files.Deletions = lipgloss.NewStyle().Foreground(o.error)
	s.Files.SectionTitle = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Files.EmptyMessage = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Files.TruncationHint = lipgloss.NewStyle().Foreground(o.fgMostSubtle)

	// Sidebar
	s.Sidebar.SessionTitle = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Sidebar.WorkingDir = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)

	// ModelInfo
	s.ModelInfo.Icon = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.ModelInfo.Name = lipgloss.NewStyle().Foreground(o.fgBase)
	s.ModelInfo.Provider = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.ModelInfo.ProviderFallback = lipgloss.NewStyle().Foreground(o.fgMoreSubtle).PaddingLeft(2)
	s.ModelInfo.Reasoning = lipgloss.NewStyle().Foreground(o.fgMostSubtle).PaddingLeft(2)
	s.ModelInfo.TokenCount = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.ModelInfo.TokenPercentage = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.ModelInfo.EstimatedUsagePrefix = s.ModelInfo.TokenPercentage
	s.ModelInfo.Cost = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.ModelInfo.HypercreditIcon = lipgloss.NewStyle().Foreground(o.secondary)
	s.ModelInfo.HypercreditText = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)

	// ResourceGroup
	s.Resource.DefaultTitleFg = o.fgMoreSubtle
	s.Resource.DefaultDescFg = o.fgMostSubtle

	// Chat
	messageFocussedBorder := lipgloss.Border{
		Left: "▌",
	}
	s.Messages.NoContent = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Messages.UserBlurred = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.primary).BorderStyle(lipgloss.NormalBorder())
	s.Messages.UserFocused = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.primary).BorderStyle(messageFocussedBorder)
	// A queued prompt reads like the message it becomes, but on a card with
	// a bar in the warning hue until it is sent.
	s.Messages.UserQueued = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.warning).BorderStyle(lipgloss.NormalBorder())
	s.Messages.UserQueuedBg = blendTint(o.warning, o.bgBase, queuedWashBlend)
	s.Messages.UserQueuedFocused = s.Messages.UserQueued.BorderStyle(messageFocussedBorder)
	// Its cancel button rests quiet, stands out on the selected card and
	// turns into a destructive chip under the pointer, like the attachment
	// one about to delete.
	s.Messages.QueuedCancel = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Messages.QueuedCancelFocused = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Messages.QueuedCancelHovered = lipgloss.NewStyle().Background(o.destructive).Foreground(o.fgBase)
	s.Messages.AssistantBlurred = s.Messages.NoContent.PaddingLeft(2)
	s.Messages.AssistantFocused = s.Messages.NoContent.PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.successMostSubtle).BorderStyle(messageFocussedBorder)
	s.Messages.Thinking = lipgloss.NewStyle().MaxHeight(10)
	s.Messages.ErrorTag = lipgloss.NewStyle().Padding(0, 1).
		Background(o.destructive).Foreground(o.onPrimary)
	s.Messages.ErrorTitle = lipgloss.NewStyle().Foreground(o.fgSubtle)
	s.Messages.ErrorDetails = lipgloss.NewStyle().Foreground(o.fgMostSubtle)

	// Message item styles
	s.Messages.ToolCallFocused = muted.PaddingLeft(1).
		BorderStyle(messageFocussedBorder).
		BorderLeft(true).
		BorderForeground(o.successMostSubtle)
	s.Messages.ToolCallBlurred = muted.PaddingLeft(2)
	// No padding or border for compact tool calls within messages
	s.Messages.ToolCallCompact = muted

	// ANSI 16-color palette (indices 0-7 normal, 8-15 bright). Used to
	// remap raw terminal color codes in command output onto legible
	// colors. See [Styles.ANSI].
	s.ANSI = [16]color.Color{
		o.ansiBlack, o.ansiRed, o.ansiGreen, o.ansiYellow,
		o.ansiBlue, o.ansiMagenta, o.ansiCyan, o.ansiWhite,
		o.ansiBrightBlack, o.ansiBrightRed, o.ansiBrightGreen, o.ansiBrightYellow,
		o.ansiBrightBlue, o.ansiBrightMagenta, o.ansiBrightCyan, o.ansiBrightWhite,
	}

	// Shell (bang mode) item styles.
	s.Messages.ShellBarFocused = lipgloss.NewStyle().PaddingLeft(1).
		BorderStyle(messageFocussedBorder).BorderLeft(true).
		BorderForeground(o.primary)
	s.Messages.ShellBarBlurred = lipgloss.NewStyle().PaddingLeft(1).BorderLeft(true).
		BorderForeground(o.bgMostVisible).BorderStyle(lipgloss.NormalBorder())
	s.Messages.ShellPrompt = base.Foreground(o.primary).Bold(true)
	s.Messages.ShellPromptBlurred = base.Foreground(o.fgMoreSubtle)
	s.Messages.ShellCommand = base.Foreground(o.fgBase)
	s.Messages.ShellOutput = lipgloss.NewStyle().Foreground(o.fgSubtle)
	s.Messages.ShellExitCode = lipgloss.NewStyle().Foreground(o.destructive)
	s.Messages.ShellTruncation = muted

	s.Messages.SectionHeader = base.PaddingLeft(2)
	s.Messages.AssistantInfoIcon = subtle
	s.Messages.AssistantInfoModel = muted
	s.Messages.AssistantInfoProvider = subtle
	s.Messages.AssistantInfoDuration = subtle
	s.Messages.SubduedHypercreditIcon = subtle
	s.Messages.AssistantCanceled = lipgloss.NewStyle().Foreground(s.CanceledLabelColor).Italic(true)

	// Plan section styles. The plan card is a bordered box with no background
	// fill: the terminal background shows through, and only intentional chips
	// (inline code, H1 badge) keep a background of their own.
	s.Messages.PlanBox = lipgloss.NewStyle().
		Foreground(o.fgBase).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(o.plan).
		Padding(1, 2)

	// Channel message metadata styles.
	s.Messages.ChannelInfoIcon = subtle
	s.Messages.ChannelInfoSender = muted
	s.Messages.ChannelInfoProvider = subtle
	s.Messages.ChannelInfoTimestamp = subtle

	// Compaction section styles. A checkpoint is not a reply, and the
	// scissors rule is how the transcript says so; info rather than plan's
	// hue keeps the two distinguishable when a plan gets summarized later.
	s.Messages.CompactionScissors = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Messages.CompactionHeader = lipgloss.NewStyle().
		Foreground(o.info).Bold(true)
	s.Messages.CompactionNote = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)

	// Thinking section styles
	s.Messages.ThinkingBox = subtle.Background(o.bgLeastVisible)
	s.Messages.ThinkingTruncationHint = muted
	s.Messages.ThinkingFooterTitle = subtle
	s.Messages.ThinkingFooterDuration = subtle

	// Text selection.
	s.TextSelection = lipgloss.NewStyle().Foreground(o.onPrimary).Background(o.primary)

	// Dialog styles
	s.Dialog.Title = base.Padding(0, 1).Foreground(o.primary)
	s.Dialog.TitleText = base.Foreground(o.primary)
	s.Dialog.TitleError = base.Foreground(o.destructive)
	s.Dialog.TitleAccent = base.Foreground(o.success).Bold(true)
	s.Dialog.TitleLineBase = lipgloss.NewStyle()
	s.Dialog.TitleGradFromColor = o.primary
	s.Dialog.TitleGradToColor = o.secondary

	// Dialog.ListItem (commands, reasoning, models). The info column holds
	// secondary hints like keybind shortcuts, so mute it when blurred and
	// keep it readable on the focused row.
	s.Dialog.ListItem.InfoBlurred = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Dialog.ListItem.InfoFocused = lipgloss.NewStyle().Foreground(o.onPrimary)

	// Dialog.Models
	s.Dialog.Models.ConfiguredText = lipgloss.NewStyle().Foreground(o.fgMostSubtle)

	// Dialog.Permissions
	s.Dialog.Permissions.KeyText = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Dialog.Permissions.ValueText = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Dialog.Permissions.ParamsBg = o.bgLessVisible

	// Dialog.Quit
	s.Dialog.Quit.Content = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Dialog.Quit.Hint = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Dialog.Quit.Warning = lipgloss.NewStyle().Foreground(o.destructive)
	s.Dialog.Quit.Frame = lipgloss.NewStyle().BorderForeground(o.primary).Border(lipgloss.RoundedBorder()).Padding(1, 1)

	// Dialog.ModeMenu. Each mode's accent is the fill of its status badge,
	// so the menu previews the badge a choice leads to.
	s.Dialog.ModeMenu.Border = lipgloss.NewStyle().Foreground(o.primary)
	s.Dialog.ModeMenu.Title = base.Foreground(o.primary)
	s.Dialog.ModeMenu.Name = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Dialog.ModeMenu.Desc = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Dialog.ModeMenu.Key = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Dialog.ModeMenu.DefaultTag = lipgloss.NewStyle().Foreground(o.fgMoreSubtle).SetString("(default)")
	s.Dialog.ModeMenu.Check = lipgloss.NewStyle().Foreground(o.successMoreSubtle).SetString(CheckIcon)
	s.Dialog.ModeMenu.NormalAccent = o.success
	s.Dialog.ModeMenu.PlanAccent = o.primary
	s.Dialog.ModeMenu.AutoAccent = o.warning
	s.Dialog.ModeMenu.YoloAccent = o.busy
	s.Dialog.ModeMenu.SysadminAccent = o.destructive
	s.Dialog.View = base.Border(lipgloss.RoundedBorder()).BorderForeground(o.primary)
	s.Dialog.PrimaryText = base.Padding(0, 1).Foreground(o.primary)
	s.Dialog.SecondaryText = base.Padding(0, 1).Foreground(o.fgMostSubtle)
	s.Dialog.HelpView = base.Padding(0, 1).AlignHorizontal(lipgloss.Left)
	s.Dialog.Help.ShortKey = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Help.ShortDesc = base.Foreground(o.fgMostSubtle)
	s.Dialog.Help.ShortSeparator = base.Foreground(o.separator)
	s.Dialog.Help.Ellipsis = base.Foreground(o.separator)
	s.Dialog.Help.FullKey = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Help.FullDesc = base.Foreground(o.fgMostSubtle)
	s.Dialog.Help.FullSeparator = base.Foreground(o.separator)
	s.Dialog.NormalItem = base.Padding(0, 1).Foreground(o.fgBase)
	s.Dialog.SelectedItem = base.Padding(0, 1).Background(o.primary).Foreground(o.onPrimary)
	s.Dialog.NeutralItem = s.Dialog.NormalItem.Background(o.bgLessVisible)
	s.Dialog.InputPrompt = base.Margin(1, 1)
	s.Dialog.PromptMessage = base.Foreground(o.fgSubtle).Padding(0, 1)
	s.Dialog.PromptKey = base.Foreground(o.fgSubtle).Padding(0, 1)
	s.Dialog.SSHMessage = base.Foreground(o.fgSubtle).Padding(0, 1)
	s.Dialog.SSHKey = base.Foreground(o.fgSubtle).Padding(0, 1)
	s.Dialog.SSHKeyValue = base.Foreground(o.fgMoreSubtle)

	s.Dialog.List = base.Margin(0, 0, 1, 0)
	s.Dialog.ContentPanel = base.Background(o.bgLessVisible).Foreground(o.fgBase).Padding(1, 2)
	s.Dialog.ContentPanelBg = o.bgLessVisible
	s.Dialog.Spinner = base.Foreground(o.secondary)
	s.Dialog.ScrollbarThumb = base.Foreground(o.secondary)
	s.Dialog.ScrollbarTrack = base.Foreground(o.separator)
	s.Dialog.ScrollbarHover = base.Foreground(lit)
	s.Dialog.ScrollbarPress = base.Foreground(o.fgBase)

	s.Dialog.ImagePreview = lipgloss.NewStyle().Padding(0, 1).Foreground(o.fgMostSubtle)

	// API key input dialog
	s.Dialog.APIKey.Spinner = base.Foreground(o.success)

	// Auth method choice dialog: the selected card lights up in the success
	// color while the other stays quiet.
	s.Dialog.AuthMethod.Prompt = base.Padding(0, 1)
	s.Dialog.AuthMethod.CardBlurred = base.Border(lipgloss.RoundedBorder()).BorderForeground(o.separator).Foreground(o.fgMostSubtle)
	s.Dialog.AuthMethod.CardFocused = base.Border(lipgloss.RoundedBorder()).BorderForeground(o.success).Foreground(o.success)

	// OAuth dialog
	s.Dialog.OAuth.Spinner = base.Foreground(o.successMoreSubtle)
	s.Dialog.OAuth.Instructions = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Dialog.OAuth.UserCode = lipgloss.NewStyle().Bold(true).Foreground(o.fgBase)
	s.Dialog.OAuth.Success = lipgloss.NewStyle().Foreground(o.successMoreSubtle)
	s.Dialog.OAuth.Link = lipgloss.NewStyle().Foreground(o.successMostSubtle).Underline(true)
	s.Dialog.OAuth.Enter = lipgloss.NewStyle().Foreground(o.keyword)
	s.Dialog.OAuth.ErrorText = lipgloss.NewStyle().Foreground(o.error)
	s.Dialog.OAuth.StatusText = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Dialog.OAuth.UserCodeBg = o.bgLeastVisible

	s.Dialog.Arguments.Content = base.Padding(1)
	s.Dialog.Arguments.Description = base.MarginBottom(1)
	s.Dialog.Arguments.InputLabelBlurred = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Arguments.InputLabelFocused = base
	s.Dialog.Arguments.InputRequiredMarkBlurred = base.Foreground(o.fgMoreSubtle).SetString("*")
	s.Dialog.Arguments.InputRequiredMarkFocused = base.Foreground(o.primary).Bold(true).SetString("*")

	s.Dialog.Sessions.DeletingTitle = s.Dialog.Title.Foreground(o.destructive)
	s.Dialog.Sessions.DeletingView = s.Dialog.View.BorderForeground(o.destructive)
	s.Dialog.Sessions.DeletingMessage = base.Padding(1)
	s.Dialog.Sessions.DeletingTitleGradientFromColor = o.destructive
	s.Dialog.Sessions.DeletingTitleGradientToColor = o.primary
	s.Dialog.Sessions.DeletingItemBlurred = s.Dialog.NormalItem.Foreground(o.fgMostSubtle)
	s.Dialog.Sessions.DeletingItemFocused = s.Dialog.SelectedItem.Background(o.destructive).Foreground(o.onPrimary)

	s.Dialog.Sessions.RenamingingTitle = s.Dialog.Title.Foreground(o.warningSubtle)
	s.Dialog.Sessions.RenamingView = s.Dialog.View.BorderForeground(o.warningSubtle)
	s.Dialog.Sessions.RenamingingMessage = base.Padding(1)
	s.Dialog.Sessions.RenamingTitleGradientFromColor = o.warningSubtle
	s.Dialog.Sessions.RenamingTitleGradientToColor = o.accent
	s.Dialog.Sessions.RenamingItemBlurred = s.Dialog.NormalItem.Foreground(o.fgMostSubtle)
	s.Dialog.Sessions.RenamingingItemFocused = s.Dialog.SelectedItem.UnsetBackground().UnsetForeground()
	s.Dialog.Sessions.RenamingPlaceholder = base.Foreground(o.fgMoreSubtle)
	s.Dialog.Sessions.InfoBlurred = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Dialog.Sessions.InfoFocused = lipgloss.NewStyle().Foreground(o.onPrimary)

	s.Status.Help = lipgloss.NewStyle().Padding(0, 1)
	s.Status.ModeBadgeNormal = lipgloss.NewStyle().Foreground(badgeInk(o.success, o.bgBase, o.fgBase)).Background(o.success).Padding(0, 1).Bold(true).SetString("NORMAL")
	s.Status.ModeBadgePlan = lipgloss.NewStyle().Foreground(o.fgBase).Background(o.primary).Padding(0, 1).Bold(true).SetString("PLAN")
	s.Status.ModeBadgeAuto = lipgloss.NewStyle().Foreground(badgeInk(o.warning, o.bgBase, o.fgBase)).Background(o.warning).Padding(0, 1).Bold(true).SetString("AUTO")
	s.Status.ModeBadgeYolo = lipgloss.NewStyle().Foreground(badgeInk(o.busy, o.bgBase, o.fgBase)).Background(o.busy).Padding(0, 1).Bold(true).SetString("YOLO")
	s.Status.ModeBadgeSysadmin = lipgloss.NewStyle().Foreground(badgeInk(o.destructive, o.bgBase, o.fgBase)).Background(o.destructive).Padding(0, 1).Bold(true).SetString("SYSADMIN")
	s.Status.EditorModeNormal = lipgloss.NewStyle().Foreground(badgeInk(o.secondary, o.bgBase, o.fgBase)).Background(o.secondary).Padding(0, 1).Bold(true)
	s.Status.EditorModeInsert = lipgloss.NewStyle().Foreground(badgeInk(o.info, o.bgBase, o.fgBase)).Background(o.info).Padding(0, 1).Bold(true)
	s.Status.ModeBannerPlanBadge = s.Status.ModeBadgePlan
	s.Status.ModeBannerPlan = lipgloss.NewStyle().Foreground(o.fgBase).Background(o.planMoreSubtle).Padding(0, 1)
	s.Status.ModeBannerYoloBadge = s.Status.ModeBadgeYolo
	s.Status.ModeBannerYolo = lipgloss.NewStyle().Foreground(badgeInk(o.yolo, o.bgBase, o.fgBase)).Background(o.yolo).Padding(0, 1)
	s.Status.ModeBannerSysadminBadge = s.Status.ModeBadgeSysadmin
	s.Status.ModeBannerSysadmin = lipgloss.NewStyle().Foreground(badgeInk(o.destructiveSubtle, o.bgBase, o.fgBase)).Background(o.destructiveSubtle).Padding(0, 1)
	s.Status.ModeBannerAutoBadge = s.Status.ModeBadgeAuto
	s.Status.ModeBannerAuto = lipgloss.NewStyle().Foreground(badgeInk(o.warningSubtle, o.bgBase, o.fgBase)).Background(o.warningSubtle).Padding(0, 1)
	s.Status.ModeBannerCodeBadge = s.Status.ModeBadgeNormal
	s.Status.ModeBannerCode = lipgloss.NewStyle().Foreground(badgeInk(o.bgMostVisible, o.fgBase, o.bgBase)).Background(o.bgMostVisible).Padding(0, 1)
	// The badges and toasts write a background role on a status fill;
	// badgeInk swaps it for fgBase where that reads better (light themes).
	s.Status.SuccessIndicator = base.Foreground(badgeInk(o.success, o.bgLessVisible, o.fgBase)).Background(o.success).Padding(0, 1).Bold(true).SetString("OKAY!")
	s.Status.InfoIndicator = s.Status.SuccessIndicator
	s.Status.UpdateIndicator = s.Status.SuccessIndicator.SetString("HEY!")
	s.Status.WarnIndicator = s.Status.SuccessIndicator.Foreground(badgeInk(o.warning, o.bgMostVisible, o.fgBase)).Background(o.warning).SetString("WARNING")
	s.Status.ErrorIndicator = s.Status.SuccessIndicator.Foreground(badgeInk(o.destructive, o.bgBase, o.fgBase)).Background(o.destructive).SetString("ERROR")
	s.Status.SuccessMessage = base.Foreground(badgeInk(o.successMostSubtle, o.bgLessVisible, o.fgBase)).Background(o.successMostSubtle).Padding(0, 1)
	s.Status.InfoMessage = s.Status.SuccessMessage
	s.Status.UpdateMessage = s.Status.SuccessMessage
	s.Status.WarnMessage = s.Status.SuccessMessage.Foreground(badgeInk(o.warningSubtle, o.bgMostVisible, o.fgBase)).Background(o.warningSubtle)
	s.Status.ErrorMessage = s.Status.SuccessMessage.Foreground(o.onPrimary).Background(o.error)

	// Completions styles
	s.Completions.Normal = base.Background(o.bgLessVisible).Foreground(o.fgBase)
	s.Completions.Focused = base.Background(o.primary).Foreground(o.onPrimary)
	s.Completions.Match = base.Underline(true)

	// Attachments styles
	attachmentIconStyle := base.Foreground(badgeInk(o.success, o.bgLessVisible, o.fgBase)).Background(o.success).Padding(0, 1)
	s.Attachments.Image = attachmentIconStyle.SetString(ImageIcon)
	s.Attachments.Text = attachmentIconStyle.SetString(TextIcon)
	s.Attachments.Skill = attachmentIconStyle.SetString(SkillIcon)
	s.Attachments.Normal = base.Padding(0, 1).Background(o.fgMoreSubtle).Foreground(o.fgBase)
	// A highlighted chip darkens both halves toward the background.
	nameDim := blendTint(o.bgBase, o.fgMoreSubtle, attachmentHighlightBlend)
	s.Attachments.Focused = s.Attachments.Normal.Background(nameDim).Foreground(badgeInk(nameDim, o.fgBase, o.bgBase))
	iconDim := blendTint(o.bgBase, o.success, attachmentHighlightBlend)
	s.Attachments.IconFocused = base.Background(iconDim).Foreground(badgeInk(iconDim, o.bgLessVisible, o.fgBase))
	// Remove and Deleting share the same slot on the right side of a chip
	// and must keep the same geometry so toggling delete-mode doesn't
	// shift the chips. Padding(0, 1) puts a colored cell on each side of the
	// glyph so it isn't flush against the box edge, while MarginRight(1)
	// keeps a transparent gap between adjacent chips.
	s.Attachments.Remove = base.Padding(0, 1).MarginRight(1).Background(o.bgLessVisible).Foreground(o.fgSubtle).SetString(RemoveIcon)
	s.Attachments.RemoveHover = s.Attachments.Remove.Background(o.destructive).Foreground(o.fgBase)
	s.Attachments.Deleting = base.Padding(0, 1).MarginRight(1).Bold(true).Background(o.destructive).Foreground(o.fgBase)
	s.Attachments.More = base.Foreground(o.fgSubtle)

	// Pills styles
	s.Pills.Base = base.Padding(0, 1)
	s.Pills.Focused = base.Padding(0, 1).BorderStyle(lipgloss.RoundedBorder()).BorderForeground(o.bgMostVisible)
	s.Pills.Hovered = s.Pills.Focused.BorderForeground(o.fgMoreSubtle)
	s.Pills.TodoLabel = lipgloss.NewStyle().Foreground(o.fgBase)
	s.Pills.TodoProgress = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Pills.TodoCurrentTask = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Pills.TodoSpinner = lipgloss.NewStyle().Foreground(o.successMostSubtle)
	s.Pills.HelpKey = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Pills.HelpText = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Pills.Area = base
	// The top edge fills in the greens of the to-do icons, done to bright.
	// The share in progress takes the lit frame's color, so it stands out
	// from the frame and blends in when the pointer lights the frame up.
	s.Pills.ProgressFromColor = o.successMostSubtle
	s.Pills.ProgressToColor = o.success
	s.Pills.ProgressActive = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Pills.ProgressGlow = lipgloss.NewStyle().Foreground(o.successMoreSubtle)

	// Terminal styles. The embedded interactive terminal gets a
	// low-contrast frame like the pills, and its emulator defaults come
	// from the theme so child output stays legible on the themed
	// background.
	s.Terminal.Border = base.
		BorderStyle(lipgloss.RoundedBorder()).
		BorderForeground(o.bgMostVisible)
	s.Terminal.BorderFocused = s.Terminal.Border.BorderForeground(o.primary)
	s.Terminal.Header = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Terminal.Hint = lipgloss.NewStyle().Foreground(o.fgMostSubtle)
	s.Terminal.Owner = lipgloss.NewStyle().Foreground(o.fgMoreSubtle)
	s.Terminal.Running = lipgloss.NewStyle().Foreground(o.ansiBrightGreen)
	s.Terminal.RunningLabel = lipgloss.NewStyle().Foreground(o.successMoreSubtle)
	s.Terminal.Exited = lipgloss.NewStyle().Foreground(o.error)
	s.Terminal.TooSmall = lipgloss.NewStyle().Foreground(o.fgSubtle)
	s.Terminal.Fg = o.fgSubtle
	s.Terminal.Bg = o.bgBase
	s.Terminal.Cursor = o.secondary

	return s
}

// withMarkdownBackground returns a copy of cfg with bg applied to every style
// primitive that does not already set its own background, so glamour paints an
// uninterrupted background under all rendered text. Primitives that carry an
// intentional background of their own (e.g. H1, inline code) keep it.
