package dialog

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth/copilot"
	"github.com/charmbracelet/crush/internal/ui/common"
)

func NewOAuthCopilot(
	com *common.Common,
	isOnboarding bool,
	provider catwalk.Provider,
	model config.SelectedModel,
	modelType config.SelectedModelType,
) (*OAuth, tea.Cmd) {
	return newOAuth(com, isOnboarding, provider, model, modelType, &OAuthCopilot{})
}

type OAuthCopilot struct {
	oauthAPIKey
	deviceCode *copilot.DeviceCode
}

var _ OAuthProvider = (*OAuthCopilot)(nil)

func (m *OAuthCopilot) name() string {
	return "GitHub Copilot"
}

func (m *OAuthCopilot) initiateAuth(ctx context.Context) tea.Msg {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	deviceCode, err := copilot.RequestDeviceCode(ctx)
	if err != nil {
		return ActionOAuthErrored{Error: fmt.Errorf("failed to initiate device auth: %w", err)}
	}

	m.deviceCode = deviceCode

	return ActionInitiateOAuth{
		DeviceCode:      deviceCode.DeviceCode,
		UserCode:        deviceCode.UserCode,
		VerificationURL: deviceCode.VerificationURI,
		ExpiresIn:       deviceCode.ExpiresIn,
		Interval:        deviceCode.Interval,
	}
}

func (m *OAuthCopilot) startPolling(ctx context.Context, _ string, _ int) tea.Msg {
	token, err := copilot.PollForToken(ctx, m.deviceCode)
	if err != nil {
		return ActionOAuthErrored{Error: err}
	}
	return ActionCompleteOAuth{Token: token}
}

// supportsCodeEntry reports whether the provider's flow can finish with
// a pasted code. Only the Grok browser flow offers the manual fallback.
func (m *OAuthCopilot) supportsCodeEntry() bool {
	return false
}

// submitCode is unreachable for providers without code entry.
func (m *OAuthCopilot) submitCode(context.Context, string) tea.Msg {
	return nil
}
