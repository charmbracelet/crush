package common

import (
	"testing"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func TestPaintBackgroundFillsNestedResetHoles(t *testing.T) {
	t.Parallel()

	bg := lipgloss.Color("#263326")
	inner := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000")).Render("hi")
	content := lipgloss.NewStyle().Width(10).Render(inner)

	out := PaintBackground(content, bg)
	buf := uv.NewScreenBuffer(10, 1)
	uv.NewStyledString(out).Draw(&buf, buf.Bounds())

	for x := range 10 {
		cell := buf.CellAt(x, 0)
		require.NotNil(t, cell, "cell %d", x)
		require.NotNil(t, cell.Style.Bg, "cell %d lost the surface background", x)
	}
}

func TestPaintBackgroundKeepsExplicitBackgrounds(t *testing.T) {
	t.Parallel()

	surface := lipgloss.Color("#263326")
	chip := lipgloss.Color("#00ff00")
	content := lipgloss.NewStyle().Render(lipgloss.NewStyle().Background(chip).Render("X") + "  ")

	out := PaintBackground(content, surface)
	buf := uv.NewScreenBuffer(3, 1)
	uv.NewStyledString(out).Draw(&buf, buf.Bounds())

	require.NotNil(t, buf.CellAt(0, 0).Style.Bg)
	require.Equal(t, chip, buf.CellAt(0, 0).Style.Bg, "an explicit chip background must survive")
	require.Equal(t, surface, buf.CellAt(1, 0).Style.Bg)
}

func TestPaintBackgroundNoops(t *testing.T) {
	t.Parallel()

	require.Equal(t, "", PaintBackground("", lipgloss.Color("#263326")))
	require.Equal(t, "hi", PaintBackground("hi", nil))
}
