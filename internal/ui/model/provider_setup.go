package model

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
)

type onboardingState struct {
	yesInitializeSelected bool
	catalog               providerCatalog
	large, small          config.SelectedModel
	busy                  bool
	pending               dialog.Action
}

type providersLoadedMsg struct {
	catalog providerCatalog
	err     error
}

func (m *UI) openProviders() tea.Cmd {
	// On a fresh install Crush may have inferred both models from an
	// environment credential. Only carry over user selections made before
	// a provider was usable.
	cfg := m.com.Config()
	if !cfg.HasUsableSelection() {
		m.onboarding.large = cfg.Models[config.SelectedModelTypeLarge]
		m.onboarding.small = cfg.Models[config.SelectedModelTypeSmall]
	}
	m.dialog.OpenDialog(dialog.NewProviders(m.com, nil, nil))
	return m.loadProviders()
}

func (m *UI) loadProviders() tea.Cmd {
	ws := m.com.Workspace
	return func() tea.Msg {
		known, err := ws.KnownProviders()
		return providersLoadedMsg{onboardingProviders(known, ws), err}
	}
}

func (m *UI) providersLoaded(msg providersLoadedMsg) {
	picker, ok := m.dialog.Dialog(dialog.ProvidersID).(*dialog.Providers)
	if !ok {
		return
	}
	if msg.err != nil {
		slog.Warn("Failed to refresh onboarding providers", "error", msg.err)
		if len(m.onboarding.catalog.byID) > 0 {
			return
		}
	}
	m.onboarding.catalog = msg.catalog
	picker.SetChoices(msg.catalog.featured, msg.catalog.more)
	if len(msg.catalog.byID) == 0 {
		picker.SetError("No providers available. Check your Crush configuration.")
	}
}

// Keep the chooser alive under each step so Back restores the exact view.
func (m *UI) backToProviders() *dialog.Providers {
	for m.dialog.HasDialogs() {
		if picker, ok := m.dialog.DialogLast().(*dialog.Providers); ok {
			return picker
		}
		m.dialog.CloseFrontDialog()
	}
	return nil
}

func (m *UI) connecting(p catwalk.Provider) {
	m.onboarding.busy = true
	if picker, ok := m.dialog.DialogLast().(*dialog.Providers); ok {
		picker.SetStatus("Connecting to " + cmp.Or(p.Name, string(p.ID)) + "…")
	}
}

func (m *UI) chooseProvider(id string) tea.Cmd {
	p, ok := m.onboarding.catalog.byID[id]
	if !ok || m.onboarding.busy {
		return nil
	}
	ws := m.com.Workspace
	pc, configured := m.com.Config().Providers.Get(id)
	switch p.ID {
	case catwalk.InferenceProviderBedrock, catwalk.InferenceProviderBedrockEurope, catwalk.InferenceProviderVertexAI, catwalk.InferenceProviderAzure:
		d, cmd := dialog.NewCloudSetup(m.com, p)
		m.dialog.OpenDialog(d)
		return cmd
	case catwalk.InferenceProviderCopilot:
		if !configured {
			m.connecting(p)
			return func() tea.Msg {
				return providerLoginMsg{p, ws.ImportCopilot()}
			}
		}
	case "hyper":
		if pc.OAuthToken != nil && pc.OAuthToken.IsExpired() {
			m.connecting(p)
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				return providerLoginMsg{p, ws.RefreshOAuthToken(ctx, config.ScopeGlobal, id) == nil}
			}
		}
	}
	if !configured && slices.ContainsFunc(serverPresets, func(s dialog.ProviderChoice) bool { return s.ID == id }) {
		d, cmd := dialog.NewLocalSetup(m.com, p)
		m.dialog.OpenDialog(d)
		return cmd
	}
	choice := config.SelectedModel{Provider: id}
	if configured && !pc.NeedsSignIn() {
		// A previous sign-in may have saved a token without being able to
		// fetch its catalog. Let the user reconnect instead of stranding
		// them at an empty list.
		if pc.OAuthToken != nil && len(pc.UsableModels()) == 0 {
			return m.openAuthenticationDialog(p, choice, config.SelectedModelTypeLarge)
		}
		return m.configuredProvider(p)
	}
	if p.ID == catwalk.InferenceProviderOpenAI || p.ID == catwalk.InferenceProviderXAI {
		m.dialog.OpenDialog(dialog.NewAuthMethod(m.com, true, p, choice, config.SelectedModelTypeLarge))
		return nil
	}
	return m.openAuthenticationDialog(p, choice, config.SelectedModelTypeLarge)
}

type providerLoginMsg struct {
	provider catwalk.Provider
	ready    bool
}

func (m *UI) providerLoginResult(msg providerLoginMsg) tea.Cmd {
	if m.state != uiOnboarding {
		return nil
	}
	m.onboarding.busy = false
	if picker, ok := m.dialog.Dialog(dialog.ProvidersID).(*dialog.Providers); ok {
		picker.SetStatus("")
	}
	if msg.ready {
		return m.resolveProvider(msg.provider, config.SelectedModel{})
	}
	return m.openAuthenticationDialog(msg.provider, config.SelectedModel{Provider: string(msg.provider.ID)}, config.SelectedModelTypeLarge)
}

