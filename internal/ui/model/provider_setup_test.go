package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
)

type onboardingWorkspace struct {
	workspace.Workspace
	cfg       config.Config
	known     []catwalk.Provider
	small     config.SelectedModel
	saveError error
	started   bool
	remote    bool
}

func (w *onboardingWorkspace) Config() *config.Config { return &w.cfg }
func (w *onboardingWorkspace) HasLocalFiles() bool    { return !w.remote }
func (w *onboardingWorkspace) AgentIsReady() bool     { return false }
func (w *onboardingWorkspace) ImportCopilot() bool    { return false }

func (w *onboardingWorkspace) KnownProviders() ([]catwalk.Provider, error) {
	return w.known, nil
}

func (w *onboardingWorkspace) Resolver() config.VariableResolver {
	return config.IdentityResolver()
}

func (w *onboardingWorkspace) InitCoderAgent(context.Context) error {
	w.started = true
	return nil
}

func (w *onboardingWorkspace) GetDefaultSmallModel(string) config.SelectedModel {
	return w.small
}

func (w *onboardingWorkspace) UpdatePreferredModel(_ config.Scope, typ config.SelectedModelType, m config.SelectedModel) error {
	if w.saveError != nil {
		return w.saveError
	}
	w.cfg.Models[typ] = m
	return nil
}

func newOnboardingWorkspace(ids ...string) *onboardingWorkspace {
	w := &onboardingWorkspace{cfg: config.Config{
		Options:   &config.Options{},
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Models:    map[config.SelectedModelType]config.SelectedModel{},
	}}
	for _, id := range ids {
		w.known = append(w.known, catwalk.Provider{ID: catwalk.InferenceProvider(id), Name: id, Models: []catwalk.Model{{ID: "large"}, {ID: "small"}}, DefaultLargeModelID: "large", DefaultSmallModelID: "small"})
	}
	return w
}

func providerUI(w *onboardingWorkspace) *UI {
	m := newTestUI()
	m.com.Workspace = w
	m.state, m.focus = uiOnboarding, uiFocusNone
	m.keyMap = DefaultKeyMap()
	cmd := m.openProviders()
	m.providersLoaded(cmd().(providersLoadedMsg))
	return m
}

func TestOnboardingQuit(t *testing.T) {
	t.Parallel()
	m := providerUI(newOnboardingWorkspace("openai"))
	quit := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	m.Update(quit)
	require.IsType(t, &dialog.Quit{}, m.dialog.DialogLast())
	require.False(t, m.quitting)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, dialog.ProvidersID, m.dialog.DialogLast().ID())

	m.chooseProvider("litellm")
	step := m.dialog.DialogLast()
	const address = "http://localhost:8765/v1"
	m.Update(tea.PasteMsg{Content: address})
	draw := func() (string, *tea.Cursor) {
		s := uv.NewScreenBuffer(80, 30)
		cur := m.drawLayers(s, s.Bounds())
		return s.String(), cur
	}
	before, cursor := draw()
	require.Contains(t, before, address)
	require.NotNil(t, cursor)
	m.Update(quit)
	m.Update(tea.PasteMsg{Content: "ignored"})
	prompt, cur := draw()
	require.Contains(t, prompt, "Are you sure you want to quit?")
	require.Contains(t, prompt, address)
	require.Nil(t, cur)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	require.Same(t, step, m.dialog.DialogLast())
	after, cur := draw()
	require.Equal(t, before, after)
	require.Equal(t, cursor, cur)
	m.Update(quit)
	m.Update(quit)
	require.True(t, m.quitting)
}

