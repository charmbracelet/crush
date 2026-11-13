package dialog

import (
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func typeFilter(d Dialog, text string) {
	for _, r := range text {
		d.HandleMsg(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func drawText(d Dialog, area image.Rectangle) string {
	scr := uv.NewScreenBuffer(area.Max.X, area.Max.Y)
	d.Draw(scr, area)
	return ansi.Strip(scr.Render())
}

func TestThemeKeepsFilterWhenItemsChange(t *testing.T) {
	t.Parallel()
	th := NewTheme(newPickerTestCommon())
	area := image.Rect(0, 0, 80, 40)
	require.Contains(t, drawText(th, area), "New Theme…")
	typeFilter(th, "panther")
	require.NotContains(t, drawText(th, area), "New Theme…", "the filter hides the new theme entry")
	th.setThemeItems()
	require.NotContains(t, drawText(th, area), "New Theme…", "refreshing the themes keeps the filter")
	require.NotNil(t, th.list.SelectedItem(), "refreshing the themes keeps a shown row selected")
}

func TestSessionsKeepFilterAcrossModes(t *testing.T) {
	t.Parallel()
	d := newSessionMouseDialog(t, []session.Session{
		{ID: "a", Title: "Alpha"}, {ID: "b", Title: "Bravo"}, {ID: "c", Title: "Charlie"},
	}, "a")
	area := image.Rect(0, 0, 80, 30)
	typeFilter(d, "Charlie")
	require.NotContains(t, drawText(d, area), "Alpha")
	d.HandleMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.NotContains(t, drawText(d, area), "Alpha", "delete mode keeps the filter")
	d.HandleMsg(tea.KeyPressMsg{Code: 'y', Text: "y"})
	titles := make([]string, 0, len(d.sessions))
	for _, s := range d.sessions {
		titles = append(titles, s.Title)
	}
	require.Equal(t, []string{"Alpha", "Bravo"}, titles, "deleting removes the session the filter shows")
}
