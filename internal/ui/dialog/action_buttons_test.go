package dialog

import (
	"context"
	"errors"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// actionPoint draws d into a width×height screen and finds the label as
// drawn, searching up from the bottom, where the buttons sit.
func actionPoint(t *testing.T, d Dialog, label string, width, height int) image.Point {
	t.Helper()
	scr := uv.NewScreenBuffer(width, height)
	d.Draw(scr, scr.Bounds())
	lines := strings.Split(ansi.Strip(scr.Render()), "\n")
	for y, line := range slices.Backward(lines) {
		if before, _, ok := strings.Cut(line, label); ok {
			return image.Pt(ansi.StringWidth(before), y)
		}
	}
	t.Fatalf("button %q not visible:\n%s", label, scr.Render())
	return image.Point{}
}

// clickAction presses the left button on label, drawn in a width×height
// screen, lets go there, and returns what letting go does.
func clickAction(t *testing.T, d Dialog, label string, width, height int) Action {
	t.Helper()
	p := actionPoint(t, d, label, width, height)
	return clickRelease(d, p.X, p.Y)
}

func TestCredentialActionButtons(t *testing.T) {
	t.Parallel()
	t.Run("theme validation and create", func(t *testing.T) {
		t.Parallel()
		d := NewThemeNew(newPickerTestCommon(), "base")
		require.Nil(t, clickAction(t, d, "Create", 100, 40), "an empty name cannot create")
		d.input.SetValue("synthetic-theme")
		require.Equal(t, ActionCreateTheme{Name: "synthetic-theme", Base: "base"}, clickAction(t, d, "Create", 100, 40))
		require.IsType(t, ActionClose{}, clickAction(t, d, "Cancel", 100, 40))
	})
	t.Run("pinentry keeps its request", func(t *testing.T) {
		t.Parallel()
		d := NewPinentry(newPickerTestCommon(), pinentry.PromptRequest{ID: "synthetic-pin", Prompt: "Test prompt"})
		d.input.SetValue("synthetic-input")
		require.Equal(t, ActionPinentrySubmit{RequestID: "synthetic-pin", Secret: "synthetic-input"}, clickAction(t, d, "Submit", 100, 40))
		require.Equal(t, ActionPinentryCancel{RequestID: "synthetic-pin"}, clickAction(t, d, "Cancel", 100, 40))
		d.input.SetValue("")
		require.NotContains(t, ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, 40)).Render()), "Submit", "an empty secret has nothing to submit")
	})
	t.Run("enter stays with the input", func(t *testing.T) {
		t.Parallel()
		for _, accept := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: 'y', Mod: tea.ModCtrl}} {
			d := NewPinentry(newPickerTestCommon(), pinentry.PromptRequest{ID: "synthetic-pin", Prompt: "Test prompt"})
			d.input.SetValue("synthetic-input")
			cancel := actionPoint(t, d, "Cancel", 100, 40)
			require.True(t, d.Hover(cancel.X, cancel.Y))
			require.Equal(t, ActionPinentrySubmit{RequestID: "synthetic-pin", Secret: "synthetic-input"}, d.HandleMsg(accept), "the pointer over Cancel does not take Enter")
		}
	})
	t.Run("ssh confirmation and secret", func(t *testing.T) {
		t.Parallel()
		for _, confirm := range []bool{false, true} {
			req := sshaskpass.PromptRequest{ID: "synthetic-ssh", Prompt: "Test prompt"}
			label, value := "Submit", "synthetic-input"
			if confirm {
				req.Kind = sshaskpass.KindConfirm
				label, value = "Confirm", "yes"
			}
			d := NewSSH(newPickerTestCommon(), req)
			if !confirm {
				d.input.SetValue(value)
			}
			require.Equal(t, ActionSSHSubmit{RequestID: req.ID, Secret: value}, clickAction(t, d, label, 100, 40))
			require.Equal(t, ActionSSHCancel{RequestID: req.ID}, clickAction(t, d, "Cancel", 100, 40))
		}
	})
	t.Run("api key centered and onboarding", func(t *testing.T) {
		t.Parallel()
		for _, onboarding := range []bool{false, true} {
			d, _ := NewAPIKeyInput(newPickerTestCommon(), onboarding, catwalk.Provider{Name: "Synthetic"}, config.SelectedModel{}, "")
			require.Equal(t, ActionChangeAPIKeyState{State: APIKeyInputStateVerifying}, clickAction(t, d, "Submit", 100, 40))
			require.IsType(t, ActionClose{}, clickAction(t, d, "Cancel", 100, 40))
			d.state = APIKeyInputStateVerifying
			requireNoActionButtons(t, d)
		}
	})
}

type actionOAuthProvider struct{ codeEntry bool }

