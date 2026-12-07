package chat

import (
	"image/color"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// A queued prompt reads like the message it becomes, on a card as wide as
// message text gets, with a blank row above and below the prompt. Text
// keeps its colors, and inline code keeps its own background.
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
		require.Equal(t, "│", text[0])
		require.Regexp(t, `^│ Then open a \S*PR\S* 日本$`, text[1])
		require.Equal(t, "│", text[2])

		card := min(width, maxTextWidth+MessageLeftPaddingTotal)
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
