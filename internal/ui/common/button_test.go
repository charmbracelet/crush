package common

import (
	"image/color"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// TestButtonStatesStayDistinct guards the desktop button model: hover shows
// what a click would hit without hiding the keyboard choice, and an idle
// button still looks like a button.
func TestButtonStatesStayDistinct(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	background := func(opts ButtonOpts) color.Color {
		opts.Text, opts.UnderlineIndex = "Approve", -1
		rendered := Button(&sty, opts)
		scr := uv.NewScreenBuffer(lipgloss.Width(rendered), 1)
		uv.NewStyledString(rendered).Draw(scr, scr.Bounds())
		return color.RGBAModel.Convert(scr.CellAt(2, 0).Style.Bg)
	}
	want := func(style lipgloss.Style) color.Color {
		return color.RGBAModel.Convert(style.GetBackground())
	}
	require.Equal(t, want(sty.Button.Blurred), background(ButtonOpts{}), "an idle button keeps its chip")
	require.Equal(t, want(sty.Button.Hovered), background(ButtonOpts{Hovered: true}))
	require.Equal(t, want(sty.Button.Focused), background(ButtonOpts{Selected: true}))
	require.Equal(t, want(sty.Button.Focused), background(ButtonOpts{Selected: true, Hovered: true}), "hover must not hide the keyboard choice")
	require.Equal(t, want(sty.Button.Negative), background(ButtonOpts{Selected: true, Dangerous: true}))
	require.Equal(t, want(sty.Button.Hovered), background(ButtonOpts{Hovered: true, Dangerous: true}), "danger marks only the keyboard choice")
}

func TestButtonHitCompositorLayouts(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	buttons := []ButtonOpts{
		{Text: "Implement", Padding: 1, UnderlineIndex: -1},
		{Text: "Request changes", Padding: 1, UnderlineIndex: -1},
	}

	t.Run("horizontal", func(t *testing.T) {
		t.Parallel()

		const x, y = 4, 7
		compositor := ButtonHitCompositor(&sty, buttons, " ", x, y)
		firstWidth := lipgloss.Width(Button(&sty, buttons[0]))

		require.Equal(t, 0, HitButtonIndex(compositor, x, y))
		require.Equal(t, 1, HitButtonIndex(compositor, x+firstWidth+1, y))
	})

	t.Run("vertical", func(t *testing.T) {
		t.Parallel()

		const x, y = 4, 7
		compositor := ButtonHitCompositor(&sty, buttons, "\n", x, y)

		require.Equal(t, 2, lipgloss.Height(ButtonGroup(&sty, buttons, "\n")))
		require.Equal(t, 0, HitButtonIndex(compositor, x, y))
		require.Equal(t, 1, HitButtonIndex(compositor, x, y+1))
	})
}
