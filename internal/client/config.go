package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/proto"
)

// SetConfigField sets a config key/value pair on the server.
func (c *Client) SetConfigField(ctx context.Context, id string, scope config.Scope, key string, value any) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/set", id), nil, jsonBody(struct {
		Scope config.Scope `json:"scope"`
		Key   string       `json:"key"`
		Value any          `json:"value"`
	}{Scope: scope, Key: key, Value: value}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set config field: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set config field: %w", err)
	}
	return nil
}

// RemoveConfigField removes a config key on the server.
func (c *Client) RemoveConfigField(ctx context.Context, id string, scope config.Scope, key string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/remove", id), nil, jsonBody(struct {
		Scope config.Scope `json:"scope"`
		Key   string       `json:"key"`
	}{Scope: scope, Key: key}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to remove config field: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to remove config field: %w", err)
	}
	return nil
}

// SignOut removes a provider's stored credential, and extraFields beside
// it, on the server.
func (c *Client) SignOut(ctx context.Context, id string, scope config.Scope, providerID string, extraFields ...string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/sign-out", id), nil, jsonBody(proto.ConfigSignOutRequest{
		Scope:       scope,
		ProviderID:  providerID,
		ExtraFields: extraFields,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to sign out of %s: %w", providerID, err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to sign out of %s: %w", providerID, err)
	}
	return nil
}

// UpdatePreferredModel updates the preferred model on the server.
func (c *Client) UpdatePreferredModel(ctx context.Context, id string, scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/model", id), nil, jsonBody(struct {
		Scope     config.Scope             `json:"scope"`
		ModelType config.SelectedModelType `json:"model_type"`
		Model     config.SelectedModel     `json:"model"`
	}{Scope: scope, ModelType: modelType, Model: model}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to update preferred model: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to update preferred model: %w", err)
	}
	return nil
}

// SetCompactMode sets compact mode on the server.
func (c *Client) SetCompactMode(ctx context.Context, id string, scope config.Scope, enabled bool) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/compact", id), nil, jsonBody(struct {
		Scope   config.Scope `json:"scope"`
		Enabled bool         `json:"enabled"`
	}{Scope: scope, Enabled: enabled}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set compact mode: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set compact mode: %w", err)
	}
	return nil
}

// SetProviderAPIKey sets a provider API key on the server. The wire
// format tags the credential with an explicit Kind so the server can
// decode it back into the right Go type — JSON's `any` loses that
// information across the socket.
func (c *Client) SetProviderAPIKey(ctx context.Context, id string, scope config.Scope, providerID string, apiKey any) error {
	var (
		kind proto.APIKeyKind
		raw  json.RawMessage
	)
	switch v := apiKey.(type) {
	case string:
		kind = proto.APIKeyKindString
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("failed to marshal api key string: %w", err)
		}
		raw = b
	case *oauth.Token:
		if v == nil {
			return fmt.Errorf("oauth token is nil")
		}
		kind = proto.APIKeyKindOAuth
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("failed to marshal oauth token: %w", err)
		}
		raw = b
	default:
		return fmt.Errorf("unsupported api key type %T", apiKey)
	}

	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/provider-key", id), nil, jsonBody(proto.ConfigProviderKeyRequest{
		Scope:      scope,
		ProviderID: providerID,
		Kind:       kind,
		APIKey:     raw,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set provider API key: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set provider API key: %w", err)
	}
	return nil
}

// ImportCopilot attempts to import a GitHub Copilot token on the
// server and reports whether it succeeded. The token stays on the server.
func (c *Client) ImportCopilot(ctx context.Context, id string) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/import-copilot", id), nil, nil, nil)
	if err != nil {
		return false, fmt.Errorf("failed to import copilot: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to import copilot: %w", err)
	}
	var result proto.ImportCopilotResponse
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return false, fmt.Errorf("failed to decode import copilot response: %w", err)
	}
	return result.Success, nil
}

