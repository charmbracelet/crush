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
}

type providersLoadedMsg struct {
	catalog providerCatalog
	err     error
}

func onboardingMethod(pc config.ProviderConfig) string {
	switch {
	case pc.OAuthToken != nil:
		return "oauth"
	case pc.APIKey != "":
		return "api key"
	case pc.ID == "bedrock" || pc.ID == "bedrock-europe":
		return "aws chain"
	case pc.ID == "vertexai":
		return "google adc"
	case slices.ContainsFunc(serverPresets, func(s dialog.ProviderChoice) bool { return s.ID == pc.ID }):
		return "local"
	case pc.ID != "":
		return "configured"
	default:
		return ""
	}
}

func (m *UI) onboardingAuth(d dialog.Dialog) {
	switch d := d.(type) {
	case *dialog.OAuth:
		m.com.Onboarding.BeginOAuth(d.Flow())
	case *dialog.APIKeyInput:
		m.com.Onboarding.Method("api key", "entered", "key entry")
	case *dialog.AuthMethod:
		m.com.Onboarding.Step("auth method")
	}
}

func (m *UI) onboardingBack() {
	m.com.Onboarding.Back()
	if cloud, ok := m.dialog.DialogLast().(*dialog.CloudSetup); ok {
		cloud.TrackStep()
	} else {
		m.com.Onboarding.Step("provider list")
	}
}

func (m *UI) openProviders() tea.Cmd {
	m.com.Onboarding.Start()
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
		m.com.Onboarding.InlineError("catalog", "no providers")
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
	var localToken bool
	if tracker := m.com.Onboarding; tracker != nil {
		if picker, ok := m.dialog.Dialog(dialog.ProvidersID).(*dialog.Providers); ok {
			pick := picker.Pick(id)
			pick.Featured = slices.ContainsFunc(m.onboarding.catalog.featured, func(row dialog.ProviderChoice) bool { return row.ID == id })
			method, source := onboardingMethod(pc), pc.APIKeySource()
			if pc.OAuthToken != nil {
				pick.Found, source = true, "configured"
			} else if pick.Found && id == "copilot" && !configured {
				method, source = "oauth", "local"
				localToken = true
			}
			tracker.Chosen(id, method, source, pick)
		}
	}
	switch p.ID {
	case catwalk.InferenceProviderBedrock, catwalk.InferenceProviderBedrockEurope, catwalk.InferenceProviderVertexAI, catwalk.InferenceProviderAzure:
		d, cmd := dialog.NewCloudSetup(m.com, p)
		m.dialog.OpenDialog(d)
		return cmd
	case catwalk.InferenceProviderCopilot:
		if !configured {
			m.com.Onboarding.Step("token import")
			m.connecting(p)
			return func() tea.Msg {
				return providerLoginMsg{provider: p, ready: ws.ImportCopilot(), localToken: localToken}
			}
		}
	case "hyper":
		if pc.OAuthToken != nil && pc.OAuthToken.IsExpired() {
			m.com.Onboarding.Step("token refresh")
			m.connecting(p)
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				return providerLoginMsg{provider: p, ready: ws.RefreshOAuthToken(ctx, config.ScopeGlobal, id) == nil}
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
		m.com.Onboarding.Step("auth method")
		m.dialog.OpenDialog(dialog.NewAuthMethod(m.com, true, p, choice, config.SelectedModelTypeLarge))
		return nil
	}
	return m.openAuthenticationDialog(p, choice, config.SelectedModelTypeLarge)
}

type providerLoginMsg struct {
	provider   catwalk.Provider
	ready      bool
	localToken bool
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
	if msg.provider.ID == "hyper" {
		m.com.Onboarding.Failed("token refresh", "unavailable", true)
	} else if msg.localToken {
		m.com.Onboarding.Failed("token import", "unavailable", true)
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
		m.com.Onboarding.Failed("model resolution", "provider unavailable", true)
		m.com.Onboarding.Step("provider list")
		m.backToProviders().SetError("Couldn’t load the provider. Try again.")
		return nil
	}
	if selected.Model == "" {
		selected = m.onboarding.large
	}
	// The chooser captured Hyper's catalog before sign-in.
	if p.ID == "hyper" && pc.HyperDefaultModelID != nil {
		p.DefaultLargeModelID = *pc.HyperDefaultModelID
	}
	model, count := onboardingModel(p, pc.UsableModels(), selected)
	switch {
	case count == 0:
		m.com.Onboarding.Failed("model resolution", "no models", true)
		m.com.Onboarding.Step("provider list")
		m.backToProviders().SetError("No models available for " + cmp.Or(p.Name, string(p.ID)) + ". Try again.")
		return nil
	case count > 1:
		m.com.Onboarding.Step("model selection")
		m.backToProviders()
		m.dialog.OpenDialog(dialog.NewProviderModels(m.com, p))
		return nil
	}
	// Keep the last step visible until the prompt is ready. Popping it
	// here would expose the provider list while the agent starts.
	m.com.Onboarding.Step("agent startup")
	m.connecting(p)
	ws, small := m.com.Workspace, m.onboarding.small
	return func() tea.Msg {
		if err := saveProviderModels(ws, model, small); err != nil {
			return providerStartedMsg{id: model.Provider, err: err, saveFailed: true}
		}
		ctx := context.Background()
		if ws.AgentIsReady() {
			return providerStartedMsg{id: model.Provider, err: ws.UpdateAgentModel(ctx)}
		}
		return providerStartedMsg{id: model.Provider, err: ws.InitCoderAgent(ctx)}
	}
}

type providerStartedMsg struct {
	id         string
	err        error
	saveFailed bool
}

func saveProviderModels(ws workspace.Workspace, large, small config.SelectedModel) error {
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
	return nil
}

func (m *UI) providerStarted(msg providerStartedMsg) tea.Cmd {
	if m.state != uiOnboarding {
		return nil
	}
	m.onboarding.busy = false
	picker := m.backToProviders()
	if msg.err != nil {
		if msg.saveFailed {
			m.com.Onboarding.Failed("model save", "write", true)
		} else {
			m.com.Onboarding.Failed("agent startup", "unavailable", true)
		}
		m.com.Onboarding.Step("provider list")
		slog.Warn("Failed to start provider", "provider", msg.id, "error", msg.err)
		if picker != nil {
			picker.SetError("Couldn’t start the selected provider. Try again.")
		}
		return nil
	}
	m.dialog.CloseDialog(dialog.ProvidersID)
	m.com.Onboarding.Completed("picker")
	m.onboarding.catalog = providerCatalog{}
	// The first prompt can arrive before the post-setup refresh. Drop
	// the model inferred from the environment on the previous screen.
	if m.agentModel.ModelCfg.Provider != msg.id {
		m.agentModel = workspace.AgentModel{}
		m.agentReady = false
	}
	m.setState(uiLanding, uiFocusEditor)
	m.applyThemeForProvider(msg.id)
	m.invalidateBusyCaches()
	return tea.Batch(m.dispatchBusyRefresh(), m.fetchUsage(), m.textarea.Focus())
}
