package dialog

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth/hyper"
	"github.com/charmbracelet/crush/internal/ui/common"
)

func NewOAuthHyper(
	com *common.Common,
	isOnboarding bool,
	provider catwalk.Provider,
	model config.SelectedModel,
	modelType config.SelectedModelType,
) (*OAuth, tea.Cmd) {
	return newOAuth(com, isOnboarding, provider, model, modelType, &OAuthHyper{})
}

type OAuthHyper struct{}

var _ OAuthProvider = (*OAuthHyper)(nil)

func (m *OAuthHyper) name() string {
	return "Hyper"
}

func (m *OAuthHyper) initiateAuth(ctx context.Context) tea.Msg {
	minimumWait := 750 * time.Millisecond
	startTime := time.Now()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	authResp, err := hyper.InitiateDeviceAuth(ctx)

	ellapsed := time.Since(startTime)
	if ellapsed < minimumWait {
		time.Sleep(minimumWait - ellapsed)
	}

	if err != nil {
		return ActionOAuthErrored{fmt.Errorf("failed to initiate device auth: %w", err)}
	}

	return ActionInitiateOAuth{
		DeviceCode:      authResp.DeviceCode,
		UserCode:        authResp.UserCode,
		ExpiresIn:       authResp.ExpiresIn,
		VerificationURL: authResp.VerificationURL,
	}
}

// oauthExchange separates device approval from the access token request.
type oauthExchange func(context.Context) tea.Msg

func (m *OAuthHyper) startPolling(ctx context.Context, deviceCode string, expiresIn int) tea.Msg {
	refreshToken, err := hyper.PollForToken(ctx, deviceCode, expiresIn)
	if err != nil {
		return ActionOAuthErrored{err}
	}
	return oauthExchange(func(ctx context.Context) tea.Msg {
		return exchangeHyperToken(ctx, refreshToken)
	})
}

func exchangeHyperToken(ctx context.Context, refreshToken string) tea.Msg {
	token, err := hyper.ExchangeToken(ctx, refreshToken)
	if err != nil {
		return ActionOAuthErrored{fmt.Errorf("token exchange failed: %w", err)}
	}

	introspect, err := hyper.IntrospectToken(ctx, token.AccessToken)
	if err != nil {
		return ActionOAuthErrored{fmt.Errorf("token introspection failed: %w", err)}
	}
	if !introspect.Active {
		return ActionOAuthErrored{fmt.Errorf("access token is not active")}
	}

	return ActionCompleteOAuth{token}
}

// supportsCodeEntry reports whether the provider's flow can finish with
// a pasted code. Only the Grok browser flow offers the manual fallback.
func (m *OAuthHyper) supportsCodeEntry() bool {
	return false
}

// submitCode is unreachable for providers without code entry.
func (m *OAuthHyper) submitCode(context.Context, string) tea.Msg {
	return nil
}