// RefreshOAuthToken refreshes an OAuth token for a provider on the
// server.
func (c *Client) RefreshOAuthToken(ctx context.Context, id string, scope config.Scope, providerID string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/config/refresh-oauth", id), nil, jsonBody(struct {
		Scope      config.Scope `json:"scope"`
		ProviderID string       `json:"provider_id"`
	}{Scope: scope, ProviderID: providerID}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to refresh OAuth token: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to refresh OAuth token: %w", err)
	}
	return nil
}

// ProjectNeedsInitialization checks if the project needs
// initialization.
func (c *Client) ProjectNeedsInitialization(ctx context.Context, id string) (bool, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/project/needs-init", id), nil, nil)
	if err != nil {
		return false, fmt.Errorf("failed to check project init: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return false, fmt.Errorf("failed to check project init: %w", err)
	}
	var result struct {
		NeedsInit bool `json:"needs_init"`
	}
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return false, fmt.Errorf("failed to decode project init response: %w", err)
	}
	return result.NeedsInit, nil
}

// MarkProjectInitialized marks the project as initialized on the
// server.
func (c *Client) MarkProjectInitialized(ctx context.Context, id string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/project/init", id), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to mark project initialized: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to mark project initialized: %w", err)
	}
	return nil
}

// GetInitializePrompt retrieves the initialization prompt from the
// server.
func (c *Client) GetInitializePrompt(ctx context.Context, id string) (string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/project/init-prompt", id), nil, nil)
	if err != nil {
		return "", fmt.Errorf("failed to get init prompt: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return "", fmt.Errorf("failed to get init prompt: %w", err)
	}
	var result struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode init prompt response: %w", err)
	}
	return result.Prompt, nil
}

// ListSkills retrieves the visible skills for a workspace.
func (c *Client) ListSkills(ctx context.Context, id string) ([]proto.SkillInfo, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/skills", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list skills: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list skills: %w", err)
	}
	var skills []proto.SkillInfo
	if err := json.NewDecoder(rsp.Body).Decode(&skills); err != nil {
		return nil, fmt.Errorf("failed to decode skills: %w", err)
	}
	return skills, nil
}

// ReadSkill reads a skill's content by ID from the server.
func (c *Client) ReadSkill(ctx context.Context, id, skillID string) (*proto.ReadSkillResponse, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/skills/read", id), nil, jsonBody(proto.ReadSkillRequest{
		SkillID: skillID,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to read skill: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to read skill: %w", err)
	}
	var result proto.ReadSkillResponse
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode skill response: %w", err)
	}
	return &result, nil
}

// ListCustomCommands retrieves the custom commands of a workspace. A server
// predating the route yields [ErrUnsupported].
func (c *Client) ListCustomCommands(ctx context.Context, id string) ([]proto.CustomCommand, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/commands", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list custom commands: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkRouteStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list custom commands: %w", err)
	}
	var commands []proto.CustomCommand
	if err := json.NewDecoder(rsp.Body).Decode(&commands); err != nil {
		return nil, fmt.Errorf("failed to decode custom commands: %w", err)
	}
	return commands, nil
}

// MCPResourceContents holds the contents of an MCP resource.
type MCPResourceContents struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mime_type,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     []byte `json:"blob,omitempty"`
}

// EnableDockerMCP enables the Docker MCP server on the workspace.
func (c *Client) EnableDockerMCP(ctx context.Context, id string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/docker/enable", id), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to enable docker MCP: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to enable docker MCP: %w", err)
	}
	return nil
}

// DisableDockerMCP disables the Docker MCP server on the workspace.
func (c *Client) DisableDockerMCP(ctx context.Context, id string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/docker/disable", id), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to disable docker MCP: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to disable docker MCP: %w", err)
	}
	return nil
}

// MCPServersDisabled returns the MCP servers disabled for the workspace's
// repository.
func (c *Client) MCPServersDisabled(ctx context.Context, id string) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/disabled", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get disabled MCP servers: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get disabled MCP servers: %w", err)
	}
	var servers []string
	if err := json.NewDecoder(rsp.Body).Decode(&servers); err != nil {
		return nil, fmt.Errorf("failed to decode disabled MCP servers: %w", err)
	}
	return servers, nil
}

