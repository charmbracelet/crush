package chat

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// A queued prompt reads like the message it becomes, on a card as wide as
// message text gets, with a row above and below the prompt; the cancel
// button ends the top one. Text keeps its colors, and inline code keeps its
// own background.
func TestQueuedUserItemRendersOnACard(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	queued := sty.Messages.UserQueuedBg
	for _, width := range []int{40, maxTextWidth + MessageLeftPaddingTotal + 30} {
		out := NewQueuedUserItem(&sty, QueuedUserID(1), "Then open a `PR` 日本").Render(width)

		lines := strings.Split(out, "\n")
		require.Len(t, lines, 3)
		text := make([]string, len(lines))
		for i, line := range lines {
			text[i] = strings.TrimRight(ansi.Strip(line), " ")
		}
		card := min(width, maxTextWidth+MessageLeftPaddingTotal)
		require.Equal(t, "│"+strings.Repeat(" ", card-3)+styles.RemoveIcon, text[0])
		require.Regexp(t, `^│ Then open a \S*PR\S* 日本$`, text[1])
		require.Equal(t, "│", text[2])

		buf := uv.NewScreenBuffer(width, len(lines))
		uv.NewStyledString(out).Draw(buf, buf.Bounds())
		for y := range lines {
			for x := range card {
				// A wide character's second column is a placeholder its own
				// cell paints.
				if cell := buf.Line(y).At(x); cell.Width > 0 {
					require.NotNil(t, cell.Style.Bg, "row %d col %d is off the card", y, x)
				}
			}
			if card < width {
				require.Nil(t, buf.Line(y).At(card).Style.Bg, "the card stops at the text's width")
			}
		}
		require.Equal(t, rgb8(queued), rgb8(buf.Line(1).At(2).Style.Bg))
		code := ansi.StringWidth(text[1][:strings.Index(text[1], "PR")])
		require.NotEqual(t, rgb8(queued), rgb8(buf.Line(1).At(code).Style.Bg), "inline code keeps its own background")
	}
}

// rgb8 returns c with the 8 bits per channel a terminal gets.
func rgb8(c color.Color) color.RGBA {
	return color.RGBAModel.Convert(c).(color.RGBA)
}

// The cancel button takes clicks across its padding, on the top row only,
// lights up under the pointer, and stands out on the selected card, whose
// bar thickens like any selected message's.
func TestQueuedUserItemCancelButton(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	item := NewQueuedUserItem(&sty, QueuedUserID(1), "next")
	const width = 60
	item.Render(width)
	for x := range width {
		require.Equal(t, x >= width-3, item.CancelAt(x, 0), "col %d", x)
		require.False(t, item.CancelAt(x, 1), "the prompt row takes no clicks, col %d", x)
	}

	cell := func(x, y int) *uv.Cell {
		buf := uv.NewScreenBuffer(width, 3)
		uv.NewStyledString(item.Render(width)).Draw(buf, buf.Bounds())
		return buf.Line(y).At(x)
	}
	rest := cell(width-2, 0).Style
	require.Equal(t, rgb8(sty.Messages.UserQueuedBg), rgb8(rest.Bg), "at rest the button sits on the card")
	require.Equal(t, rgb8(sty.Messages.QueuedCancel.GetForeground()), rgb8(rest.Fg))

	before := item.Version()
	require.True(t, item.SetCancelHovered(true))
	require.False(t, item.SetCancelHovered(true), "no change, no redraw")
	require.Greater(t, item.Version(), before, "hovering redraws the item")
	for x := width - 3; x < width; x++ {
		require.Equal(t, rgb8(sty.Messages.QueuedCancelHovered.GetBackground()), rgb8(cell(x, 0).Style.Bg), "col %d", x)
	}

	item.SetCancelHovered(false)
	item.SetFocused(true)
	require.Equal(t, rgb8(sty.Messages.QueuedCancelFocused.GetForeground()), rgb8(cell(width-2, 0).Style.Fg))
	require.Equal(t, "▌", cell(0, 1).Content, "the selected card's bar thickens")

	handled, cmd := item.HandleKeyEvent(tea.KeyPressMsg{Code: 'c', Text: "c"})
	require.True(t, handled, "c copies the prompt, as on any message")
	require.NotNil(t, cmd)
}
