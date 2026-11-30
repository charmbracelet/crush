package dialog

import (
	"image"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestFillInCursorClearsGutterAndPrompt(t *testing.T) {
	t.Parallel()

	d := newTestSingleChoice(t)
	d.cursorIdx = len(d.Request.Choices)
	d.fillIn.Focus()
	d.fillIn.SetValue("abcdef")
	d.fillIn.CursorEnd()

	scr := uv.NewScreenBuffer(60, 20)
	cur := d.Draw(scr, image.Rect(0, 0, 60, 20))
	require.NotNil(t, cur)

	for _, ln := range strings.Split(scr.Render(), "\n") {
		plain := ansi.Strip(ln)
		if idx := strings.Index(plain, "abcdef"); idx >= 0 {
			textCol := ansi.StringWidth(plain[:idx])
			require.Equal(t, textCol+6, cur.X, "cursor must land after the typed text")
			return
		}
	}
	t.Fatal("fill-in text was not drawn")
}
