package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
)

// newOAuthHandler builds the OAuth handler shared by the HTTP and SSE
// transports. The Manager registers it once the transport exists.
func newOAuthHandler(ctx context.Context, cfg *config.ConfigStore, name, serverURL string, m config.MCPConfig, resolver config.VariableResolver) (*mcpoauth.Handler, error) {
	preregistered, err := preregisteredClient(m, resolver)
	if err != nil {
		return nil, err
	}
	// Trim the trailing slash for PRM discovery compatibility.
	h, err := mcpoauth.NewHandler(name, strings.TrimSuffix(serverURL, "/"), m.OAuthToken, preregistered, configTokenStore{cfg, name, serverAddress(serverURL)}, mcpoauth.IsInteractive(ctx), m.OAuthCallbackPort)
	if err != nil {
		return nil, fmt.Errorf("failed to create OAuth handler for mcp %q: %w", name, err)
	}
	return h, nil
}

// serverAddress returns the address that tells the server at serverURL from
// others of its name. It leaves out what can be secret: the query and a
// password.
func serverAddress(serverURL string) string {
	u, err := url.Parse(serverURL)
	if err != nil {
		return serverURL
	}
	return u.Scheme + "://" + strings.ToLower(u.Host) + strings.TrimSuffix(u.EscapedPath(), "/")
}

// ownToken returns the OAuth token saved for the server m, and its store. The
// one in m can be for a server of the same name in another project.
func (mgr *Manager) ownToken(name string, m config.MCPConfig) (*oauth.Token, configTokenStore) {
	store := configTokenStore{cfg: mgr.cfg, name: name}
	if !m.OAuth {
		return nil, store
	}
	serverURL, err := m.ResolvedURL(mgr.cfg.Resolver())
	if err != nil {
		// Connecting fails on this as well, before anything is sent.
		return m.OAuthToken, store
	}
	store.address = serverAddress(serverURL)
	return mgr.cfg.MCPToken(name, store.address), store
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

// configTokenStore persists the OAuth token of an MCP server at an address in
// global config.
type configTokenStore struct {
	cfg     *config.ConfigStore
	name    string
	address string
}

func (s configTokenStore) Save(tok *oauth.Token) {
	tok.ServerURL = s.address
	if err := s.cfg.SaveMCPToken(s.name, tok); err != nil {
		slog.Warn("Failed to persist MCP OAuth token", "name", s.name, "error", err)
		return
	}
	slog.Info("Persisted MCP OAuth token", "name", s.name)
}

func (s configTokenStore) Remove(rejected *oauth.Token, reason error) *oauth.Token {
	newer, err := s.cfg.RemoveRejectedMCPToken(s.name, s.address, rejected)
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
