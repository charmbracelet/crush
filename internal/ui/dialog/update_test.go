package dialog

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/update"
	"github.com/stretchr/testify/require"
)

var testBrew = update.Method{Name: "Homebrew", Steps: [][]string{{"brew", "upgrade", "crush"}}}

func newTestUpdateState(m update.Method) *UpdateState {
	return &UpdateState{
		Current: "1.2.2",
		Latest:  "1.2.3",
		Notes:   testReleaseNotes,
		URL:     "https://example.org",
		Method:  m,
	}
}

func press(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

// clickButton clicks the button the last draw put at index i.
func clickButton(t *testing.T, u *Update, i int) Action {
	t.Helper()
	layer := u.compositor.GetLayer("btn_" + string(rune('0'+i)))
	require.NotNil(t, layer, "button %d is not on screen", i)
	return u.HandleMsg(tea.MouseClickMsg{Button: tea.MouseLeft, X: layer.GetX(), Y: layer.GetY()})
}

func TestUpdatePromptChoices(t *testing.T) {
	t.Parallel()

	u := NewUpdate(newPickerTestCommon(), newTestUpdateState(testBrew))
	require.IsType(t, ActionClose{}, u.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}))
	require.IsType(t, ActionClose{}, u.HandleMsg(press('l')))
	require.Equal(t, ActionSkipUpdate{Version: "1.2.3"}, u.HandleMsg(press('s')))
	require.IsType(t, ActionStartUpdate{}, u.HandleMsg(press('u')))
	require.IsType(t, ActionStartUpdate{}, u.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}), "updating is the default")

	// Left wraps around to the last button.
	require.Nil(t, u.HandleMsg(tea.KeyPressMsg{Code: tea.KeyLeft}))
	require.Equal(t, ActionSkipUpdate{Version: "1.2.3"}, u.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))

	// The release notes open in place; the update can start from there,
	// and esc goes back to the prompt.
	require.Nil(t, u.HandleMsg(press('r')))
	require.True(t, u.notesShown())
	require.IsType(t, ActionStartUpdate{}, u.HandleMsg(press('u')))
	require.Nil(t, u.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}))
	require.False(t, u.notesShown())
}

func TestUpdatePromptButtonsClickable(t *testing.T) {
	t.Parallel()

	for _, sz := range [][2]int{{100, 24}, {40, 30}} {
		u := NewUpdate(newPickerTestCommon(), newTestUpdateState(testBrew))
		text := strings.Join(drawFits(t, u, sz[0], sz[1]), "\n")
		require.Contains(t, text, "Crush v1.2.3 is available!")
		require.Contains(t, text, "You have v1.2.2.")
		for _, c := range u.choices() {
			require.Contains(t, text, c.label())
		}
		require.Equal(t, ActionSkipUpdate{Version: "1.2.3"}, clickButton(t, u, 3), "at %dx%d", sz[0], sz[1])
	}
}

func TestUpdatePromptSaysHowItInstalls(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		method update.Method
		want   string
	}{
		{testBrew, "Crush installs it with Homebrew while you keep working."},
		{update.Method{Name: "GitHub", Executable: "/bin/crush"}, "Crush downloads it from GitHub while you keep working."},
		{update.Method{Name: "APT", Root: true, Steps: [][]string{{"apt-get", "update"}}}, "sudo may ask for your password."},
		{update.Method{Name: "yay", Interactive: true, Steps: [][]string{{"yay", "-S", "crush-bin"}}}, "Crush hands the terminal to yay to install it."},
	} {
		u := NewUpdate(newPickerTestCommon(), newTestUpdateState(tc.method))
		text := strings.ReplaceAll(strings.Join(drawFits(t, u, 120, 24), "\n"), "│", " ")
		require.Contains(t, strings.Join(strings.Fields(text), " "), tc.want, "the text wraps, so compare it as words")
	}
}