func TestOnboardingMeasurement(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("hyper", "openai", "bedrock")
	m := providerUI(w)
	var steps, outcomes []string
	var picks, exits []map[string]any
	m.com.Onboarding = event.NewOnboarding(func(name string, props ...any) {
		require.NotContains(t, fmt.Sprint(props...), "private")
		row := make(map[string]any)
		for i := 0; i < len(props); i += 2 {
			row[props[i].(string)] = props[i+1]
		}
		switch name {
		case "crush onboarding step entered":
			steps = append(steps, row["step"].(string))
		case "crush onboarding step ended":
			outcomes = append(outcomes, row["outcome"].(string))
		case "crush onboarding provider chosen":
			picks = append(picks, row)
		case "crush onboarding exited":
			exits = append(exits, row)
		}
	})
	m.com.Onboarding.Start()
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	esc := tea.KeyPressMsg{Code: tea.KeyEsc}
	m.handleDialogMsg(tea.PasteMsg{Content: "private search"})
	m.handleDialogMsg(esc)
	m.handleDialogMsg(tea.PasteMsg{Content: "bedrock"})
	m.handleDialogMsg(enter)
	m.handleDialogMsg(enter)
	m.handleDialogMsg(esc)
	m.handleDialogMsg(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.handleDialogMsg(enter)
	m.handleDialogAction(dialog.ActionClose{})
	m.handleDialogAction(dialog.ActionClose{})
	m.handleDialogMsg(esc)
	m.handleDialogMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	m.handleDialogMsg(enter)
	m.handleDialogMsg(tea.KeyPressMsg{Code: 'l', Text: "l"})
	m.handleDialogMsg(enter)
	endDialogGrace(m)
	m.handleDialogMsg(tea.PasteMsg{Content: "private key"})
	quit := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	m.Update(quit)
	m.Update(esc)
	require.Empty(t, exits)
	m.Update(quit)
	m.Update(quit)
	require.Equal(t, []string{
		"provider list", "aws method", "aws credentials", "aws method",
		"key entry", "aws method", "provider list", "auth method", "key entry",
	}, steps)
	require.Len(t, outcomes, len(steps))
	require.Equal(t, "back", outcomes[2])
	require.Equal(t, "quit", outcomes[len(outcomes)-1])
	require.Len(t, picks, 2)
	require.Equal(t, "more", picks[0]["section"])
	require.Equal(t, 1, picks[0]["position"])
	require.Equal(t, true, picks[0]["searched"])
	require.Equal(t, "featured", picks[1]["section"])
	require.Equal(t, 2, picks[1]["position"])
	require.Equal(t, false, picks[1]["searched"])
	require.Len(t, exits, 1)
	require.Equal(t, "openai", exits[0]["provider"])
	require.Equal(t, "key entry", exits[0]["last step"])
	require.Equal(t, false, exits[0]["submitted"])
}

func TestOnboardingQuitWhileConnecting(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("openai")
	m := providerUI(w)
	m.connecting(w.known[0])
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m.Update(providerStartedMsg{id: "openai", err: errors.New("unavailable")})
	require.Equal(t, dialog.QuitID, m.dialog.DialogLast().ID())
	m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	require.False(t, m.quitting)
	require.False(t, m.onboarding.busy)
	require.Equal(t, dialog.ProvidersID, m.dialog.DialogLast().ID())
	s := uv.NewScreenBuffer(80, 26)
	m.drawLayers(s, s.Bounds())
	require.Contains(t, s.String(), "Couldn’t start the selected provider.")
}

func TestOnboardingOAuthResultDuringQuit(t *testing.T) {
	t.Parallel()
	m := providerUI(newOnboardingWorkspace("hyper"))
	m.chooseProvider("hyper")
	auth := m.dialog.DialogLast().(*dialog.OAuth)
	m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m.Update(dialog.ActionOAuthErrored{Error: errors.New("sign-in expired")})
	require.Equal(t, dialog.QuitID, m.dialog.DialogLast().ID())
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	require.Same(t, auth, m.dialog.DialogLast())
	require.Equal(t, dialog.OAuthStateError, auth.State)
}

func TestOnboardingOAuthToPrompt(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("hyper")
	m := providerUI(w)
	m.userThemeSelected = true
	m.chooseProvider("hyper")
	endDialogGrace(m)
	auth := m.dialog.DialogLast().(*dialog.OAuth)
	auth.State = dialog.OAuthStateSuccess
	w.cfg.Providers.Set("hyper", config.ProviderConfig{ID: "hyper", OAuthToken: &oauth.Token{}, Models: w.known[0].Models})
	draw := func() string {
		s := uv.NewScreenBuffer(80, 26)
		m.drawLayers(s, s.Bounds())
		return s.String()
	}
	success := draw()
	require.Contains(t, success, "Authentication successful!")

	// Force a frame between acknowledging sign-in and starting the agent.
	start := m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.NotNil(t, start)
	require.True(t, m.onboarding.busy)
	require.Equal(t, success, draw())

	m.Update(start())
	require.True(t, w.started)
	require.False(t, m.dialog.HasDialogs())
	require.Equal(t, uiLanding, m.state)
	require.Equal(t, uiFocusEditor, m.focus)
}

func TestOnboardingSkipsUpdateBanner(t *testing.T) {
	t.Parallel()

	m := newTestUI()
	m.state = uiOnboarding
	update := app.UpdateAvailableMsg{CurrentVersion: "1.2.0", LatestVersion: "1.2.1"}
	m.Update(update)
	require.True(t, m.status.msg.IsEmpty())

	update.IsDevelopment = true
	m.Update(update)
	require.True(t, m.status.msg.IsEmpty())

	m.state = uiLanding
	m.Update(update)
	require.Equal(t, util.InfoTypeUpdate, m.status.msg.Type)
	require.Contains(t, m.status.msg.Msg, update.LatestVersion)
}

func TestOnboardingCatalog(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("bedrock", "openai", "zai", "xai", "gemini", "copilot", "anthropic", "bedrock-europe", "hyper", "openrouter", "disabled")
	w.remote = true // Ignore any credentials on the machine running this test.
	providers := w.cfg.Providers
	providers.Set("disabled", config.ProviderConfig{Disable: true})
	providers.Set("bedrock-europe", config.ProviderConfig{ID: "bedrock-europe"})
	providers.Set("gemini", config.ProviderConfig{APIKey: "$GEMINI_API_KEY", APIKeyTemplate: "$GEMINI_API_KEY"})
	providers.Set("anthropic", config.ProviderConfig{APIKey: "secret", APIKeyTemplate: "secret"})
	providers.Set("plugin", config.ProviderConfig{ID: "plugin", Name: "A custom provider", Models: []catwalk.Model{{ID: "one"}}})
	c := onboardingProviders(w.known, w)
	var ids []string
	for _, row := range c.featured {
		ids = append(ids, row.ID)
	}
	require.Equal(t, []string{"hyper", "openai", "copilot", "anthropic", "gemini", "openrouter", "xai"}, ids)
	require.Equal(t, "Built for Crush · Sign In", c.featured[0].Hint)
	require.Equal(t, "API Key Found", c.featured[3].Hint)
	require.Equal(t, "GEMINI_API_KEY Found", c.featured[4].Hint)
	require.True(t, c.featured[4].Found)
	require.NotContains(t, c.byID, "disabled")
	require.NotContains(t, c.byID, "bedrock")
	require.Contains(t, c.byID, "bedrock-europe")
	require.Contains(t, c.byID, "ollama")
	require.Equal(t, "plugin", c.more[0].ID)
	for i := 1; i < len(c.more); i++ {
		require.LessOrEqual(t, strings.ToLower(c.more[i-1].Name), strings.ToLower(c.more[i].Name))
	}
	w.cfg.Options.DisableDefaultProviders = true
	c = onboardingProviders(w.known, w)
	require.NotContains(t, c.byID, "openai")
	require.NotContains(t, c.byID, "ollama")
	require.Contains(t, c.byID, "plugin")
}

func TestOnboardingCopilotToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, ".config"))
	dir := filepath.Join(home, ".config", "github-copilot")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "apps.json")
	w := newOnboardingWorkspace("copilot")
	row := func() dialog.ProviderChoice {
		return onboardingProviders(w.known, w).featured[0]
	}

	checkImport := func(found bool) {
		t.Helper()
		m := providerUI(w)
		var failures int
		m.com.Onboarding = event.NewOnboarding(func(name string, props ...any) {
			require.NotContains(t, fmt.Sprint(props...), "test-token")
			if name == "crush onboarding failed" {
				require.Contains(t, props, "token import")
				failures++
			}
		})
		m.com.Onboarding.Start()
		cmd := m.chooseProvider("copilot")
		require.NotNil(t, cmd)
		m.providerLoginResult(cmd().(providerLoginMsg))
		require.Equal(t, found, failures == 1)
	}

	require.False(t, row().Found)
	checkImport(false)
	for _, data := range []string{
		"invalid",
		`{"other":{"oauth_token":"test-token"}}`,
		`{"github.com:Iv1.b507a08c87ecfe98":{"oauth_token":"  "}}`,
	} {
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
		choice := row()
		require.False(t, choice.Found)
		require.Equal(t, "Sign In with GitHub", choice.Hint)
		require.Equal(t, "Sign In", choice.ShortHint)
	}
	const data = `{"github.com:Iv1.b507a08c87ecfe98":{"oauth_token":"test-token"}}`
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	choice := providerUI(w).onboarding.catalog.featured[0]
	require.True(t, choice.Found)
	require.Equal(t, "OAuth Token Found", choice.Hint)
	checkImport(true)
	require.Equal(t, "Token Found", choice.ShortHint)
	require.Zero(t, w.cfg.Providers.Len())

	w.remote = true
	require.Equal(t, "Sign In with GitHub", row().Hint)
	w.remote = false
	w.cfg.Providers.Set("copilot", config.ProviderConfig{APIKey: "configured"})
	require.Equal(t, "API Key Found", row().Hint)
	w.cfg.Providers.Set("copilot", config.ProviderConfig{OAuthToken: &oauth.Token{AccessToken: "configured"}})
	require.Equal(t, "Signed In", row().Hint)
}

