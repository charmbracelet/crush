// Package hexy holds the Hypercredit icon, hexy, as Glyph Protocol payloads,
// so terminals that support the protocol draw it instead of a stand-in
// character.
//
// See: https://github.com/raphamorim/rio/blob/main/specs/glyph-protocol.md
package hexy

//go:generate go run ./gen

import (
	"slices"

	"github.com/charmbracelet/x/ansi"
)

// Codepoint is where hexy is registered, the first codepoint of the Glyph
// Protocol registration block.
const Codepoint = ansi.GlyphBlockStart

// Register returns the sequence that registers hexy at [Codepoint], one cell
// wide and reporting failures only, in the first format of vg and glyf that
// formats lists. It returns false when the terminal takes neither.
func Register(formats []string) (string, bool) {
	var seq string
	var err error
	switch {
	case slices.Contains(formats, string(ansi.GlyphFormatVG)):
		seq, err = ansi.RegisterGlyph(Codepoint, []byte(vgPayload), ansi.GlyphRegistration{
			Format:  ansi.GlyphFormatVG,
			Reply:   ansi.GlyphReplyErrors,
			Width:   1,
			ViewBox: vgViewBox,
		})
	case slices.Contains(formats, string(ansi.GlyphFormatGlyf)):
		seq, err = ansi.RegisterGlyph(Codepoint, []byte(glyfPayload), ansi.GlyphRegistration{
			Format:       ansi.GlyphFormatGlyf,
			Reply:        ansi.GlyphReplyErrors,
			Width:        1,
			UnitsPerEm:   glyfUPM,
			AdvanceWidth: glyfAdvance,
			LineHeight:   glyfLineHeight,
			YMin:         glyfYMin,
		})
	default:
		return "", false
	}
	// The payloads are generated within the limits, which the tests check.
	return seq, err == nil
}