func (actionOAuthProvider) name() string                                      { return "Synthetic" }
func (actionOAuthProvider) initiateAuth(context.Context) tea.Msg              { return nil }
func (actionOAuthProvider) startPolling(context.Context, string, int) tea.Msg { return nil }
func (actionOAuthProvider) stopPolling() tea.Msg                              { return nil }
func (p actionOAuthProvider) supportsCodeEntry() bool                         { return p.codeEntry }
func (actionOAuthProvider) submitCode(context.Context, string) tea.Msg        { return nil }

func TestAuthActionButtons(t *testing.T) {
	t.Parallel()
	t.Run("oauth states", func(t *testing.T) {
		t.Parallel()
		for _, onboarding := range []bool{false, true} {
			d, _ := newOAuth(newPickerTestCommon(), onboarding, catwalk.Provider{}, config.SelectedModel{}, "", actionOAuthProvider{})
			d.State, d.verificationURL, d.userCode = OAuthStateDisplay, "https://example.invalid/auth", "SYNTHETIC"
			require.IsType(t, ActionCmd{}, clickAction(t, d, "Open browser", 100, 40))
			require.IsType(t, ActionCmd{}, clickAction(t, d, "Copy code", 100, 40))
			require.IsType(t, ActionCloseOAuth{}, clickAction(t, d, "Cancel", 100, 40))
			d.State = OAuthStateInitializing
			require.IsType(t, ActionCloseOAuth{}, clickAction(t, d, "Cancel", 100, 40))
			d.State = OAuthStateSaving
			requireNoActionButtons(t, d)
			d.State = OAuthStateSuccess
			require.IsType(t, ActionSelectModel{}, clickAction(t, d, "Continue", 100, 40))
			d.State = OAuthStateError
			require.IsType(t, ActionCloseOAuth{}, clickAction(t, d, "Cancel", 100, 40))
		}
	})
	t.Run("oauth code entry keeps enter", func(t *testing.T) {
		t.Parallel()
		d, _ := newOAuth(newPickerTestCommon(), false, catwalk.Provider{}, config.SelectedModel{}, "", actionOAuthProvider{codeEntry: true})
		d.State, d.verificationURL = OAuthStateDisplay, "https://example.invalid/auth"
		d.codeInput.Focus()
		d.codeInput.SetValue("synthetic-code")
		require.IsType(t, ActionCmd{}, clickAction(t, d, "Continue", 100, 40))
	})
	t.Run("mcp skip, start and reopen", func(t *testing.T) {
		t.Parallel()
		d, _ := NewMCPAuth(newPickerTestCommon(), []mcptools.PendingAuthServer{{Name: "Synthetic", URL: "https://example.invalid"}}, func(string) string { return "https://example.invalid/auth" })
		require.IsType(t, ActionClose{}, clickAction(t, d, "Skip", 100, 40))
		d.current = 0
		require.IsType(t, ActionCmd{}, clickAction(t, d, "Open browser", 100, 40))
		require.Contains(t, ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, 40)).Render()), "Waiting for authorization")
		// Reopening returns a command; the test never runs the browser.
		require.IsType(t, ActionCmd{}, clickAction(t, d, "Open browser", 100, 40))
		require.IsType(t, ActionClose{}, clickAction(t, d, "Cancel", 100, 40))
		d.HandleMsg(ActionMCPAuthErrored{Error: errors.New("synthetic error")})
		require.IsType(t, ActionClose{}, clickAction(t, d, "Cancel", 100, 40))
	})
	t.Run("aws open and finish", func(t *testing.T) {
		t.Parallel()
		d, _ := NewAWSSSO(newPickerTestCommon(), "synthetic-login")
		require.IsType(t, ActionClose{}, clickAction(t, d, "Cancel", 100, 40))
		d.SetURL("https://example.invalid/auth")
		require.IsType(t, ActionCmd{}, clickAction(t, d, "Open browser", 100, 40))
		d.Finish("")
		require.IsType(t, ActionClose{}, clickAction(t, d, "Continue", 100, 40))
		d.Finish("synthetic error")
		require.IsType(t, ActionClose{}, clickAction(t, d, "Cancel", 100, 40))
	})
}