func TestProviderSetupNavigation(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("hyper", "openai", "xai", "anthropic", "bedrock")
	m := providerUI(w)
	root := m.dialog.DialogLast()
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	esc := tea.KeyPressMsg{Code: tea.KeyEsc}
	m.handleDialogMsg(tea.PasteMsg{Content: "codex"})
	m.handleDialogMsg(enter)
	require.Equal(t, dialog.AuthMethodID, m.dialog.DialogLast().ID())
	m.handleDialogMsg(esc)
	require.Same(t, root, m.dialog.DialogLast())
	s := uv.NewScreenBuffer(80, 26)
	cur := m.drawLayers(s, s.Bounds())
	require.True(t, cur.Blink)
	require.Contains(t, s.String(), "  > codex")
	require.NotContains(t, s.String(), "More Providers")
	require.Empty(t, strings.TrimSpace(strings.Split(s.String(), "\n")[25]))
	m.handleDialogMsg(enter)
	m.handleDialogMsg(tea.KeyPressMsg{Code: 'l', Text: "l"})
	m.handleDialogMsg(enter)
	require.Equal(t, dialog.APIKeyInputID, m.dialog.DialogLast().ID())
	s = uv.NewScreenBuffer(80, 26)
	m.drawLayers(s, s.Bounds())
	require.Contains(t, s.String(), "  Enter your openai Key.")
	require.NotContains(t, s.String(), "codex")
	m.handleDialogAction(dialog.ActionClose{})
	require.Same(t, root, m.dialog.DialogLast())
	for id, expected := range map[string]string{"hyper": dialog.OAuthID, "xai": dialog.AuthMethodID, "anthropic": dialog.APIKeyInputID, "bedrock": dialog.CloudSetupID, "litellm": dialog.LocalSetupID} {
		m.chooseProvider(id)
		require.Equal(t, expected, m.dialog.DialogLast().ID(), id)
		m.handleDialogAction(dialog.ActionClose{})
		require.Same(t, root, m.dialog.DialogLast())
	}
}

