package dialog

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/oauth/generic"
	"github.com/charmbracelet/crush/internal/ui/common"
)

// NewOAuthGeneric creates an OAuth dialog for a provider whose flow is
// declared in config, which is how a provider shipped by a plugin signs in.
// The declared mode chooses the grant: a browser flow whose loopback
// callback can fall back to the device flow, or the device flow alone.
func NewOAuthGeneric(
	com *common.Common,
	isOnboarding bool,
	provider catwalk.Provider,
	model config.SelectedModel,
	modelType config.SelectedModelType,
	auth *oauth.AuthSpec,
) (*OAuth, tea.Cmd) {
	return newOAuth(com, isOnboarding, provider, model, modelType, newOAuthGeneric(auth, provider.Name))
}

// OAuthGeneric drives a spec-declared flow through the shared OAuth dialog.
type OAuthGeneric struct {
	oauthAPIKey
	spec    *oauth.AuthSpec
	display string
	flow    generic.Flow
}

var _ OAuthProvider = (*OAuthGeneric)(nil)

func newOAuthGeneric(spec *oauth.AuthSpec, display string) *OAuthGeneric {
	return &OAuthGeneric{spec: spec, display: display}
}

func (m *OAuthGeneric) name() string {
	if m.display != "" {
		return m.display
	}
	return "the provider"
}

// initiateAuth starts the grant the spec selects; generic owns the fallback.
func (m *OAuthGeneric) initiateAuth(ctx context.Context) tea.Msg {
	startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	flow, prompt, err := generic.StartFlow(startCtx, m.spec, m.name())
	if err != nil {
		return ActionOAuthErrored{Error: err}
	}
	m.flow = flow
	// A flow outliving its dialog would keep serving its callback port.
	context.AfterFunc(ctx, flow.Close)
	return ActionInitiateOAuth{
		DeviceCode:      prompt.DeviceCode,
		UserCode:        prompt.UserCode,
		VerificationURL: prompt.URL,
		ExpiresIn:       prompt.ExpiresIn,
		Interval:        prompt.Interval,
	}
}

func (m *OAuthGeneric) startPolling(ctx context.Context, _ string, _ int) tea.Msg {
	token, err := m.flow.Wait(ctx)
	if err != nil {
		return ActionOAuthErrored{Error: err}
	}
	return ActionCompleteOAuth{Token: token}
}

func (m *OAuthGeneric) supportsCodeEntry() bool {
	// The paste fallback belongs to the browser flow: a device spec has a
	// code to enter on the provider's page, not one to paste back.
	return m.spec.FlowMode() != oauth.AuthFlowDevice
}

func (m *OAuthGeneric) submitCode(ctx context.Context, input string) tea.Msg {
	completer, ok := m.flow.(generic.CodeCompleter)
	if !ok {
		return ActionOAuthErrored{Error: errors.New("this sign-in has no code to paste")}
	}
	token, err := completer.CompleteWithCode(ctx, input)
	if err != nil {
		return ActionOAuthErrored{Error: err}
	}
	return ActionCompleteOAuth{Token: token}
}
