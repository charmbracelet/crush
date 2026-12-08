package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestCompactStatusStrip guards that the always-on strip only appears in
// compact chat with a session, and that it carries the model, context/cost,
// and cwd fields the hidden sidebar would otherwise show.
func TestCompactStatusStrip(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{dir: "/home/me/project"}
	u.session = &session.Session{
		ID:               "s1",
		PromptTokens:     12_000,
		CompletionTokens: 3_000,
		Cost:             0.42,
	}

	// Not compact: the sidebar is present, so the strip stays empty.
	u.isCompact = false
	require.Empty(t, u.compactStatusStrip())

	// Compact chat: the strip summarises the hidden sidebar.
	u.isCompact = true
	strip := ansi.Strip(u.compactStatusStrip())
	require.Contains(t, strip, "15.0K")
	require.Contains(t, strip, "$0.42")
	require.Contains(t, strip, "project")
}

// TestCompactStatusStripNoSession guards that an empty session renders no
// strip even in compact chat.
func TestCompactStatusStripNoSession(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = &testWorkspace{}
	u.isCompact = true
	require.Empty(t, u.compactStatusStrip())
}

// TestFormatCompactTokens guards the K/M shortening used by the strip.
func TestFormatCompactTokens(t *testing.T) {
	t.Parallel()

	require.Equal(t, "999", formatCompactTokens(999))
	require.Equal(t, "1.5K", formatCompactTokens(1_500))
	require.Equal(t, "2.0M", formatCompactTokens(2_000_000))
}
