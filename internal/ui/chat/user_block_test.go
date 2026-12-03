package chat

import (
	"strings"
	"testing"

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
