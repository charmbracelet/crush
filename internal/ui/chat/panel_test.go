package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestPanelRendersChromeAndRows(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	p := panel{
		header:    panelHeader{kind: panelHeaderTitle, title: "# Wrote file"},
		body:      "hello",
		errorText: "boom",
	}

	const width = 30
	out := p.Render(&sty, width)
	plain := ansi.Strip(out)

	require.Contains(t, plain, "Wrote file")
	require.Contains(t, plain, "hello")
	require.Contains(t, plain, "boom")
	require.NotContains(t, plain, "# Wrote file", "the markdown-style prefix must be stripped")

	lines := strings.Split(out, "\n")
	require.Greater(t, len(lines), 3)
	for _, line := range lines {
		require.Equal(t, width, ansi.StringWidth(line), "every panel line must fill the total width")
	}
	require.True(t, strings.HasPrefix(ansi.Strip(lines[0]), "┃"), "panel must start with the heavy left rule")
}

func TestPanelFillsSurfaceBackground(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	p := panel{
		header:    panelHeader{kind: panelHeaderTitle, title: "Running"},
		spinner:   "⠋",
		body:      "hello",
		errorText: "boom",
	}

	const width = 30
	out := p.Render(&sty, width)
	lines := strings.Split(out, "\n")

	buf := uv.NewScreenBuffer(width, len(lines))
	uv.NewStyledString(out).Draw(&buf, buf.Bounds())

	for y := range lines {
		for x := range width {
			cell := buf.CellAt(x, y)
			require.NotNil(t, cell, "cell %d,%d", x, y)
			require.NotNil(t, cell.Style.Bg, "cell %d,%d punched through the panel surface", x, y)
		}
	}
}

func TestPanelPathTruncatesPreservingTail(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	p := panel{
		header: panelHeader{
			kind:  panelHeaderPath,
			label: "Edit",
			path:  "internal/ui/chat/a/very/long/path/to/file.go",
		},
		body: "diff",
	}

	out := ansi.Strip(p.Render(&sty, 28))
	require.Contains(t, out, "Edit")
	require.Contains(t, out, "…")
	require.Contains(t, out, "file.go", "the file name tail must survive truncation")
	for _, line := range strings.Split(out, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 28)
	}
}

func TestPanelSpinnerAndPermission(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	p := panel{
		header:     panelHeader{kind: panelHeaderTitle, title: "Running"},
		spinner:    "⠋",
		permission: true,
		body:       "waiting",
	}

	out := ansi.Strip(p.Render(&sty, 24))
	require.Contains(t, out, "⠋")
	require.Contains(t, out, "Running")
	require.Contains(t, out, "waiting")
}

func TestPanelEmptyRendersNothing(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	require.Empty(t, panel{}.Render(&sty, 20))
	p := panel{header: panelHeader{kind: panelHeaderTitle, title: "Only"}}
	require.Empty(t, p.Render(&sty, 0))
}

func TestPanelHoverOnlyRecolorsClickableBlocks(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	p := panel{
		header: panelHeader{kind: panelHeaderTitle, title: "Running"},
		body:   "hello",
	}

	plain := p.Render(&sty, 30)
	p.hovered = true
	require.Equal(t, plain, p.Render(&sty, 30),
		"a block without an action must not react to hover")

	p.clickable = true
	hovered := p.Render(&sty, 30)
	require.NotEqual(t, plain, hovered, "hover must brighten a clickable block's rule")
	require.Equal(t, ansi.Strip(plain), ansi.Strip(hovered),
		"hover must not change layout")
}

func TestPanelPermissionOutranksHover(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	p := panel{
		header: panelHeader{kind: panelHeaderTitle, title: "Waiting"},
		body:   "permission",
	}
	warning := p.Render(&sty, 30)

	p.permission = true
	permission := p.Render(&sty, 30)
	require.NotEqual(t, warning, permission, "permission must recolor the chrome")

	p.clickable = true
	p.hovered = true
	require.Equal(t, permission, p.Render(&sty, 30),
		"a waiting block keeps the warning chrome under hover")
}

func TestPanelPathNeverOverflowsAtTinyWidths(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	p := panel{
		header: panelHeader{
			kind:  panelHeaderPath,
			label: "Edit",
			path:  "internal/ui/chat/a/very/long/path/to/file.go",
		},
		body: "diff",
	}

	for _, width := range []int{6, 8, 12, 20, 28} {
		out := p.Render(&sty, width)
		for _, line := range strings.Split(out, "\n") {
			require.LessOrEqual(t, ansi.StringWidth(line), width,
				"panel line must not overflow width %d", width)
		}
	}
}

func TestTruncatePanelPath(t *testing.T) {
	t.Parallel()

	require.Equal(t, "a/b.go", truncatePanelPath("a/b.go", 10))
	require.Equal(t, "…", truncatePanelPath("a/b.go", 1))
	require.Equal(t, "…b.go", truncatePanelPath("a/b.go", 5))
	require.Equal(t, "", truncatePanelPath("a/b.go", 0))
}
