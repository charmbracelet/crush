package config

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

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

// otherMCPTokenPath returns the config path of the OAuth token of an MCP server
// at address if the server's own entry has the one for another address. Two
// projects can have servers of the same name.
func otherMCPTokenPath(name, address string) string {
	return "mcp_logins." + gjson.Escape(name) + "." + gjson.Escape(address)
}

// mcpTokenPath returns the config path where data has the OAuth token of an MCP
// server at address, or where it is to be saved. A token without an address,
// saved before Crush kept it, can be for any server of the name, so it is
// neither used nor overwritten.
func mcpTokenPath(data []byte, name, address string) string {
	entry, other := MCPPath(name, "oauth_token"), otherMCPTokenPath(name, address)
	saved := gjson.GetBytes(data, entry)
	if saved.Get("server_url").String() == address || !saved.Exists() && !gjson.GetBytes(data, other).Exists() {
		return entry
	}
	return other
}

// MCPToken returns the saved OAuth token of a server at address, or nil.
func (s *ConfigStore) MCPToken(name, address string) *oauth.Token {
	tok := s.Config().MCP[name].OAuthToken
	if tok != nil && tok.ServerURL == address {
		return tok
	}
	data, _ := fsext.ReadFile(s.globalDataPath)
	other := gjson.GetBytes(data, otherMCPTokenPath(name, address))
	if !other.Exists() {
		return nil
	}
	tok = new(oauth.Token)
	if err := json.Unmarshal([]byte(other.Raw), tok); err != nil {
		slog.Warn("Failed to read saved MCP OAuth token", "name", name, "error", err)
		return nil
	}
	return tok
}

// SaveMCPToken saves the OAuth token of a server at tok.ServerURL.
func (s *ConfigStore) SaveMCPToken(name string, tok *oauth.Token) error {
	return s.editMCPTokens(func(data []byte) ([]byte, error) {
		return sjson.SetBytes(data, mcpTokenPath(data, name, tok.ServerURL), tok)
	})
}

// RemoveRejectedMCPToken deletes the saved OAuth token of a server at address
// if it is still rejected. A different token was saved by another process, so
// it is kept and returned.
func (s *ConfigStore) RemoveRejectedMCPToken(name, address string, rejected *oauth.Token) (*oauth.Token, error) {
	var saved *oauth.Token
	err := s.editMCPTokens(func(data []byte) ([]byte, error) {
		key := mcpTokenPath(data, name, address)
		field := gjson.GetBytes(data, key)
		if !field.Exists() {
			return data, nil
		}
		if err := json.Unmarshal([]byte(field.Raw), &saved); err != nil {
			return nil, fmt.Errorf("read saved token of mcp %q: %w", name, err)
		}
		if !sameCredential(saved, rejected) {
			return data, nil
		}
		saved = nil
		return sjson.DeleteBytes(data, key)
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// editMCPTokens changes the global data config, which has the OAuth tokens.
func (s *ConfigStore) editMCPTokens(edit func(data []byte) ([]byte, error)) error {
	if err := s.atomicWrite(ScopeGlobal, edit); err != nil {
		return err
	}
	if err := s.autoReload(context.Background()); err != nil {
		slog.Warn("Config file updated but failed to reload in-memory state", "error", err)
	}
	return nil
}
