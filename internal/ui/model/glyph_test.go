package model

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/ui/styles"
)

// glyphReply feeds a raw Glyph Protocol reply to m the way Update does.
func glyphReply(t *testing.T, m *UI, apc string) string {
	t.Helper()
	r, ok := ansi.ParseGlyphResponse(apc)
	require.True(t, ok)
	msg := tea.GlyphMsg{GlyphResponse: r}
	m.caps.Update(msg)
	cmd := m.handleGlyph(msg)
	if cmd == nil {
		return ""
	}
	raw, ok := cmd().(tea.RawMsg)
	require.True(t, ok)
	s, ok := raw.Msg.(string)
	require.True(t, ok)
	return s
}

// The tests share the global Hypercredit icon, so they don't run in
// parallel.
func resetHypercreditGlyph(t *testing.T) {
	t.Helper()
	styles.SetHypercreditGlyph(false)
	t.Cleanup(func() { styles.SetHypercreditGlyph(false) })
}

func TestHandleGlyphRegistersHexy(t *testing.T) {
	cases := map[string]struct {
		support string
		format  string
	}{
		"vg when offered":       {support: "\x1b_25a1;s;fmt=vg,glyf,colrv0,colrv1\x1b\\", format: "fmt=vg"},
		"glyf for ghostty":      {support: "\x1b_25a1;s;fmt=glyf\x1b\\", format: "fmt=glyf"},
		"vg first in any order": {support: "\x1b_25a1;s;fmt=glyf,vg\x1b\\", format: "fmt=vg"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			resetHypercreditGlyph(t)
			m := &UI{}
			require.Equal(t, "◆ ", styles.HypercreditIcon(), "◆ until detection finishes")

			out := glyphReply(t, m, c.support)
			require.True(t, strings.HasPrefix(out, "\x1b_25a1;r;cp=100000;"+c.format+";reply=2;width=1;"), "%q", out)
			require.True(t, strings.HasSuffix(out, "\x1b_25a1;q;cp=100000\x1b\\"), "registration is followed by a query: %q", out)
			require.Equal(t, "◆ ", styles.HypercreditIcon(), "◆ until the registration is confirmed")

			require.Empty(t, glyphReply(t, m, c.support), "hexy is registered once")

			glyphReply(t, m, "\x1b_25a1;q;cp=100000;status=glossary\x1b\\")
			require.Equal(t, "\U00100000\u00a0", styles.HypercreditIcon())

			require.Equal(t, "\x1b_25a1;c;reply=0\x1b\\", m.ClearGlyphs())
		})
	}
}

func TestHandleGlyphFallsBack(t *testing.T) {
	t.Run("unsupported terminal", func(t *testing.T) {
		resetHypercreditGlyph(t)
		m := &UI{}
		m.caps.Update(uv.PrimaryDeviceAttributesEvent{62, 22})
		require.Equal(t, "◆ ", styles.HypercreditIcon())
		require.Empty(t, m.ClearGlyphs(), "nothing is sent to a terminal that didn't answer the probe")
	})

	t.Run("no usable format", func(t *testing.T) {
		resetHypercreditGlyph(t)
		m := &UI{}
		require.Empty(t, glyphReply(t, m, "\x1b_25a1;s;fmt=colrv0,colrv1\x1b\\"))
		require.Empty(t, glyphReply(t, m, "\x1b_25a1;s;fmt=\x1b\\"))
		glyphReply(t, m, "\x1b_25a1;q;cp=100000;status=glossary\x1b\\")
		require.Equal(t, "◆ ", styles.HypercreditIcon())
		require.Empty(t, m.ClearGlyphs())
	})

	t.Run("failed registration", func(t *testing.T) {
		resetHypercreditGlyph(t)
		m := &UI{}
		glyphReply(t, m, "\x1b_25a1;s;fmt=glyf\x1b\\")
		glyphReply(t, m, "\x1b_25a1;r;cp=100000;status=1;reason=malformed_payload\x1b\\")
		glyphReply(t, m, "\x1b_25a1;q;cp=100000;status=\x1b\\")
		require.Equal(t, "◆ ", styles.HypercreditIcon())
	})

	t.Run("ghostty confirms but doesn't draw", func(t *testing.T) {
		resetHypercreditGlyph(t)
		m := &UI{}
		m.caps.TerminalVersion = "ghostty 1.4.0"
		glyphReply(t, m, "\x1b_25a1;s;fmt=glyf\x1b\\")
		glyphReply(t, m, "\x1b_25a1;q;cp=100000;status=glossary\x1b\\")
		require.Equal(t, "◆ ", styles.HypercreditIcon())
	})

	t.Run("kitty started from a ghostty shell", func(t *testing.T) {
		resetHypercreditGlyph(t)
		m := &UI{}
		m.caps.Env = []string{"TERM=xterm-kitty", "TERM_PROGRAM=ghostty"}
		m.caps.TerminalVersion = "kitty(0.51.1)"
		glyphReply(t, m, "\x1b_25a1;s;fmt=vg\x1b\\")
		glyphReply(t, m, "\x1b_25a1;q;cp=100000;status=glossary\x1b\\")
		require.Equal(t, "\U00100000\u00a0", styles.HypercreditIcon())
	})

	t.Run("query for another codepoint", func(t *testing.T) {
		resetHypercreditGlyph(t)
		m := &UI{}
		glyphReply(t, m, "\x1b_25a1;s;fmt=vg\x1b\\")
		glyphReply(t, m, "\x1b_25a1;q;cp=100001;status=glossary\x1b\\")
		require.Equal(t, "◆ ", styles.HypercreditIcon())
	})
}

func TestHandleGlyphTmux(t *testing.T) {
	resetHypercreditGlyph(t)
	m := &UI{}
	m.caps.Env = uv.Environ{"TMUX=/tmp/tmux-1000/default,1,0"}
	out := glyphReply(t, m, "\x1b_25a1;s;fmt=vg\x1b\\")
	require.True(t, strings.HasPrefix(out, "\x1bPtmux;\x1b\x1b_25a1;r;"), "%q", out)
	require.Equal(t, ansi.TmuxPassthrough("\x1b_25a1;c;reply=0\x1b\\"), m.ClearGlyphs())
}
