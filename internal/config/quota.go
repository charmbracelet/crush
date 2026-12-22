package config

import (
	"context"
	"errors"
	"fmt"
	"time"

	hyperp "github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/usage"
)

// ErrNoUsageEndpoint reports a provider that is unknown, disabled, or declares no usage endpoint.
var ErrNoUsageEndpoint = errors.New("provider declares no usage endpoint")

// providerBearer returns the provider's config and its OAuth token, renewed if expired, or else its resolved API key.
func (s *ConfigStore) providerBearer(ctx context.Context, providerID string) (pc ProviderConfig, bearer string, refreshed bool, err error) {
	pc, ok := s.Config().Providers.Get(providerID)
	if !ok {
		return pc, "", false, fmt.Errorf("provider %s is not configured", providerID)
	}
	refreshCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	token := s.freshOAuthToken(refreshCtx, ScopeGlobal, providerID)
	cancel()
	if refreshed = token != pc.OAuthToken; refreshed {
		if fresh, ok := s.Config().Providers.Get(providerID); ok {
			pc = fresh
		}
	}
	if token != nil && token.AccessToken != "" {
		return pc, token.AccessToken, refreshed, nil
	}
	if bearer, err = s.Resolver().ResolveValue(pc.APIKey); err != nil {
		return pc, "", refreshed, fmt.Errorf("resolving provider %s credential: %w", providerID, err)
	}
	return pc, bearer, refreshed, nil
}

// ProviderUsage reads the provider's quota with the real credential; refreshed reports a renewed login.
func (s *ConfigStore) ProviderUsage(ctx context.Context, providerID string) (meters []usage.Meter, refreshed bool, err error) {
	if pc, ok := s.Config().Providers.Get(providerID); !ok || pc.Disable || pc.Usage == nil {
		return nil, false, fmt.Errorf("%w: %s", ErrNoUsageEndpoint, providerID)
	}
	pc, bearer, refreshed, err := s.providerBearer(ctx, providerID)
	if err != nil {
		return nil, refreshed, err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	meters, err = usage.Fetch(fetchCtx, pc.Usage, bearer, pc.ExtraHeaders)
	return meters, refreshed, err
}

// HyperCredits fetches the hypercredit balance; ok is false without a Hyper credential.
func (s *ConfigStore) HyperCredits(ctx context.Context) (credits *int, ok, refreshed bool, err error) {
	_, bearer, refreshed, err := s.providerBearer(ctx, hyperp.Name)
	if err != nil || bearer == "" {
		return nil, false, refreshed, nil
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	credits, err = hyperp.FetchCredits(fetchCtx, bearer)
	return credits, err == nil, refreshed, err
}
