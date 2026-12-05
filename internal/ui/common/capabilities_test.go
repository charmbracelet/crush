package common

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func queryString(t *testing.T, env uv.Environ) string {
	t.Helper()
	raw, ok := QueryCmd(env)().(tea.RawMsg)
	require.True(t, ok)
	s, ok := raw.Msg.(string)
	require.True(t, ok)
	return s
}

func TestQueryCmdGlyphProbe(t *testing.T) {
	t.Parallel()

	t.Run("probe comes first, before DA1", func(t *testing.T) {
		t.Parallel()
		q := queryString(t, uv.Environ{"TERM=xterm-kitty"})
		require.True(t, strings.HasPrefix(q, ansi.RequestGlyphSupport+ansi.RequestPrimaryDeviceAttributes), "%q", q)
		require.Equal(t, 1, strings.Count(q, ansi.RequestGlyphSupport))
	})

	t.Run("probe goes through tmux passthrough", func(t *testing.T) {
		t.Parallel()
		q := queryString(t, uv.Environ{"TERM=tmux-256color", "TMUX=/tmp/tmux-1000/default,1,0"})
		probe := ansi.TmuxPassthrough(ansi.RequestGlyphSupport)
		require.True(t, strings.HasPrefix(q, probe+ansi.RequestPrimaryDeviceAttributes), "%q", q)
		require.NotContains(t, strings.TrimPrefix(q, probe), "25a1", "the probe must not reach tmux unwrapped")
	})

	t.Run("no probe for terminals that are not queried", func(t *testing.T) {
		t.Parallel()
		q := queryString(t, uv.Environ{"TERM=xterm-256color", "TERM_PROGRAM=Apple_Terminal"})
		require.NotContains(t, q, "25a1")
		require.True(t, strings.HasPrefix(q, ansi.RequestPrimaryDeviceAttributes))
	})
}

func TestCapabilitiesGlyphs(t *testing.T) {
	t.Parallel()
	parse := func(apc string) tea.GlyphMsg {
		r, ok := ansi.ParseGlyphResponse(apc)
		require.True(t, ok)
		return tea.GlyphMsg{GlyphResponse: r}
	}

	t.Run("support reply records the formats", func(t *testing.T) {
		t.Parallel()
		var c Capabilities
		c.Update(parse("\x1b_25a1;s;fmt=vg,glyf,colrv0,colrv1\x1b\\"))
		require.True(t, c.Glyphs)
		require.Equal(t, []string{"vg", "glyf", "colrv0", "colrv1"}, c.GlyphFormats)
	})

	t.Run("ghostty lists only glyf", func(t *testing.T) {
		t.Parallel()
		var c Capabilities
		c.Update(parse("\x1b_25a1;s;fmt=glyf\x1b\\"))
		require.True(t, c.Glyphs)
		require.Equal(t, []string{"glyf"}, c.GlyphFormats)
	})

	t.Run("DA1 without a support reply means unsupported", func(t *testing.T) {
		t.Parallel()
		var c Capabilities
		c.Update(uv.PrimaryDeviceAttributesEvent{62, 22})
		require.False(t, c.Glyphs)
		require.Empty(t, c.GlyphFormats)
	})

	t.Run("other replies are not support", func(t *testing.T) {
		t.Parallel()
		var c Capabilities
		c.Update(parse("\x1b_25a1;q;cp=100000;status=glossary\x1b\\"))
		c.Update(uv.UnknownApcEvent("\x1b_Gi=31;OK\x1b\\"))
		require.False(t, c.Glyphs)
	})
}