func (m *UI) configuredProvider(p catwalk.Provider) tea.Cmd {
	pc, _ := m.com.Config().Providers.Get(string(p.ID))
	// Only probe a known API Key endpoint. Custom gateways can have a
	// different protocol and server-owned credentials stay on the server.
	if pc.OAuthToken == nil && pc.APIKey != "" && pc.APIKey != oauth.RedactedValue &&
		(p.APIKey != "" || p.ID == catwalk.InferenceProviderBedrock || p.ID == catwalk.InferenceProviderBedrockEurope) {
		d, cmd := dialog.NewDetectedAPIKey(m.com, p, pc)
		m.dialog.OpenDialog(d)
		return cmd
	}
	return m.resolveProvider(p, config.SelectedModel{})
}

func modelInCatalog(models []catwalk.Model, id string) bool {
	return id != "" && slices.ContainsFunc(models, func(model catwalk.Model) bool { return model.ID == id })
}

// onboardingModel never borrows a model from a different provider or the
// API catalog of a subscription account. A missing default is a real choice.
func onboardingModel(p catwalk.Provider, models []catwalk.Model, preferred config.SelectedModel) (config.SelectedModel, int) {
	if preferred.Provider == string(p.ID) && modelInCatalog(models, preferred.Model) {
		return preferred, 1
	}
	var only catwalk.Model
	count := 0
	for _, model := range models {
		if model.ID == "" {
			continue
		}
		// Azure routes by deployment name. A catalog default does
		// not tell us what the user deployed.
		if model.ID == p.DefaultLargeModelID && p.ID != catwalk.InferenceProviderAzure {
			only = model
			count = 1
			break
		}
		only = model
		count++
	}
	if count != 1 {
		return config.SelectedModel{}, count
	}
	return config.SelectedModel{
		Provider:        string(p.ID),
		Model:           only.ID,
		MaxTokens:       only.DefaultMaxTokens,
		ReasoningEffort: only.Reasoning.DefaultEffortLevel,
	}, count
}

func (m *UI) resolveProvider(p catwalk.Provider, selected config.SelectedModel) tea.Cmd {
	if m.onboarding.busy || !m.dialog.ContainsDialog(dialog.ProvidersID) {
		return nil
	}
	pc, configured := m.com.Config().Providers.Get(string(p.ID))
	if !configured || pc.Disable || pc.NeedsSignIn() {
		m.backToProviders().SetError("Couldn’t load the provider. Try again.")
		return nil
	}
	if selected.Model == "" {
		selected = m.onboarding.large
	}
	model, count := onboardingModel(p, pc.UsableModels(), selected)
	switch {
	case count == 0:
		m.backToProviders().SetError("No models available for " + cmp.Or(p.Name, string(p.ID)) + ". Try again.")
		return nil
	case count > 1:
		m.backToProviders()
		m.dialog.OpenDialog(dialog.NewProviderModels(m.com, p))
		return nil
	}
	// Keep the last step visible until the prompt is ready. Popping it
	// here would expose the provider list while the agent starts.
	m.connecting(p)
	ws, small := m.com.Workspace, m.onboarding.small
	return func() tea.Msg {
		return providerStartedMsg{model.Provider, startProvider(ws, model, small)}
	}
}

type providerStartedMsg struct {
	id  string
	err error
}

func startProvider(ws workspace.Workspace, large, small config.SelectedModel) error {
	ctx := context.Background()
	if err := saveModelPick(ws, "", config.SelectedModelTypeLarge, large); err != nil {
		return err
	}
	smallProvider, hasSmall := ws.Config().Providers.Get(small.Provider)
	if !hasSmall || smallProvider.Disable || smallProvider.NeedsSignIn() ||
		!modelInCatalog(smallProvider.UsableModels(), small.Model) {
		small = ws.GetDefaultSmallModel(large.Provider)
		pc, ok := ws.Config().Providers.Get(large.Provider)
		if !ok {
			return errors.New("provider unavailable")
		}
		if large.Provider == string(catwalk.InferenceProviderAzure) ||
			small.Provider != large.Provider || !modelInCatalog(pc.UsableModels(), small.Model) {
			small = large
		}
		if err := saveModelPick(ws, "", config.SelectedModelTypeSmall, small); err != nil {
			return err
		}
	}
	if ws.AgentIsReady() {
		return ws.UpdateAgentModel(ctx)
	}
	return ws.InitCoderAgent(ctx)
}

func (m *UI) providerStarted(msg providerStartedMsg) tea.Cmd {
	if m.state != uiOnboarding {
		return nil
	}
	m.onboarding.busy = false
	picker := m.backToProviders()
	if msg.err != nil {
		slog.Warn("Failed to start provider", "provider", msg.id, "error", msg.err)
		if picker != nil {
			picker.SetError("Couldn’t start the selected provider. Try again.")
		}
		return nil
	}
	m.dialog.CloseDialog(dialog.ProvidersID)
	m.onboarding.catalog = providerCatalog{}
	m.setState(uiLanding, uiFocusEditor)
	m.applyThemeForProvider(msg.id)
	m.invalidateBusyCaches()
	return tea.Batch(m.dispatchBusyRefresh(), m.fetchUsage(), m.textarea.Focus())
}
