package dialog

import (
	"context"
	"errors"
	"net"

	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/oauth"
)

var errBrowserOpen = errors.New("failed to open browser")

// Flow reports the initial grant type until the provider returns the
// actual prompt. A browser flow can fall back to device authorization.
func (m *OAuth) Flow() string {
	if m.deviceFlow() {
		return oauth.AuthFlowDevice
	}
	if m.State == OAuthStateInitializing {
		switch p := m.oAuthProvider.(type) {
		case *OAuthHyper, *OAuthCopilot:
			return oauth.AuthFlowDevice
		case *OAuthGeneric:
			if p.spec.FlowMode() == oauth.AuthFlowDevice {
				return oauth.AuthFlowDevice
			}
		}
	}
	return oauth.AuthFlowBrowser
}

func (m *OAuth) onboardingMetrics() *event.Onboarding {
	if !m.isOnboarding {
		return nil
	}
	return m.com.Onboarding
}

// Only classify protocol codes and typed errors. Browser callbacks and
// provider diagnostics may contain credentials, URLs, or account details.
func (m *OAuth) recordOAuthError(err error) {
	metrics := m.onboardingMetrics()
	if metrics == nil {
		return
	}
	operation, reason := "oauth authorization", "unknown"
	grant, grantError := errors.AsType[*oauth.AuthorizationError](err)
	exchange, exchangeError := errors.AsType[*oauth.TokenExchangeError](err)
	var code string
	switch {
	case grantError:
		code = grant.Code
	case exchangeError:
		code = exchange.ErrorCode()
	}
	switch {
	case m.State == OAuthStateInitializing:
		operation = "oauth initialization"
	case errors.Is(err, errBrowserOpen):
		operation, reason = "oauth browser", "browser"
		metrics.OAuth("browser failed")
	case code == "access_denied" || code == "authorization_declined":
		reason = "denied"
		metrics.OAuth("denied")
	case code == "expired_token":
		reason = "expired"
		metrics.OAuth("expired")
	case exchangeError || m.grantReceived:
		operation, reason = "oauth exchange", "exchange"
		metrics.OAuth("exchange failed")
	}
	if e, ok := errors.AsType[net.Error](err); ok && reason != "browser" {
		if e.Timeout() || errors.Is(err, context.DeadlineExceeded) {
			reason = "timeout"
		} else {
			reason = "network"
		}
	}
	metrics.Failed(operation, reason, true)
}