func TestOnboardingUsesOnlyAccountModels(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("openai")
	p := w.known[0]
	pc := config.ProviderConfig{ID: "openai", Models: p.Models, OAuthToken: &oauth.Token{}, ChatGPTModels: []catwalk.Model{{ID: "plan-a"}, {ID: "plan-b"}}}
	w.cfg.Providers.Set("openai", pc)
	m := providerUI(w)
	require.Nil(t, m.chooseProvider("openai"))
	require.Equal(t, dialog.ModelsID, m.dialog.DialogLast().ID())
	cmd := m.handleDialogMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.NotNil(t, cmd)
	require.Equal(t, dialog.ModelsID, m.dialog.DialogLast().ID())
	require.False(t, w.started)
	require.NoError(t, cmd().(providerStartedMsg).err)
	require.True(t, w.started)
	require.Equal(t, "plan-a", w.cfg.Models[config.SelectedModelTypeLarge].Model)
	require.Equal(t, "plan-a", w.cfg.Models[config.SelectedModelTypeSmall].Model)
}

func TestOnboardingRefreshedHyperDefault(t *testing.T) {
	t.Parallel()
	for _, defaultID := range []string{"new", ""} {
		t.Run("default="+defaultID, func(t *testing.T) {
			t.Parallel()
			w := newOnboardingWorkspace("hyper")
			m := providerUI(w)
			m.chooseProvider("hyper")
			auth := m.dialog.DialogLast().(*dialog.OAuth)
			auth.State = dialog.OAuthStateSuccess
			// The old default is still available after authentication.
			w.cfg.Providers.Set("hyper", config.ProviderConfig{
				ID:                  "hyper",
				OAuthToken:          &oauth.Token{},
				Models:              []catwalk.Model{{ID: "large"}, {ID: "new"}},
				HyperDefaultModelID: new(defaultID),
			})
			endDialogGrace(m)
			start := m.handleDialogMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			if defaultID == "" {
				require.Nil(t, start)
				require.Equal(t, dialog.ModelsID, m.dialog.DialogLast().ID())
				return
			}
			require.NotNil(t, start)
			require.NoError(t, start().(providerStartedMsg).err)
			require.Equal(t, defaultID, w.cfg.Models[config.SelectedModelTypeLarge].Model)
		})
	}
}

