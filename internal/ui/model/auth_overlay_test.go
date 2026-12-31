package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

type authOverlayWorkspace struct {
	*onboardingWorkspace
	saved any
}

func (w *authOverlayWorkspace) SetProviderAPIKey(_ config.Scope, id string, value any) error {
	w.saved = value
	w.cfg.Providers.Set(id, config.ProviderConfig{ID: id, Models: w.known[0].Models})
	return nil
}

func newAuthOverlayUI(id string) (*UI, *authOverlayWorkspace) {
	w := &authOverlayWorkspace{onboardingWorkspace: newOnboardingWorkspace(id)}
	m := newTestUI()
	m.keyMap = DefaultKeyMap()
	m.com.Workspace = w
	m.userThemeSelected = true
	return m, w
}

func TestAPIKeyDuringQuit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		quit bool
	}{
		{"resume", false},
		{"quit", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// MiniMax needs no network request to check a key.
			m, w := newAuthOverlayUI("minimax")
			model := config.SelectedModel{Provider: "minimax", Model: "large"}
			d, _ := dialog.NewAPIKeyInput(m.com, false, w.known[0], model, config.SelectedModelTypeLarge)
			m.dialog.OpenDialog(d)
			enter := tea.KeyPressMsg{Code: tea.KeyEnter}
			esc := tea.KeyPressMsg{Code: tea.KeyEsc}
			quit := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
			m.Update(tea.PasteMsg{Content: "dummy"})
			// First cover verification, then cover the actual save.
			finishBehindQuit := func(cmd tea.Cmd) {
				t.Helper()
				require.NotNil(t, cmd)
				m.Update(quit)
				m.Update(tea.PasteMsg{Content: "ignored"})
				for _, msg := range runCmd(cmd) {
					m.Update(msg)
				}
				require.Equal(t, dialog.QuitID, m.dialog.DialogLast().ID())
				require.Empty(t, w.cfg.Models)
			}
			finishBehindQuit(m.handleDialogMsg(enter))
			require.Nil(t, w.saved)
			m.Update(esc)
			require.Same(t, d, m.dialog.DialogLast())
			finishBehindQuit(m.handleDialogMsg(enter))
			require.Equal(t, "dummy", w.saved)
			if tc.quit {
				m.Update(quit)
				require.True(t, m.quitting)
				require.Empty(t, w.cfg.Models)
				return
			}
			m.Update(esc)
			require.False(t, m.dialog.HasDialogs())
			require.Equal(t, model, w.cfg.Models[config.SelectedModelTypeLarge])
		})
	}
}

func TestOAuthDuringQuit(t *testing.T) {
	t.Parallel()
	m, w := newAuthOverlayUI("hyper")
	// Supply a grant directly, without starting a real authorization.
	d, _ := dialog.NewOAuthHyper(m.com, false, w.known[0], config.SelectedModel{}, config.SelectedModelTypeLarge)
	m.dialog.OpenDialog(d)
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	token := &oauth.Token{AccessToken: "dummy"}
	save := m.handleDialogMsg(dialog.ActionCompleteOAuth{Token: token})
	require.Equal(t, dialog.OAuthStateSaving, d.State)
	for _, msg := range runCmd(save) {
		m.Update(msg)
	}
	require.Equal(t, dialog.QuitID, m.dialog.DialogLast().ID())
	require.Same(t, token, w.saved)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	require.Same(t, d, m.dialog.DialogLast())
	require.Equal(t, dialog.OAuthStateSuccess, d.State)
}

func TestCoveredOAuthReceivesOnlyItsOwnResult(t *testing.T) {
	t.Parallel()
	m, w := newAuthOverlayUI("hyper")
	p := w.known[0]
	open := func() *dialog.OAuth {
		d, _ := dialog.NewOAuthHyper(m.com, false, p, config.SelectedModel{}, config.SelectedModelTypeLarge)
		m.dialog.OpenDialog(d)
		return d
	}
	save := func() []tea.Msg {
		return runCmd(m.handleDialogMsg(dialog.ActionCompleteOAuth{Token: &oauth.Token{AccessToken: "dummy"}}))
	}
	open()
	stale := save()
	m.dialog.CloseDialog(dialog.OAuthID)
	d := open()
	current := save()
	cover := dialog.NewAuthMethod(m.com, false, p, config.SelectedModel{}, config.SelectedModelTypeLarge)
	m.dialog.OpenDialog(cover)
	for _, msg := range stale {
		m.Update(msg)
	}
	require.Equal(t, dialog.OAuthStateSaving, d.State)
	for _, msg := range current {
		m.Update(msg)
	}
	require.Same(t, cover, m.dialog.DialogLast())
	require.Equal(t, dialog.OAuthStateSuccess, d.State)
}
