package dialog

import (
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

// actionClick finds the visibly rendered label, not the private hit map.
func actionClick(t *testing.T, d Dialog, label string, width, height int) tea.MouseClickMsg {
	t.Helper()
	scr := uv.NewScreenBuffer(width, height)
	d.Draw(scr, scr.Bounds())
	lines := strings.Split(ansi.Strip(scr.Render()), "\n")
	for y, line := range slices.Backward(lines) {
		if before, _, ok := strings.Cut(line, label); ok {
			return tea.MouseClickMsg{X: ansi.StringWidth(before), Y: y, Button: tea.MouseLeft}
		}
	}
	t.Fatalf("button %q not visible:\n%s", label, scr.Render())
	return tea.MouseClickMsg{}
}

func TestCredentialActionButtons(t *testing.T) {
	t.Parallel()
	t.Run("theme validation and create", func(t *testing.T) {
		t.Parallel()
		d := NewThemeNew(testCommon(), "base")
		require.Nil(t, d.HandleMsg(actionClick(t, d, "Create", 100, 40)), "an empty name cannot create")
		d.input.SetValue("synthetic-theme")
		require.Equal(t, ActionCreateTheme{Name: "synthetic-theme", Base: "base"}, d.HandleMsg(actionClick(t, d, "Create", 100, 40)))
		require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
	})
	t.Run("pinentry preserves request", func(t *testing.T) {
		t.Parallel()
		d := NewPinentry(testCommon(), pinentry.PromptRequest{ID: "synthetic-pin", Prompt: "Test prompt"})
		d.input.SetValue("synthetic-input")
		require.Equal(t, ActionPinentrySubmit{RequestID: "synthetic-pin", Secret: "synthetic-input"}, d.HandleMsg(actionClick(t, d, "Submit", 100, 40)))
		require.Equal(t, ActionPinentryCancel{RequestID: "synthetic-pin"}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
		d.input.SetValue("")
		require.NotContains(t, ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, 40)).Render()), "Submit")
	})
	t.Run("pinentry keeps enter with the input", func(t *testing.T) {
		t.Parallel()
		for _, accept := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: 'y', Mod: tea.ModCtrl}} {
			d := NewPinentry(testCommon(), pinentry.PromptRequest{ID: "synthetic-pin", Prompt: "Test prompt"})
			d.input.SetValue("synthetic-input")
			click := actionClick(t, d, "Cancel", 100, 40)
			require.Nil(t, d.HandleMsg(tea.MouseMotionMsg{X: click.X, Y: click.Y}), "hover must not execute an action")
			actionClick(t, d, "Cancel", 100, 40)
			require.Equal(t, ActionPinentrySubmit{RequestID: "synthetic-pin", Secret: "synthetic-input"}, d.HandleMsg(accept), "a pointer over Cancel must not take Enter")
		}
	})
	t.Run("ssh confirmation and masked input", func(t *testing.T) {
		t.Parallel()
		for _, confirm := range []bool{false, true} {
			req := sshaskpass.PromptRequest{ID: "synthetic-ssh", Prompt: "Test prompt"}
			label, value := "Submit", "synthetic-input"
			if confirm {
				req.Kind = sshaskpass.KindConfirm
				label, value = "Confirm", "yes"
			}
			d := NewSSH(testCommon(), req)
			if !confirm {
				d.input.SetValue(value)
			}
			require.Equal(t, ActionSSHSubmit{RequestID: req.ID, Secret: value}, d.HandleMsg(actionClick(t, d, label, 100, 40)))
			require.Equal(t, ActionSSHCancel{RequestID: req.ID}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
		}
	})
	t.Run("api key centered and onboarding", func(t *testing.T) {
		t.Parallel()
		for _, onboarding := range []bool{false, true} {
			d, _ := NewAPIKeyInput(testCommon(), onboarding, catwalk.Provider{Name: "Synthetic"}, config.SelectedModel{}, "")
			require.Equal(t, ActionChangeAPIKeyState{State: APIKeyInputStateVerifying}, d.HandleMsg(actionClick(t, d, "Submit", 100, 40)))
			require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
			d.state = APIKeyInputStateVerifying
			requireNoActionButtons(t, d)
		}
	})
}

type actionOAuthProvider struct{ codeEntry bool }

func (actionOAuthProvider) name() string                     { return "Synthetic" }
func (actionOAuthProvider) initiateAuth() tea.Msg            { return nil }
func (actionOAuthProvider) startPolling(string, int) tea.Cmd { return nil }
func (actionOAuthProvider) stopPolling() tea.Msg             { return nil }
func (p actionOAuthProvider) supportsCodeEntry() bool        { return p.codeEntry }
func (actionOAuthProvider) submitCode(string) tea.Cmd        { return nil }