// MCPServersEnabled returns the MCP servers with a repository-scoped
// enabled override for the workspace's repository.
func (c *Client) MCPServersEnabled(ctx context.Context, id string) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/enabled", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get enabled MCP servers: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get enabled MCP servers: %w", err)
	}
	var servers []string
	if err := json.NewDecoder(rsp.Body).Decode(&servers); err != nil {
		return nil, fmt.Errorf("failed to decode enabled MCP servers: %w", err)
	}
	return servers, nil
}

// SetMCPServerDisabled toggles a repository-scoped MCP override on the
// workspace.
func (c *Client) SetMCPServerDisabled(ctx context.Context, id, name string, disabled bool) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/disabled", id), nil, jsonBody(proto.MCPSetServerDisabledRequest{
		Name:     name,
		Disabled: disabled,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set disabled MCP server: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set disabled MCP server: %w", err)
	}
	return nil
}

// StartMCPServer starts a named MCP server on the workspace even when its
// config entry is disabled.
func (c *Client) StartMCPServer(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/start", id), nil, jsonBody(proto.MCPNameRequest{
		Name: name,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to start MCP server: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to start MCP server: %w", err)
	}
	return nil
}

// SetMCPServerConfigDisabled toggles an MCP server's disabled flag in the
// global config on the workspace's server.
func (c *Client) SetMCPServerConfigDisabled(ctx context.Context, id, name string, disabled bool) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/config-disabled", id), nil, jsonBody(proto.MCPSetServerDisabledRequest{
		Name:     name,
		Disabled: disabled,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set config-disabled MCP server: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set config-disabled MCP server: %w", err)
	}
	return nil
}

// RefreshMCPTools refreshes tools for a named MCP server.
func (c *Client) RefreshMCPTools(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/refresh-tools", id), nil, jsonBody(struct {
		Name string `json:"name"`
	}{Name: name}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to refresh MCP tools: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to refresh MCP tools: %w", err)
	}
	return nil
}

// ReadMCPResource reads a resource from a named MCP server.
func (c *Client) ReadMCPResource(ctx context.Context, id, name, uri string) ([]MCPResourceContents, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/read-resource", id), nil, jsonBody(struct {
		Name string `json:"name"`
		URI  string `json:"uri"`
	}{Name: name, URI: uri}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to read MCP resource: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to read MCP resource: %w", err)
	}
	var contents []MCPResourceContents
	if err := json.NewDecoder(rsp.Body).Decode(&contents); err != nil {
		return nil, fmt.Errorf("failed to decode MCP resource: %w", err)
	}
	return contents, nil
}

// ListMCPResources returns the resources of the workspace's MCP servers by
// server name. With a session, the servers clients added only for other
// sessions are left out.
func (c *Client) ListMCPResources(ctx context.Context, id, sessionID string) (map[string][]proto.MCPResource, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/resources", id), url.Values{"session_id": {sessionID}}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list MCP resources: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to list MCP resources: status code %d", rsp.StatusCode)
	}
	var resources map[string][]proto.MCPResource
	if err := json.NewDecoder(rsp.Body).Decode(&resources); err != nil {
		return nil, fmt.Errorf("failed to decode MCP resources: %w", err)
	}
	return resources, nil
}

func (c *Client) ListMCPPrompts(ctx context.Context, id string) ([]proto.MCPPrompt, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/prompts", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list MCP prompts: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list MCP prompts: %w", err)
	}
	var prompts []proto.MCPPrompt
	if err := json.NewDecoder(rsp.Body).Decode(&prompts); err != nil {
		return nil, fmt.Errorf("failed to decode MCP prompts: %w", err)
	}
	return prompts, nil
}

