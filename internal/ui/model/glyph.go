package model

import (
	"log/slog"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/hexy"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// handleGlyph handles the terminal's Glyph Protocol replies. Once the
// terminal answers the probe, it registers hexy, then shows it as the
// Hypercredit icon when a query confirms the terminal draws it. m.caps must
// already be updated with msg.
func (m *UI) handleGlyph(msg tea.GlyphMsg) tea.Cmd {
	switch msg.Verb {
	case 's':
		if m.hexyRegistered {
			return nil
		}
		reg, ok := hexy.Register(m.caps.GlyphFormats)
		if !ok {
			return nil
		}
		m.hexyRegistered = true
		// A successful registration is silent, so ask whether it took.
		query, _ := ansi.QueryGlyph(hexy.Codepoint)
		return tea.Raw(common.TmuxPassthrough(m.caps.Env, reg+query))
	case 'r':
		if msg.Codepoint == hexy.Codepoint && !msg.Success() {
			slog.Warn("Terminal rejected the Hypercredit glyph", "reason", msg.Reason)
		}
	case 'q':
		if msg.Codepoint == hexy.Codepoint && m.hexyRegistered {
			styles.SetHypercreditGlyph(slices.Contains(msg.Coverage(), "glossary") && !m.isGhostty())
		}
	}
	return nil
}

// isGhostty reports whether the terminal is Ghostty, which accepts
// registrations and reports them in queries but doesn't draw them yet. It
// goes by the terminal's version reply, not the environment, which a
// terminal started from a Ghostty shell inherits. The reply arrives before
// the query's, since it was requested with the probe.
//
// ponytail: drop this once Ghostty ships the glyph protocol renderer
// (ghostty-org/ghostty#12938), or gate it on that version.
func (m *UI) isGhostty() bool {
	return strings.Contains(strings.ToLower(m.caps.TerminalVersion), "ghostty")
}

// ClearGlyphs returns the sequence that clears the glyphs registered with the
// terminal, asking for no reply, or an empty string when none were. Write it
// once the program has exited.
func (m *UI) ClearGlyphs() string {
	if !m.hexyRegistered {
		return ""
	}
	seq, _ := ansi.ClearAllGlyphs(ansi.GlyphReplyNone)
	return common.TmuxPassthrough(m.caps.Env, seq)
}