func TestUpdateThatCannotInstallItself(t *testing.T) {
	t.Parallel()

	u := NewUpdate(newPickerTestCommon(), newTestUpdateState(update.Method{Name: "Nix", Manual: "Update it with Nix."}))
	text := strings.Join(drawFits(t, u, 100, 24), "\n")
	require.Contains(t, text, "Update it with Nix.")
	require.NotContains(t, text, "  Update  ")
	require.Nil(t, u.HandleMsg(press('u')), "there is nothing to start")

	// The first button shows the notes, with the instructions under them.
	require.Nil(t, u.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
	require.True(t, u.notesShown())
	text = strings.Join(drawFits(t, u, 100, 24), "\n")
	require.Contains(t, text, "A shiny feature")
	require.Contains(t, text, "Update it with Nix.")
	require.NotContains(t, text, "u update")
}

func TestUpdateFollowsTheInstall(t *testing.T) {
	t.Parallel()

	st := newTestUpdateState(testBrew)
	u := NewUpdate(newPickerTestCommon(), st)

	st.Stage = UpdateRunning
	st.Progress = update.Progress{Status: "Downloading crush.tar.gz", Fraction: 0.5}
	text := strings.Join(drawFits(t, u, 100, 30), "\n")
	require.Contains(t, text, "A shiny feature", "the notes show while it installs")
	require.Contains(t, text, "Downloading crush.tar.gz")
	require.Contains(t, text, "50%")
	require.Contains(t, text, "esc hide")
	require.Nil(t, u.HandleMsg(press('u')), "it is already running")
	require.Nil(t, u.HandleMsg(press('r')), "there is nothing to restart into yet")

	st.Stage = UpdateInstalled
	text = strings.Join(drawFits(t, u, 100, 30), "\n")
	require.Contains(t, text, "Crush v1.2.3 is installed.")
	require.Contains(t, text, "r restart")
	require.IsType(t, ActionRestart{}, clickButton(t, u, 0))
	require.IsType(t, ActionRestart{}, u.HandleMsg(press('r')))
	require.IsType(t, ActionClose{}, u.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}))

	st.Stage = UpdateFailed
	st.Err = errors.New("brew upgrade crush: Error: no bottle")
	text = strings.Join(drawFits(t, u, 100, 30), "\n")
	require.Contains(t, text, "Could not update Crush: brew upgrade crush: Error: no bottle")
	require.Contains(t, text, "Or update it yourself with: brew upgrade crush")
	require.Contains(t, text, "u try again")
	require.IsType(t, ActionStartUpdate{}, clickButton(t, u, 0))
	require.IsType(t, ActionStartUpdate{}, u.HandleMsg(press('u')))
}

func TestUpdateOpensOnItsProgress(t *testing.T) {
	t.Parallel()

	// Opened from the commands while it installs, the dialog shows how far
	// it has come rather than offering it again.
	st := newTestUpdateState(testBrew)
	st.Stage = UpdateRunning
	u := NewUpdate(newPickerTestCommon(), st)
	text := strings.Join(drawFits(t, u, 100, 30), "\n")
	require.Contains(t, text, "Starting the update")
	require.False(t, u.HandlesHover(), "there is nothing to click while it runs")
}

func TestClampLines(t *testing.T) {
	t.Parallel()

	require.Equal(t, "a\nb", clampLines("a\nb", 3))
	require.Equal(t, "a\nb\nc…", clampLines("a\nb\ncd\ne", 3))
}

func TestCommandsOfferTheUpdate(t *testing.T) {
	t.Parallel()

	ids := func(c *Commands) []string {
		var out []string
		for _, item := range c.defaultCommands() {
			out = append(out, item.id)
		}
		return out
	}
	c, err := NewCommands(newPickerTestCommon(), "", false, false, false, false, nil, nil)
	require.NoError(t, err)
	require.NotContains(t, ids(c), "update", "nothing to offer without an update")

	for _, stage := range []UpdateStage{UpdateOffered, UpdateRunning, UpdateFailed} {
		c.SetUpdate(stage)
		require.Contains(t, ids(c), "update")
		require.NotContains(t, ids(c), "restart_update")
	}
	c.SetUpdate(UpdateInstalled)
	require.Contains(t, ids(c), "restart_update")
	require.NotContains(t, ids(c), "update")
}
