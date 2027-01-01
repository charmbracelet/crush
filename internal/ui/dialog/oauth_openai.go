package dialog

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth/openai"
	"github.com/charmbracelet/crush/internal/ui/common"
)

// NewOAuthOpenAI creates an OAuth dialog for signing in with a ChatGPT
// account. Unlike the device-flow providers, the browser flow has no code
// to paste: the user authorizes in the browser and the loopback callback
// delivers the result.
func NewOAuthOpenAI(
	com *common.Common,
	isOnboarding bool,
	provider catwalk.Provider,
	model config.SelectedModel,
	modelType config.SelectedModelType,
) (*OAuth, tea.Cmd) {
	return newOAuth(com, isOnboarding, provider, model, modelType, &OAuthOpenAI{})
}

type OAuthOpenAI struct {
	oauthAPIKey
	flow *openai.BrowserFlow
}

var _ OAuthProvider = (*OAuthOpenAI)(nil)

func (m *OAuthOpenAI) name() string {
	return "ChatGPT"
}

func (m *OAuthOpenAI) initiateAuth(ctx context.Context) tea.Msg {
	flow, err := openai.StartBrowserFlow()
	if err != nil {
		return ActionOAuthErrored{Error: fmt.Errorf("failed to start browser auth: %w", err)}
	}
	m.flow = flow
	context.AfterFunc(ctx, flow.Close)

	return ActionInitiateOAuth{
		VerificationURL: flow.StartURL(),
	}
}

func (m *OAuthOpenAI) startPolling(ctx context.Context, _ string, _ int) tea.Msg {
	token, err := m.flow.Wait(ctx)
	if err != nil {
		return ActionOAuthErrored{Error: err}
	}
	return ActionCompleteOAuth{Token: token}
}

// supportsCodeEntry reports whether the provider's flow can finish with
// a pasted code. Only the Grok browser flow offers the manual fallback.
func (m *OAuthOpenAI) supportsCodeEntry() bool {
	return false
}

// submitCode is unreachable for providers without code entry.
func (m *OAuthOpenAI) submitCode(context.Context, string) tea.Msg {
	return nil
}