func TestAuthActionButtons(t *testing.T) {
	t.Parallel()
	t.Run("oauth states without running commands", func(t *testing.T) {
		t.Parallel()
		for _, onboarding := range []bool{false, true} {
			d, _ := newOAuth(testCommon(), onboarding, catwalk.Provider{}, config.SelectedModel{}, "", actionOAuthProvider{})
			d.State, d.verificationURL, d.userCode = OAuthStateDisplay, "https://example.invalid/auth", "SYNTHETIC"
			open := actionClick(t, d, "Open browser", 100, 40)
			require.Nil(t, d.HandleMsg(tea.MouseMotionMsg{X: open.X, Y: open.Y}), "hover must not act")
			require.IsType(t, ActionCmd{}, d.HandleMsg(open))
			require.IsType(t, ActionCmd{}, d.HandleMsg(actionClick(t, d, "Copy code", 100, 40)))
			require.IsType(t, ActionCloseOAuth{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
			d.State = OAuthStateInitializing
			require.IsType(t, ActionCloseOAuth{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
			d.State = OAuthStateSaving
			requireNoActionButtons(t, d)
			d.State = OAuthStateSuccess
			require.IsType(t, ActionSelectModel{}, d.HandleMsg(actionClick(t, d, "Continue", 100, 40)))
			d.State = OAuthStateError
			require.IsType(t, ActionCloseOAuth{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
		}
	})
	t.Run("oauth manual code keeps enter behavior", func(t *testing.T) {
		t.Parallel()
		d, _ := newOAuth(testCommon(), false, catwalk.Provider{}, config.SelectedModel{}, "", actionOAuthProvider{codeEntry: true})
		d.State, d.verificationURL = OAuthStateDisplay, "https://example.invalid/auth"
		d.codeInput.Focus()
		d.codeInput.SetValue("synthetic-code")
		require.IsType(t, ActionCmd{}, d.HandleMsg(actionClick(t, d, "Continue", 100, 40)))
	})
	t.Run("mcp skip start and reopen", func(t *testing.T) {
		t.Parallel()
		d, _ := NewMCPAuth(testCommon(), []mcptools.PendingAuthServer{{Name: "Synthetic", URL: "https://example.invalid"}}, func(string) string { return "https://example.invalid/auth" })
		require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Skip", 100, 40)))
		d.current = 0
		open := actionClick(t, d, "Open browser", 100, 40)
		require.Nil(t, d.HandleMsg(tea.MouseMotionMsg{X: open.X, Y: open.Y}), "hover must not start authentication")
		require.IsType(t, ActionCmd{}, d.HandleMsg(open))
		require.Contains(t, ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, 40)).Render()), "Waiting for authorization")
		// Reopen returns a command; never run the browser in this test.
		require.IsType(t, ActionCmd{}, d.HandleMsg(actionClick(t, d, "Open browser", 100, 40)))
		require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
		d.HandleMsg(ActionMCPAuthErrored{Error: errors.New("synthetic error")})
		require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
	})
	t.Run("aws availability and finish", func(t *testing.T) {
		t.Parallel()
		d, _ := NewAWSSSO(testCommon(), "synthetic-login")
		require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
		d.SetURL("https://example.invalid/auth")
		require.IsType(t, ActionCmd{}, d.HandleMsg(actionClick(t, d, "Open browser", 100, 40)))
		d.Finish("")
		require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Continue", 100, 40)))
		d.Finish("synthetic error")
		require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Cancel", 100, 40)))
	})
}

// TestActionButtonHoverPaintsOnlyUnderPointer checks that an idle button
// keeps its chip, hover lightens the button under the pointer, and
// departure clears it.
func TestActionButtonHoverPaintsOnlyUnderPointer(t *testing.T) {
	t.Parallel()
	com := testCommon()
	d := NewThemeNew(com, "base")
	area := image.Rect(0, 0, 100, 40)
	cancel := paintedTextPoint(t, drawScreen(d, area), "Cancel")
	background := func() color.Color {
		return color.RGBAModel.Convert(drawScreen(d, area).CellAt(cancel.X, cancel.Y).Style.Bg)
	}
	idle := color.RGBAModel.Convert(com.Styles.Button.Blurred.GetBackground())
	require.Equal(t, idle, background(), "an idle button keeps its chip")
	require.Nil(t, d.HandleMsg(motionAt(cancel)))
	require.Equal(t, color.RGBAModel.Convert(com.Styles.Button.Hovered.GetBackground()), background())
	require.Nil(t, d.HandleMsg(motionAt(image.Point{})))
	require.Equal(t, idle, background(), "departure clears the highlight")
}

func TestActionButtonBoundsAndInvalidation(t *testing.T) {
	t.Parallel()
	for _, msg := range []tea.Msg{tea.WindowSizeMsg{Width: 80, Height: 30}, tea.BlurMsg{}} {
		d := NewThemeNew(testCommon(), "base")
		click := actionClick(t, d, "Cancel", 100, 40)
		d.HandleMsg(msg)
		require.Nil(t, d.HandleMsg(click), "old bounds are invalid")
	}
	d := NewThemeNew(testCommon(), "base")
	// A narrow dialog stacks buttons instead of wrapping their hit layers.
	require.IsType(t, ActionClose{}, d.HandleMsg(actionClick(t, d, "Cancel", 17, 60)))
	// Non-origin drawing areas must translate both axes.
	cancel := paintedTextPoint(t, drawScreen(d, image.Rect(10, 5, 90, 35)), "Cancel")
	require.IsType(t, ActionClose{}, d.HandleMsg(clickAt(cancel)))
}

// requireNoActionButtons checks that d paints no action buttons.
func requireNoActionButtons(t *testing.T, d Dialog) {
	t.Helper()
	screen := ansi.Strip(drawScreen(d, image.Rect(0, 0, 100, 40)).Render())
	for _, label := range []string{"Submit", "Continue", "Open browser", "Cancel"} {
		require.NotContains(t, screen, label)
	}
}
