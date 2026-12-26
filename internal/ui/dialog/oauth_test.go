package dialog

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// testOAuthProvider is a no-op OAuth provider for rendering tests.
type testOAuthProvider struct {
	oauthAPIKey
	codeEntry bool
}

func (p testOAuthProvider) name() string { return "Grok" }

func (p testOAuthProvider) initiateAuth(context.Context) tea.Msg { return nil }

func (p testOAuthProvider) startPolling(context.Context, string, int) tea.Msg { return nil }

func (p testOAuthProvider) supportsCodeEntry() bool { return p.codeEntry }

func (p testOAuthProvider) submitCode(context.Context, string) tea.Msg { return nil }

const testOAuthURL = "https://accounts.x.ai/oauth2/authorize?client-id=abc-def-ghi&redirect-uri=http%3A%2F%2F127.0.0.1%3A5678&state=xyz-123"

func newTestOAuth(codeEntry bool) *OAuth {
	s := styles.CharmtonePantera()
	m, _ := newOAuth(&common.Common{Styles: &s}, false,
		catwalk.Provider{ID: catwalk.InferenceProviderXAI, Name: "xAI"},
		config.SelectedModel{}, config.SelectedModelTypeLarge,
		testOAuthProvider{codeEntry: codeEntry})
	return m
}

// TestOAuthPasteFieldCursor verifies the cursor sits on the paste field
// row when it is focused, below the instructions and URL above it.
func TestOAuthPasteFieldCursor(t *testing.T) {
	t.Parallel()

	for _, w := range []int{100, 40} {
		m := newTestOAuth(true)
		m.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL})
		m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
		lines := drawFits(t, m, w, 30)
		scr := uv.NewScreenBuffer(w, 30)
		cur := m.Draw(scr, scr.Bounds())
		require.NotNil(t, cur, "width %d", w)
		require.Contains(t, lines[cur.Y], "> Paste", "width %d", w)
		require.Equal(t, "P", scr.CellAt(cur.X, cur.Y).Content, "width %d", w)
		require.True(t, strings.HasPrefix(strings.TrimSpace(lines[cur.Y]), "│"))
	}
}

// TestOAuthPasteFieldFitsOneLine verifies the paste field's placeholder
// stays on one line instead of wrapping inside the dialog.
func TestOAuthPasteFieldFitsOneLine(t *testing.T) {
	t.Parallel()

	m := newTestOAuth(true)
	m.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL})
	lines := drawFits(t, m, 40, 30)
	out := strings.Join(lines, "\n")
	require.Contains(t, out, "> Paste the code from the browser")
	require.NotContains(t, out, "browser..  ")
}

// TestOAuthBusyStatesShowTitleAndHelp verifies the initializing and
// saving screens keep the dialog title, and that initializing tells the
// user esc cancels.
func TestOAuthBusyStatesShowTitleAndHelp(t *testing.T) {
	t.Parallel()

	for _, w := range []int{100, 40} {
		m := newTestOAuth(false)
		out := strings.Join(drawFits(t, m, w, 30), "\n")
		require.Contains(t, out, "Grok")
		require.Contains(t, out, "Initializing...")
		require.Contains(t, out, "esc "+escLabel(m.ShortHelp()))
		require.Equal(t, cancelKey.Help().Desc, escLabel(m.ShortHelp()))

		m.State = OAuthStateSaving
		out = strings.Join(drawFits(t, m, w, 30), "\n")
		require.Contains(t, out, "Grok")
		require.Contains(t, out, "Fetching models...")
	}
}

// TestOAuthHelpKeepsEscWhenNarrow verifies esc stays in the help bar
// when the optional hints are truncated.
func TestOAuthHelpKeepsEscWhenNarrow(t *testing.T) {
	t.Parallel()

	for _, codeEntry := range []bool{false, true} {
		for _, userCode := range []string{"", "ABCD-EFGH"} {
			m := newTestOAuth(codeEntry)
			m.HandleMsg(ActionInitiateOAuth{UserCode: userCode, VerificationURL: "https://example.com/device"})
			require.Equal(t, cancelKey.Help().Desc, escLabel(m.ShortHelp()), "codeEntry=%v userCode=%q", codeEntry, userCode)
			out := strings.Join(drawFits(t, m, 40, 30), "\n")
			require.Contains(t, out, "esc "+cancelKey.Help().Desc, "codeEntry=%v userCode=%q", codeEntry, userCode)
		}
	}
}

// TestOAuthErrorShowsReason verifies the failure reason is shown in the
// dialog, wrapped inside it, rather than only in the status bar.
func TestOAuthErrorShowsReason(t *testing.T) {
	t.Parallel()

	for _, w := range []int{100, 40} {
		m := newTestOAuth(false)
		m.HandleMsg(ActionOAuthErrored{Error: errors.New("failed to start browser auth: listen tcp 127.0.0.1:56121: bind: address already in use")})
		out := strings.Join(drawFits(t, m, w, 30), "\n")
		require.Contains(t, out, "Authentication failed.")
		require.Contains(t, out, "failed to start browser")
		require.Contains(t, out, "already in use")
	}
}

// TestOAuthDrawsWholeURL verifies the verification URL is drawn whole,
// broken to the content width rather than truncated.
func TestOAuthDrawsWholeURL(t *testing.T) {
	t.Parallel()

	for _, w := range []int{100, 40} {
		m := newTestOAuth(false)
		m.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL})
		requireLinkDrawn(t, drawFits(t, m, w, 30), testOAuthURL, w)
	}
}

