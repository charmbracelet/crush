package dialog

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

const testReleaseNotes = "## New\r\n\r\n- A shiny feature\r\n- Another one\r\n"

func TestReleaseNotesPromptChoices(t *testing.T) {
	t.Parallel()

	r := NewReleaseNotes(newPickerTestCommon(), "v1.2.3", testReleaseNotes, "", false)
	require.IsType(t, ActionClose{}, r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}))
	require.IsType(t, ActionClose{}, r.HandleMsg(tea.KeyPressMsg{Code: 'd', Text: "d"}))
	require.IsType(t, ActionHideReleaseNotes{}, r.HandleMsg(tea.KeyPressMsg{Code: 'n', Text: "n"}))

	// Enter picks the selected button; left wraps around to the last one.
	require.Nil(t, r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyLeft}))
	require.IsType(t, ActionHideReleaseNotes{}, r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))

	// The first button shows the notes in place.
	require.Nil(t, r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyRight}))
	require.Nil(t, r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
	require.True(t, r.showNotes)
}

func TestReleaseNotesPromptButtonsClickable(t *testing.T) {
	t.Parallel()

	for _, sz := range [][2]int{{80, 24}, {36, 24}} {
		r := NewReleaseNotes(newPickerTestCommon(), "1.2.3", testReleaseNotes, "", false)
		text := strings.Join(drawFits(t, r, sz[0], sz[1]), "\n")
		require.Contains(t, text, "v1.2.3")
		for _, label := range releaseNotesButtons {
			require.Contains(t, text, label)
		}

		// Clicking "Never show again" hides the notes for good.
		layer := r.compositor.GetLayer("btn_2")
		require.NotNil(t, layer, "at %dx%d", sz[0], sz[1])
		click := tea.MouseClickMsg{Button: tea.MouseLeft, X: layer.GetX(), Y: layer.GetY()}
		require.IsType(t, ActionHideReleaseNotes{}, r.HandleMsg(click))
	}
}

func TestReleaseNotesShowsMarkdownAndScrolls(t *testing.T) {
	t.Parallel()

	notes := testReleaseNotes + strings.Repeat("\n- filler line", 60)
	r := NewReleaseNotes(newPickerTestCommon(), "1.2.3", notes, "https://example.org", true)
	text := strings.Join(drawFits(t, r, 80, 20), "\n")
	require.Contains(t, text, "Crush v1.2.3")
	require.Contains(t, text, "A shiny feature")
	require.Contains(t, text, "• A shiny feature", "the notes should be rendered as Markdown")
	require.Contains(t, text, "│ ## New", "the notes should be inset from the border")
	require.Contains(t, text, "open on GitHub")

	r.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	require.Equal(t, 1, r.notes.viewport.YOffset())
}

func TestReleaseNotesEmpty(t *testing.T) {
	t.Parallel()

	r := NewReleaseNotes(newPickerTestCommon(), "1.2.3", "  ", "", true)
	scr := uv.NewScreenBuffer(80, 20)
	r.Draw(scr, image.Rect(0, 0, 80, 20))
	require.Contains(t, scr.String(), "This release has no notes.")
	require.NotContains(t, scr.String(), "open on GitHub")
}
