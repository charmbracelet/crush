package config

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// pruneLeftoverMCPs drops entries holding only state Crush saved for a server
// that is no longer configured. Call it once every config file is merged.
func (c *Config) pruneLeftoverMCPs() {
	maps.DeleteFunc(c.MCP, func(_ string, m MCPConfig) bool {
		m.OAuthToken, m.Disabled = nil, false
		return reflect.ValueOf(m).IsZero()
	})
}

// SetMCPServerDisabledConfig persists the disabled flag of a single MCP
// server in the given scope's config file. It does not touch the running
// client; callers coordinate the runtime state separately. It fails when
// the server is not configured, so a typo can never create an empty
// config entry carrying only the disabled flag.
func (s *ConfigStore) SetMCPServerDisabledConfig(scope Scope, name string, disabled bool) error {
	if _, ok := s.Config().MCP[name]; !ok {
		return fmt.Errorf("mcp %q is not configured", name)
	}
	return s.update(scope, func(c *Config) map[string]any {
		m := c.MCP[name]
		m.Disabled = disabled
		c.MCP[name] = m
		return map[string]any{MCPPath(name, "disabled"): disabled}
	})
}

// savedMCPToken returns the token in a config file, or nil if there is none.
// Only the client may be left of a login that was rejected.
func savedMCPToken(data []byte, name string) (*oauth.Token, error) {
	field := gjson.GetBytes(data, MCPPath(name, "oauth_token"))
	if !field.Exists() {
		return nil, nil
	}
	var saved *oauth.Token
	if err := json.Unmarshal([]byte(field.Raw), &saved); err != nil {
		return nil, fmt.Errorf("read saved token of mcp %q: %w", name, err)
	}
	if saved == nil || saved.AccessToken == "" {
		return nil, nil
	}
	return saved, nil
}

// SaveRefreshedMCPToken saves a token that was refreshed from old, unless
// another login was saved since.
func (s *ConfigStore) SaveRefreshedMCPToken(name string, old, refreshed *oauth.Token) error {
	key := MCPPath(name, "oauth_token")
	err := s.atomicWrite(ScopeGlobal, func(data []byte) ([]byte, error) {
		saved, err := savedMCPToken(data, name)
		if err != nil || saved != nil && !sameCredential(saved, old) {
			return data, err
		}
		return sjson.SetBytes(data, key, refreshed)
	})
	if err != nil {
		return err
	}
	if err := s.autoReload(context.Background()); err != nil {
		slog.Warn("Config file updated but failed to reload in-memory state", "error", err)
	}
	return nil
}

// RemoveRejectedMCPToken deletes a server's saved OAuth token if it is still
// rejected. A different token was saved by another process, so it is kept and
// returned.
func (s *ConfigStore) RemoveRejectedMCPToken(name string, rejected *oauth.Token) (*oauth.Token, error) {
	key := MCPPath(name, "oauth_token")
	var saved *oauth.Token
	err := s.atomicWrite(ScopeGlobal, func(data []byte) (_ []byte, err error) {
		saved, err = savedMCPToken(data, name)
		if err != nil || saved == nil || !sameCredential(saved, rejected) {
			return data, err
		}
		client := saved.Client
		saved = nil
		data, err = sjson.DeleteBytes(data, key)
		if err != nil || client == nil || client.Issuer == "" || s.Config().MCP[name].OAuthClientID == "" {
			return data, err
		}
		// The next sign-in must not take a configured client elsewhere.
		return sjson.SetBytes(data, key+".client", oauth.OAuthClient{ClientID: client.ClientID, Issuer: client.Issuer})
	})
	if err != nil {
		return nil, err
	}
	if err := s.autoReload(context.Background()); err != nil {
		slog.Warn("Config file updated but failed to reload in-memory state", "error", err)
	}
	return saved, nil
}