// TestOAuthInstructionsMatchFlow verifies each flow's "Press enter"
// instruction says what enter does, and that the help bar agrees.
func TestOAuthInstructionsMatchFlow(t *testing.T) {
	t.Parallel()

	browser := newTestOAuth(false)
	browser.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL})
	device := newTestOAuth(false)
	device.HandleMsg(ActionInitiateOAuth{UserCode: "ABCD-EFGH", VerificationURL: "https://example.com/device"})

	for name, c := range map[string]struct {
		m    *OAuth
		copy oauthFlowCopy
	}{"browser": {browser, browserFlowCopy}, "device": {device, deviceFlowCopy}} {
		out := strings.Join(drawFits(t, c.m, 100, 30), "\n")
		require.Contains(t, out, "Press enter to "+c.copy.enterHint, name)
		require.Contains(t, out, c.copy.waiting, name)
		require.Equal(t, c.copy.enterHelp, c.m.ShortHelp()[0].Help().Desc, name)
	}
	require.NotEqual(t, browserFlowCopy, deviceFlowCopy)
}

// TestOAuthEscLabels verifies esc cancels while signing in and exits once
// the sign-in has failed, and that a finished sign-in is acknowledged
// with the shared finish keys.
func TestOAuthEscLabels(t *testing.T) {
	t.Parallel()

	m := newTestOAuth(false)
	require.Equal(t, cancelKey.Help().Desc, escLabel(m.ShortHelp()), "starting")
	m.HandleMsg(ActionInitiateOAuth{VerificationURL: "https://example.com/device"})
	require.Equal(t, cancelKey.Help().Desc, escLabel(m.ShortHelp()), "waiting")
	m.State = OAuthStateError
	require.Equal(t, CloseKey.Help().Desc, escLabel(m.ShortHelp()), "failed")
	m.State = OAuthStateSuccess
	require.Equal(t, finishKey("finish").Keys(), m.ShortHelp()[0].Keys(), "finished")
}

// TestOAuthTitle verifies the dialog names the provider in the shared
// sign-in title phrasing.
func TestOAuthTitle(t *testing.T) {
	t.Parallel()

	out := strings.Join(drawFits(t, newTestOAuth(false), 100, 30), "\n")
	require.Contains(t, out, "Authenticate with Grok")
}

// TestOAuthSpinnerSingleSpace verifies the saving status puts exactly one
// space between the spinner and its text.
func TestOAuthSpinnerSingleSpace(t *testing.T) {
	t.Parallel()

	m := newTestOAuth(false)
	m.State = OAuthStateSaving
	out := strings.Join(drawFits(t, m, 100, 30), "\n")
	require.Contains(t, out, "Fetching models...")
	require.NotContains(t, out, "  Fetching models...")
}

// TestOAuthShrinksToShortScreen verifies the sign-in keeps its border,
// help line and device code on screens shorter than its natural height:
// the code box gives up its padding and the spacers go before anything
// is cut. Previously one row short cut the bottom border and the help.
func TestOAuthShrinksToShortScreen(t *testing.T) {
	t.Parallel()

	for _, w := range []int{100, 60, 40, 30} {
		for h := 24; h >= 12; h-- {
			device := newTestOAuth(false)
			device.HandleMsg(ActionInitiateOAuth{UserCode: "ABCD-EFGH", VerificationURL: "https://github.com/login/device"})
			out := strings.Join(drawFits(t, device, w, h), "\n")
			require.Contains(t, out, "ABCD-EFGH", "%dx%d", w, h)
			// The way out always stays; the main action too where both fit.
			require.Contains(t, out, "esc cancel", "%dx%d", w, h)
			if w >= 40 {
				require.Contains(t, out, "enter copy & open", "%dx%d", w, h)
			}

			paste := newTestOAuth(true)
			paste.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL})
			paste.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
			scr := uv.NewScreenBuffer(w, h)
			lines := drawFits(t, paste, w, h)
			require.Contains(t, strings.Join(lines, "\n"), "esc back", "%dx%d", w, h)
			if w >= 40 {
				require.Contains(t, strings.Join(lines, "\n"), "enter submit code", "%dx%d", w, h)
			}
			if cur := paste.Draw(scr, scr.Bounds()); cur != nil {
				require.Contains(t, lines[cur.Y], "> ", "%dx%d", w, h)
			}
		}
	}
}

// TestOAuthDropsAnotherSignInsResult verifies a dismissed sign-in's late
// result cannot move the dialog opened after it.
func TestOAuthDropsAnotherSignInsResult(t *testing.T) {
	t.Parallel()

	first, second := newTestOAuth(false), newTestOAuth(false)
	late := first.authCmd(func(context.Context) tea.Msg {
		return ActionInitiateOAuth{UserCode: "OLD-CODE", VerificationURL: testOAuthURL}
	})()

	require.Nil(t, second.HandleMsg(late))
	require.Equal(t, OAuthStateInitializing, second.State)
	require.NotNil(t, first.HandleMsg(late))
	require.Equal(t, OAuthStateDisplay, first.State)
}

// TestOAuthDismissCancelsSignIn verifies esc ends a step still in flight and
// that whatever the step then returns is dropped.
func TestOAuthDismissCancelsSignIn(t *testing.T) {
	t.Parallel()

	m := newTestOAuth(false)
	step := m.authCmd(func(ctx context.Context) tea.Msg {
		<-ctx.Done()
		return ActionOAuthErrored{Error: ctx.Err()}
	})
	require.IsType(t, ActionCloseOAuth{}, m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape}))
	require.Nil(t, m.HandleMsg(step()))
	require.Equal(t, OAuthStateInitializing, m.State)
}