func TestOnboardingDefault(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("openai")
	p := w.known[0]
	preferred := config.SelectedModel{Provider: "openai", Model: "small", MaxTokens: 42}
	selected, n := onboardingModel(p, p.Models, preferred)
	require.Equal(t, 1, n)
	require.Equal(t, preferred, selected)
	selected, n = onboardingModel(p, p.Models, config.SelectedModel{})
	require.Equal(t, 1, n)
	require.Equal(t, "large", selected.Model)
	selected, n = onboardingModel(p, []catwalk.Model{{ID: "only", DefaultMaxTokens: 512}}, preferred)
	require.Equal(t, 1, n)
	require.Equal(t, "only", selected.Model)
	require.EqualValues(t, 512, selected.MaxTokens)
	_, n = onboardingModel(p, nil, preferred)
	require.Zero(t, n)
	p.ID = catwalk.InferenceProviderAzure
	_, n = onboardingModel(p, p.Models, config.SelectedModel{})
	require.Equal(t, 2, n)
}

func TestProviderSetupSaveFailure(t *testing.T) {
	t.Parallel()
	w := newOnboardingWorkspace("anthropic")
	m := providerUI(w)
	m.chooseProvider("anthropic")
	w.cfg.Providers.Set("anthropic", config.ProviderConfig{ID: "anthropic", Models: w.known[0].Models})
	w.saveError = errors.New("save failed")
	cmd := m.handleDialogAction(dialog.ActionSelectModel{Provider: w.known[0]})
	require.NotNil(t, cmd)
	require.Equal(t, dialog.APIKeyInputID, m.dialog.DialogLast().ID())
	result := cmd().(providerStartedMsg)
	require.ErrorIs(t, result.err, w.saveError)
	m.providerStarted(result)
	require.False(t, w.started)
	require.False(t, m.onboarding.busy)
	require.Equal(t, uiOnboarding, m.state)
	require.Equal(t, dialog.ProvidersID, m.dialog.DialogLast().ID())
}
