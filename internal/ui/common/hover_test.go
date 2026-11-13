package common

import (
	"image"
	"testing"

	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestPaintHoverKeepsWideCharacters(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	scr := uv.NewScreenBuffer(6, 1)
	uv.NewStyledString("a日本b").Draw(scr, scr.Bounds())

	PaintHover(scr, &sty, image.Rect(0, 0, 6, 1))

	require.Equal(t, "a日本b", ansi.Strip(scr.Render()), "hover keeps the text")
	for x := range 6 {
		if cell := scr.CellAt(x, 0); cell.Width > 0 {
			require.NotZero(t, cell.Style.Attrs&uv.AttrBold, "cell %d is bold", x)
		}
	}
}
