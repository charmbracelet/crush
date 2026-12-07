package chat

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestUserMessageRendersRaisedBlock(t *testing.T) {
	t.Parallel()

	const width = 40
	item := newTestUserItem(t, "hello")
	out := item.RawRender(width)
	plain := ansi.Strip(out)

	require.Contains(t, plain, "hello")

	wantWidth := cappedMessageWidth(width)
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		require.Equal(t, wantWidth, ansi.StringWidth(line),
			"the raised block must fill the capped message width")
	}
	require.True(t, strings.HasPrefix(ansi.Strip(lines[0]), "┃"),
		"user message must start with the heavy left rule")
}

func TestUserMessageFillsSurfaceBackground(t *testing.T) {
	t.Parallel()

	const width = 40
	item := newTestUserItem(t, "hello")
	out := item.RawRender(width)
	wantWidth := cappedMessageWidth(width)
	lines := strings.Split(out, "\n")

	buf := uv.NewScreenBuffer(wantWidth, len(lines))
	uv.NewStyledString(out).Draw(&buf, buf.Bounds())

	for y := range lines {
		for x := range wantWidth {
			cell := buf.CellAt(x, y)
			require.NotNil(t, cell, "cell %d,%d", x, y)
			require.NotNil(t, cell.Style.Bg, "cell %d,%d punched through the block surface", x, y)
		}
	}
}

func TestUserMessageBlockTracksFocusAndPending(t *testing.T) {
	t.Parallel()

	item := newTestUserItem(t, "hello")
	const width = 40

	blurred := item.RawRender(width)
	item.SetFocused(true)
	focused := item.RawRender(width)
	require.NotEqual(t, blurred, focused, "focus must recolor the left rule")

	item.SetPending(true)
	pending := item.RawRender(width)
	require.NotEqual(t, focused, pending, "pending must dim the left rule")
}

func TestUserMessageBlockBrightensOnHover(t *testing.T) {
	t.Parallel()

	item := newTestUserItem(t, "hello")
	const width = 40

	blurred := item.RawRender(width)
	item.SetHovered(true)
	hovered := item.RawRender(width)
	require.NotEqual(t, blurred, hovered, "hover must brighten the left rule")
	require.Equal(t, ansi.Strip(blurred), ansi.Strip(hovered),
		"hover must not change layout")

	item.SetHovered(false)
	require.Equal(t, blurred, item.RawRender(width),
		"leaving hover must restore the blurred rule")
}

func TestBlockInnerWidthAndEmptyRender(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	b := Block{Chrome: sty.Messages.Block}
	require.Equal(t, 40-b.Chrome.GetHorizontalFrameSize(), b.InnerWidth(40))
	require.Equal(t, 0, b.InnerWidth(1))
	require.Empty(t, b.Render(0))
}
