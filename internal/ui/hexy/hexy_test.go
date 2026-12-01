package hexy

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestRegister(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		formats []string
		fmt     string
		ok      bool
	}{
		"kitty and rio offer vg": {formats: []string{"vg", "glyf", "colrv0", "colrv1"}, fmt: "fmt=vg", ok: true},
		"ghostty offers glyf":    {formats: []string{"glyf"}, fmt: "fmt=glyf", ok: true},
		"order does not matter":  {formats: []string{"glyf", "vg"}, fmt: "fmt=vg", ok: true},
		"colour formats only":    {formats: []string{"colrv0", "colrv1"}},
		"no formats":             {},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			seq, ok := Register(c.formats)
			require.Equal(t, c.ok, ok)
			if !ok {
				require.Empty(t, seq)
				return
			}
			require.True(t, strings.HasPrefix(seq, "\x1b_25a1;r;cp=100000;"+c.fmt+";reply=2;width=1;"), seq)
			require.True(t, strings.HasSuffix(seq, "\x1b\\"))
		})
	}
}

func TestGlyphFitsOneCell(t *testing.T) {
	t.Parallel()
	// kitty spans a glyph over ceil(w/h * cell height / cell width) cells,
	// and cells are rarely more than three times as tall as wide.
	require.LessOrEqual(t, vgViewBox[2]/vgViewBox[3], 1.0/3)
	require.LessOrEqual(t, float64(glyfAdvance)/glyfLineHeight, 1.0/3)
	// Centred on the icon, which spans 0 to the em vertically.
	require.Equal(t, glyfUPM, 2*glyfYMin+glyfLineHeight)
}

func TestVGPayload(t *testing.T) {
	t.Parallel()
	require.LessOrEqual(t, len(vgPayload), 32*1024)
	for _, c := range vgPayload {
		require.True(t, c >= 0x20 && c <= 0x7e && c != ';', "invalid vg byte %q", c)
	}
	for _, layer := range strings.Split(vgPayload, "|") {
		// One colour that follows the theme's foreground.
		require.True(t, strings.HasPrefix(layer, "fill=nonzero,fg:M"), layer)
	}
	_, err := ansi.RegisterGlyph(Codepoint, []byte(vgPayload), ansi.GlyphRegistration{Format: ansi.GlyphFormatVG, ViewBox: vgViewBox})
	require.NoError(t, err)
}

func TestGlyfPayload(t *testing.T) {
	t.Parallel()
	b := []byte(glyfPayload)
	require.LessOrEqual(t, len(b), 32*1024)
	u16 := func(off int) int { return int(binary.BigEndian.Uint16(b[off:])) }

	contours := int(int16(u16(0))) //nolint:gosec // signed header field
	require.Positive(t, contours, "a simple glyph has a positive contour count; composites are negative")
	xMin, yMin, xMax, yMax := int16(u16(2)), int16(u16(4)), int16(u16(6)), int16(u16(8)) //nolint:gosec // signed header fields
	require.Less(t, xMin, xMax)
	require.Less(t, yMin, yMax)

	off := 10
	points := 0
	for range contours {
		end := u16(off) + 1
		require.Greater(t, end, points, "contour end points must increase")
		points = end
		off += 2
	}
	require.LessOrEqual(t, points, 64*1024/12, "decoded outline over the 64 KiB budget")
	require.Zero(t, u16(off), "no hinting instructions")
	off += 2

	// Flags without short or repeated coordinates, then two 16-bit deltas per
	// point on each axis, and nothing after them.
	for _, f := range b[off : off+points] {
		require.Zero(t, f&^1, "only the on-curve flag is used")
	}
	off += points
	require.Len(t, b, off+4*points)

	var x, y int16
	for i := range points {
		x += int16(u16(off + 2*i))            //nolint:gosec // two's complement delta
		y += int16(u16(off + 2*points + 2*i)) //nolint:gosec // two's complement delta
		require.True(t, x >= xMin && x <= xMax && y >= yMin && y <= yMax, "point %d (%d,%d) outside the bounds", i, x, y)
	}

	_, err := ansi.RegisterGlyph(Codepoint, b, ansi.GlyphRegistration{Format: ansi.GlyphFormatGlyf})
	require.NoError(t, err)
}
