package dialog

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth/grok"
	"github.com/charmbracelet/crush/internal/ui/common"
)

// NewOAuthGrok creates an OAuth dialog for signing in with a Grok
// account. The sign-in starts with the ChatGPT-style browser flow; when
// the user declines that permission (or the loopback callback is out of
// reach), it falls back to the device flow, showing a code the user
// enters on accounts.x.ai.
func NewOAuthGrok(
	com *common.Common,
	isOnboarding bool,
	provider catwalk.Provider,
	model config.SelectedModel,
	modelType config.SelectedModelType,
) (*OAuth, tea.Cmd) {
	return newOAuth(com, isOnboarding, provider, model, modelType, &OAuthGrok{})
}

type OAuthGrok struct {
	flow *grok.BrowserFlow
}

var _ OAuthProvider = (*OAuthGrok)(nil)

func (m *OAuthGrok) name() string {
	return "Grok"
}

func (m *OAuthGrok) initiateAuth(ctx context.Context) tea.Msg {
	flow, err := grok.StartBrowserFlow()
	if err == nil {
		m.flow = flow
		context.AfterFunc(ctx, flow.Close)

		return ActionInitiateOAuth{
			VerificationURL: flow.StartURL(),
		}
	}

	// The loopback callback listener could not start (port unavailable,
	// remote machine): go straight to the device flow, where the user
	// opens the verification page and enters the code themselves.
	deviceCode, deviceErr := grok.RequestDeviceCode(ctx)
	if deviceErr != nil {
		return ActionOAuthErrored{Error: fmt.Errorf("failed to start browser auth: %w (device auth: %v)", err, deviceErr)}
	}
	return deviceCodeInitiate(deviceCode)
}

func (m *OAuthGrok) startPolling(ctx context.Context, deviceCode string, expiresIn int) tea.Msg {
	if deviceCode != "" {
		token, err := grok.PollForToken(ctx, deviceCode, expiresIn)
		if err != nil {
			return ActionOAuthErrored{Error: err}
		}
		return ActionCompleteOAuth{Token: token}
	}

	token, err := m.flow.Wait(ctx)
	if err == nil {
		return ActionCompleteOAuth{Token: token}
	}

	// The browser permission was declined (or the callback never
	// arrived): offer the device flow instead, whose code the user
	// enters on accounts.x.ai to finish signing in.
	device, deviceErr := grok.RequestDeviceCode(ctx)
	if deviceErr != nil {
		return ActionOAuthErrored{Error: err}
	}
	return oauthDeviceFallback{err: err, device: deviceCodeInitiate(device)}
}

// oauthDeviceFallback retains the reason for leaving the browser flow
// when a device grant can still recover the sign-in.
type oauthDeviceFallback struct {
	err    error
	device ActionInitiateOAuth
}

func (m *OAuthGrok) supportsCodeEntry() bool {
	return true
}

func (m *OAuthGrok) submitCode(ctx context.Context, input string) tea.Msg {
	if m.flow == nil {
		return ActionOAuthErrored{Error: fmt.Errorf("no browser flow in progress")}
	}
	token, err := m.flow.CompleteWithCode(ctx, input)
	if err != nil {
		return ActionOAuthErrored{Error: err}
	}
	return ActionCompleteOAuth{Token: token}
}

// deviceCodeInitiate turns a device authorization into the message that
// moves the dialog to its code-display state.
func deviceCodeInitiate(deviceCode *grok.DeviceCode) ActionInitiateOAuth {
	return ActionInitiateOAuth{
		DeviceCode:      deviceCode.DeviceCode,
		UserCode:        deviceCode.UserCode,
		VerificationURL: deviceCode.VerificationURI,
		ExpiresIn:       deviceCode.ExpiresIn,
		Interval:        deviceCode.Interval,
	}
}
