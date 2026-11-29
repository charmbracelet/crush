package model

import (
	"image"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// As the landing page shrinks it drops its padding first, then the
// status columns and the model info, and keeps the working directory
// longest.
func TestLandingViewShrinksInOrder(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.state = uiLanding
	u.com.Workspace = &testWorkspace{cfg: &config.Config{
		Options:   &config.Options{},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}}
	render := func(h int) []string {
		u.layout.main = image.Rect(0, 0, 80, h)
		// Only the rows that fit the area are drawn.
		lines := strings.Split(ansi.Strip(u.landingView()), "\n")
		return lines[:min(len(lines), h)]
	}

	full := strings.Join(render(20), "\n")
	require.Contains(t, full, "LSPs")
	require.Contains(t, full, "crush-test")

	fullHeight := landingFullHeight(lipgloss.Height(u.modelInfo(80)))
	for h := 1; h < 20; h++ {
		lines := render(h)
		out := strings.Join(lines, "\n")
		require.Containsf(t, out, "crush-test", "h=%d: working directory dropped:\n%s", h, out)
		if h < fullHeight && strings.Contains(out, "LSPs") {
			require.NotEqualf(t, "", strings.TrimSpace(lines[0]), "h=%d: padding kept over the status columns:\n%s", h, out)
		}
	}
	require.NotContains(t, strings.Join(render(4), "\n"), "LSPs", "status columns go before the model info")
}
