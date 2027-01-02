package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
)

// newOAuthHandler builds the OAuth handler shared by the HTTP and SSE
// transports. The Manager registers it once the transport exists. To ask for
// more scopes, it uses the client of the login that lacks them: not every
// server that has one hands out another.
func newOAuthHandler(ctx context.Context, cfg *config.ConfigStore, name, url string, m config.MCPConfig, resolver config.VariableResolver, moreScopes bool) (*mcpoauth.Handler, error) {
	preregistered, err := preregisteredClient(m, resolver)
	if err != nil {
		return nil, err
	}
	if login := m.OAuthToken; moreScopes && preregistered == nil && hasUsableToken(login) && login.Client != nil && login.Client.Issuer != "" {
		preregistered = login.Client
	}
	// Trim the trailing slash for PRM discovery compatibility.
	h, err := mcpoauth.NewHandler(name, strings.TrimSuffix(url, "/"), m.OAuthToken, preregistered, configTokenStore{cfg, name}, mcpoauth.IsInteractive(ctx), m.OAuthCallbackPort)
	if err != nil {
		return nil, fmt.Errorf("failed to create OAuth handler for mcp %q: %w", name, err)
	}
	return h, nil
}

// preregisteredClient resolves the configured OAuth client, which servers
// without dynamic client registration (GitHub, Slack) require. Credentials
// go through the shell like other config values so $VAR and $(cmd) work.
func preregisteredClient(m config.MCPConfig, resolver config.VariableResolver) (*oauth.OAuthClient, error) {
	if strings.TrimSpace(m.OAuthClientID) == "" {
		return nil, nil
	}
	clientID, err := resolver.ResolveValue(m.OAuthClientID)
	if err != nil {
		return nil, fmt.Errorf("oauth_client_id: %w", err)
	}
	clientSecret, err := resolver.ResolveValue(m.OAuthClientSecret)
	if err != nil {
		return nil, fmt.Errorf("oauth_client_secret: %w", err)
	}
	return &oauth.OAuthClient{
		ClientID:     strings.TrimSpace(clientID),
		ClientSecret: strings.TrimSpace(clientSecret),
	}, nil
}

// configTokenStore persists an MCP server's OAuth token in global config.
type configTokenStore struct {
	cfg  *config.ConfigStore
	name string
}

func (s configTokenStore) Save(tok *oauth.Token) {
	if err := s.cfg.SetConfigField(config.ScopeGlobal, config.MCPPath(s.name, "oauth_token"), tok); err != nil {
		slog.Warn("Failed to persist MCP OAuth token", "name", s.name, "error", err)
		return
	}
	slog.Info("Persisted MCP OAuth token", "name", s.name)
}

func (s configTokenStore) SaveRefreshed(old, refreshed *oauth.Token) {
	if err := s.cfg.SaveRefreshedMCPToken(s.name, old, refreshed); err != nil {
		slog.Warn("Failed to persist refreshed MCP OAuth token", "name", s.name, "error", err)
	}
}

func (s configTokenStore) Remove(rejected *oauth.Token, reason error) *oauth.Token {
	newer, err := s.cfg.RemoveRejectedMCPToken(s.name, rejected)
	switch {
	case err != nil:
		slog.Warn("Failed to remove rejected MCP OAuth token", "name", s.name, "error", err)
	case newer != nil:
		slog.Info("Keeping the MCP OAuth token another session saved", "name", s.name, "reason", reason)
	default:
		slog.Info("Removed rejected MCP OAuth token; re-authorization required", "name", s.name, "reason", reason)
	}
	return newer
}