// TestActionButtonsActOnRelease checks that a button acts only when the
// press that began on it is let go over it, and that a press held while
// the buttons change acts as none of them.
func TestActionButtonsActOnRelease(t *testing.T) {
	t.Parallel()
	d := NewThemeNew(newPickerTestCommon(), "base")
	cancel := actionPoint(t, d, "Cancel", 100, 40)
	press := tea.MouseClickMsg{X: cancel.X, Y: cancel.Y, Button: tea.MouseLeft}
	away := tea.MouseMotionMsg{X: 0, Y: 0, Button: tea.MouseLeft}
	back := tea.MouseMotionMsg{X: cancel.X, Y: cancel.Y, Button: tea.MouseLeft}

	require.Nil(t, d.HandleMsg(press), "a press only arms the button")
	d.HandleMsg(away)
	require.Nil(t, d.HandleMsg(release(0, 0)), "letting go off it acts on nothing")

	d.HandleMsg(press)
	d.HandleMsg(away)
	d.HandleMsg(back)
	require.IsType(t, ActionClose{}, d.HandleMsg(release(cancel.X, cancel.Y)), "sliding back before letting go acts")

	d.HandleMsg(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	require.Nil(t, d.HandleMsg(release(cancel.X, cancel.Y)), "a press begun elsewhere acts on nothing")

	a, _ := NewAWSSSO(newPickerTestCommon(), "synthetic-login")
	a.SetURL("https://example.invalid/auth")
	open := actionPoint(t, a, "Open browser", 100, 40)
	a.HandleMsg(tea.MouseClickMsg{X: open.X, Y: open.Y, Button: tea.MouseLeft})
	a.Finish("")
	// Continue is now the first button, as Open browser was.
	cont := actionPoint(t, a, "Continue", 100, 40)
	require.Nil(t, a.HandleMsg(release(cont.X, cont.Y)), "the press on Open browser does not act as Continue")
}

// TestActionButtonLooks checks that an idle button keeps its chip, the
// pointer lights only the button under it, a held press shows apart from
// hover while the pointer stays on it, and leaving puts both out.
func TestActionButtonLooks(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	d := NewThemeNew(com, "base")
	area := image.Rect(0, 0, 100, 40)
	cancel := paintedTextPoint(t, drawScreen(d, area), "Cancel")
	create := paintedTextPoint(t, drawScreen(d, area), "Create")
	background := func(p image.Point) color.Color {
		return color.RGBAModel.Convert(drawScreen(d, area).CellAt(p.X, p.Y).Style.Bg)
	}
	idle := color.RGBAModel.Convert(com.Styles.Button.Blurred.GetBackground())
	require.Equal(t, idle, background(cancel), "an idle button keeps its chip")

	require.True(t, d.Hover(cancel.X, cancel.Y))
	hovered := background(cancel)
	require.Equal(t, color.RGBAModel.Convert(com.Styles.Button.Hovered.GetBackground()), hovered)
	require.Equal(t, idle, background(create), "only the button under the pointer lights")

	d.HandleMsg(tea.MouseClickMsg{X: cancel.X, Y: cancel.Y, Button: tea.MouseLeft})
	pressed := background(cancel)
	require.NotEqual(t, hovered, pressed, "a held press shows apart from hover")
	require.NotEqual(t, idle, pressed)
	d.HandleMsg(tea.MouseMotionMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	require.Equal(t, hovered, background(cancel), "sliding off puts the press out")
	d.HandleMsg(release(0, 0))

	require.True(t, d.Hover(0, 0))
	require.Equal(t, idle, background(cancel), "leaving puts the hover out")
}

func TestActionButtonPlacement(t *testing.T) {
	t.Parallel()
	d := NewThemeNew(newPickerTestCommon(), "base")
	// A narrow dialog stacks its buttons instead of wrapping them.
	require.IsType(t, ActionClose{}, clickAction(t, d, "Cancel", 17, 60))
	// The buttons follow the dialog drawn away from the screen's corner:
	// a click acts on every cell of the button's chip, and on none beside.
	area := image.Rect(10, 5, 90, 35)
	scr := drawScreen(d, area)
	cancel := paintedTextPoint(t, scr, "Cancel")
	chip := scr.CellAt(cancel.X, cancel.Y).Style.Bg
	first, last := cancel.X, cancel.X
	for scr.CellAt(first-1, cancel.Y).Style.Bg == chip {
		first--
	}
	for scr.CellAt(last+1, cancel.Y).Style.Bg == chip {
		last++
	}
	require.IsType(t, ActionClose{}, clickRelease(d, first, cancel.Y))
	require.IsType(t, ActionClose{}, clickRelease(d, last, cancel.Y))
	require.Nil(t, clickRelease(d, first-1, cancel.Y))
	require.Nil(t, clickRelease(d, last+1, cancel.Y))
	// A blank row parts the buttons from the help. A screen too short for
	// it drops that row first, then the buttons, before anything else.
	apart := func(height int) int {
		lines := strings.Split(ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, height)).Render()), "\n")
		buttons := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "Cancel") })
		help := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "esc") })
		if buttons < 0 {
			return 0
		}
		return help - buttons
	}
	require.Equal(t, 2, apart(40))
	height := 40
	for apart(height) == 2 {
		height--
	}
	require.Equal(t, 1, apart(height), "one row short, the blank row goes and the buttons stay")
	require.NotContains(t, ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, 7)).Render()), "Cancel")
}

// requireNoActionButtons checks that d draws no action buttons.
func requireNoActionButtons(t *testing.T, d Dialog) {
	t.Helper()
	screen := ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, 40)).Render())
	for _, label := range []string{"Submit", "Continue", "Open browser", "Cancel"} {
		require.NotContains(t, screen, label)
	}
}
