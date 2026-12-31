package dialog

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/ui/keyhint"
)

func TestOnboardingQuitHelp(t *testing.T) {
	t.Parallel()
	quit := keyhint.Label("ctrl+c") + " quit"
	check := func(d Dialog, hints ...string) {
		t.Helper()
		for _, width := range []int{80, 48, 40, 32} {
			scr := uv.NewScreenBuffer(width, 26)
			d.Draw(scr, image.Rect(1, 0, width, 25))
			line := strings.TrimSpace(screenRow(scr, 24))
			require.Truef(t, strings.HasSuffix(line, quit), "%s at %d: %q", d.ID(), width, line)
			require.Equal(t, 1, strings.Count(line, quit))
			require.Empty(t, strings.TrimSpace(screenRow(scr, 25)))
			for _, hint := range hints {
				if width == 80 || strings.HasPrefix(hint, "esc ") {
					require.Contains(t, line, hint, "%s at %d", d.ID(), width)
				}
			}
		}
	}

	providers := newTestProviders()
	check(providers, "enter confirm", "↑/↓ choose")
	providers.HandleMsg(tea.PasteMsg{Content: "openai"})
	check(providers, "esc clear")
	providers.SetStatus("Connecting…")
	check(providers)
	models := NewProviderModels(newModelsTestDialog(t, true).com, catwalk.Provider{ID: "openai"})
	check(models, "enter confirm", "esc back")

	method := newTestAuthMethod()
	method.isOnboarding = true
	check(method, "←/→ choose", "enter accept", "esc back")
	api := newTestAPIKeyInput()
	api.isOnboarding = true
	for _, state := range []APIKeyInputState{
		APIKeyInputStateInitial, APIKeyInputStateVerifying, APIKeyInputStateVerified,
		APIKeyInputStateSaving, APIKeyInputStateError,
	} {
		api.state = state
		check(api)
	}
	oauth := newTestOAuth(true)
	defer oauth.cancel()
	oauth.isOnboarding = true
	check(oauth, "esc cancel")
	oauth.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL})
	check(oauth, "tab enter code", "u copy url")
	oauth.HandleMsg(tea.KeyPressMsg{Code: tea.KeyTab})
	check(oauth, "enter submit code", "esc back")
	oauth.HandleMsg(ActionInitiateOAuth{VerificationURL: testOAuthURL, UserCode: "ABCD-EFGH"})
	check(oauth, "enter copy & open", "esc cancel", "c copy code", "u copy url")
	for _, state := range []OAuthState{OAuthStateSuccess, OAuthStateSaving, OAuthStateError} {
		oauth.State = state
		check(oauth)
	}

	local, _ := NewLocalSetup(localTestCommon(&localTestWorkspace{}), catwalk.Provider{ID: "omlx", Name: "oMLX"})
	local.cancel()
	check(local, "esc cancel")
	local.HandleMsg(localModelsMsg{from: local, models: []catwalk.Model{{ID: "one"}, {ID: "two"}}})
	check(local, "enter confirm", "esc back", "↑/↓ choose", "e edit address")
	for _, step := range []localStep{localAddress, localFailed, localReady, localSaving, localServerMode, localConfigured} {
		local.step = step
		check(local)
	}
	com, ws := cloudCommon()
	cloud, _ := NewCloudSetup(com, ws.catalog[0])
	check(cloud, "enter confirm", "esc back", "↑/↓ choose", "r change region")
	cloud.step = awsProfile
	check(cloud, "enter retry", "esc back", "c copy command")
	cloud.busy = true
	check(cloud, "esc back", "c copy command")
	cloud, _ = NewCloudSetup(com, catwalk.Provider{ID: "vertexai"})
	check(cloud, "enter retry", "esc back", "c copy command")
	cloud.busy = true
	check(cloud, "esc back", "c copy command")
	cloud, _ = NewCloudSetup(com, catwalk.Provider{ID: "azure"})
	check(cloud, "enter continue")
	cloud.busy = true
	check(cloud, "esc back")
	cloud.busy, cloud.step = false, azureServer
	check(cloud, "esc back")
}

func TestOnboardingHelpFitsNarrowAddressPrompt(t *testing.T) {
	t.Parallel()
	m, _ := NewLocalSetup(localTestCommon(&localTestWorkspace{}), catwalk.Provider{ID: "litellm", Name: "LiteLLM"})
	scr := uv.NewScreenBuffer(40, 24)
	m.Draw(scr, image.Rect(1, 0, 40, 23))
	want := "enter connect • esc back • " + keyhint.Label("ctrl+c") + " quit"
	require.Equal(t, want, strings.TrimSpace(screenRow(scr, 22)))
}

func TestFramedDialogsOmitQuitHint(t *testing.T) {
	t.Parallel()
	for _, d := range []Dialog{newTestOAuth(false), newTestAuthMethod(), newTestAPIKeyInput(), newModelsTestDialog(t, false)} {
		out := strings.Join(drawFits(t, d, 80, 30), "\n")
		require.NotContains(t, out, "quit", d.ID())
	}
}