// ListSessionMCPPrompts is [Client.ListMCPPrompts] for one session: the
// prompts of MCP servers clients added only for other sessions are left
// out.
func (c *Client) ListSessionMCPPrompts(ctx context.Context, id, sessionID string) ([]proto.MCPPrompt, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/prompts", id), url.Values{"session_id": {sessionID}}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list MCP prompts: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to list MCP prompts: %w", err)
	}
	var prompts []proto.MCPPrompt
	if err := json.NewDecoder(rsp.Body).Decode(&prompts); err != nil {
		return nil, fmt.Errorf("failed to decode MCP prompts: %w", err)
	}
	return prompts, nil
}

// SetSessionMCP sets the MCP servers this client added for one session,
// keyed by the names it gave them, in place of the ones it set before.
// No servers release the session's.
func (c *Client) SetSessionMCP(ctx context.Context, id, sessionID string, servers map[string]config.MCPConfig) error {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/mcp", id, sessionID), url.Values{"client_id": {c.clientID}},
		jsonBody(proto.SessionMCPRequest{Servers: servers}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set the session's MCP servers: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkRouteStatus(rsp); err != nil {
		return fmt.Errorf("failed to set the session's MCP servers: %w", err)
	}
	return nil
}

// SetSessionContext sets what this client set for one session, in place of
// what it set before. The zero request clears it.
func (c *Client) SetSessionContext(ctx context.Context, id, sessionID string, req proto.SessionContextRequest) error {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/context", id, sessionID), url.Values{"client_id": {c.clientID}},
		jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set the session's context: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkRouteStatus(rsp); err != nil {
		return fmt.Errorf("failed to set the session's context: %w", err)
	}
	return nil
}

// GetMCPPrompt retrieves a prompt from a named MCP server.
func (c *Client) GetMCPPrompt(ctx context.Context, id, clientID, promptID string, args map[string]string) (string, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/get-prompt", id), nil, jsonBody(struct {
		ClientID string            `json:"client_id"`
		PromptID string            `json:"prompt_id"`
		Args     map[string]string `json:"args"`
	}{ClientID: clientID, PromptID: promptID, Args: args}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return "", fmt.Errorf("failed to get MCP prompt: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return "", fmt.Errorf("failed to get MCP prompt: %w", err)
	}
	var result struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode MCP prompt response: %w", err)
	}
	return result.Prompt, nil
}

// SkillsDisabled returns the skills disabled for the workspace's
// repository.
func (c *Client) SkillsDisabled(ctx context.Context, id string) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/skills/disabled", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get disabled skills: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get disabled skills: %w", err)
	}
	var names []string
	if err := json.NewDecoder(rsp.Body).Decode(&names); err != nil {
		return nil, fmt.Errorf("failed to decode disabled skills: %w", err)
	}
	return names, nil
}

// SkillsEnabled returns the skills with a repository-scoped enabled
// override for the workspace's repository.
func (c *Client) SkillsEnabled(ctx context.Context, id string) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/skills/enabled", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get enabled skills: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get enabled skills: %w", err)
	}
	var names []string
	if err := json.NewDecoder(rsp.Body).Decode(&names); err != nil {
		return nil, fmt.Errorf("failed to decode enabled skills: %w", err)
	}
	return names, nil
}

// SetSkillDisabled toggles a repository-scoped skill override on the
// workspace.
func (c *Client) SetSkillDisabled(ctx context.Context, id, name string, disabled bool) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/skills/disabled", id), nil, jsonBody(proto.SkillSetDisabledRequest{
		Name:     name,
		Disabled: disabled,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set disabled skill: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set disabled skill: %w", err)
	}
	return nil
}

// SetSkillConfigDisabled toggles a skill's disabled flag in the global
// config on the workspace's server.
func (c *Client) SetSkillConfigDisabled(ctx context.Context, id, name string, disabled bool) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/skills/config-disabled", id), nil, jsonBody(proto.SkillSetDisabledRequest{
		Name:     name,
		Disabled: disabled,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set config-disabled skill: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to set config-disabled skill: %w", err)
	}
	return nil
}
