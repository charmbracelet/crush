package server

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
)

// settableConfigKeys are the TUI preferences config/set accepts; anything else could route a credential or run code on the server.
var settableConfigKeys = []string{
	"options.default_mode",
	"options.notifications",
	"options.tui.active_theme",
	"options.tui.mouse",
	"options.tui.transparent",
}

// removableProviderFields are the provider fields config/remove also accepts, which is how logging out works.
var removableProviderFields = []string{
	"api_key",
	"chatgpt_models",
	"grok_models",
	"oauth",
}

// settableKey reports whether config/set may write key.
func settableKey(key string) bool {
	return slices.Contains(settableConfigKeys, key)
}

// removableKey reports whether config/remove may delete key.
func removableKey(key string) bool {
	if settableKey(key) {
		return true
	}
	_, field, ok := config.ParseProviderPath(key)
	return ok && slices.Contains(removableProviderFields, field)
}

// forbidKey answers 403 for a config key the API may not change.
func forbidKey(w http.ResponseWriter, key string) {
	jsonError(w, http.StatusForbidden, fmt.Sprintf("config key %q cannot be changed through the API", key))
}

// checkProviderID answers 400 for an empty provider ID and reports whether it is usable; config paths escape the rest.
func checkProviderID(w http.ResponseWriter, id string) bool {
	if id != "" {
		return true
	}
	jsonError(w, http.StatusBadRequest, "provider ID is required")
	return false
}

// handlePostWorkspaceConfigSet sets a configuration field.
func (c *controllerV1) handlePostWorkspaceConfigSet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ConfigSetRequest](c, w, r)
	if !ok {
		return
	}
	if !settableKey(req.Key) {
		forbidKey(w, req.Key)
		return
	}

	if err := c.backend.SetConfigField(id, req.Scope, req.Key, req.Value); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceConfigRemove removes a configuration field.
func (c *controllerV1) handlePostWorkspaceConfigRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ConfigRemoveRequest](c, w, r)
	if !ok {
		return
	}
	if !removableKey(req.Key) {
		forbidKey(w, req.Key)
		return
	}

	if err := c.backend.RemoveConfigField(id, req.Scope, req.Key); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceConfigSignOut removes a provider's stored credential.
func (c *controllerV1) handlePostWorkspaceConfigSignOut(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ConfigSignOutRequest](c, w, r)
	if !ok {
		return
	}
	if !checkProviderID(w, req.ProviderID) {
		return
	}
	for _, field := range req.ExtraFields {
		if !slices.Contains(removableProviderFields, field) {
			forbidKey(w, config.ProviderPath(req.ProviderID, field))
			return
		}
	}

	if err := c.backend.SignOut(r.Context(), id, req.Scope, req.ProviderID, req.ExtraFields...); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceConfigModel updates the preferred model.
func (c *controllerV1) handlePostWorkspaceConfigModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ConfigModelRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.UpdatePreferredModel(id, req.Scope, req.ModelType, req.Model); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceConfigCompact sets compact mode.
func (c *controllerV1) handlePostWorkspaceConfigCompact(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ConfigCompactRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.SetCompactMode(id, req.Scope, req.Enabled); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceConfigProviderKey sets a provider API key.
func (c *controllerV1) handlePostWorkspaceConfigProviderKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ConfigProviderKeyRequest](c, w, r)
	if !ok {
		return
	}
	if !checkProviderID(w, req.ProviderID) {
		return
	}

	apiKey, err := req.DecodeAPIKey()
	if err != nil {
		c.server.logError(r, "Failed to decode api key", "error", err, "kind", req.Kind)
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := c.backend.SetProviderAPIKey(id, req.Scope, req.ProviderID, apiKey); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceConfigImportCopilot imports Copilot credentials.
func (c *controllerV1) handlePostWorkspaceConfigImportCopilot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ok, err := c.backend.ImportCopilot(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.ImportCopilotResponse{Success: ok})
}

// handlePostWorkspaceConfigRefreshOAuth refreshes an OAuth token for a provider.
func (c *controllerV1) handlePostWorkspaceConfigRefreshOAuth(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ConfigRefreshOAuthRequest](c, w, r)
	if !ok {
		return
	}
	if !checkProviderID(w, req.ProviderID) {
		return
	}

	if err := c.backend.RefreshOAuthToken(r.Context(), id, req.Scope, req.ProviderID); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceProjectNeedsInit reports whether a project needs initialization.
func (c *controllerV1) handleGetWorkspaceProjectNeedsInit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	needs, err := c.backend.ProjectNeedsInitialization(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.ProjectNeedsInitResponse{NeedsInit: needs})
}

// handlePostWorkspaceProjectInit marks the project as initialized.
func (c *controllerV1) handlePostWorkspaceProjectInit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := c.backend.MarkProjectInitialized(id); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceProjectInitPrompt returns the project initialization prompt.
func (c *controllerV1) handleGetWorkspaceProjectInitPrompt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	prompt, err := c.backend.InitializePrompt(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.ProjectInitPromptResponse{Prompt: prompt})
}

// handleGetWorkspaceSkills returns the effective visible skills for a workspace.
func (c *controllerV1) handleGetWorkspaceSkills(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	skills, err := c.backend.ListSkills(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, skills)
}

// handlePostWorkspaceSkillRead reads a skill's content by ID.
func (c *controllerV1) handlePostWorkspaceSkillRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.ReadSkillRequest](c, w, r)
	if !ok {
		return
	}

	content, result, err := c.backend.ReadSkill(r.Context(), id, req.SkillID)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.ReadSkillResponse{Content: content, Result: result})
}

// handleGetWorkspaceCommands returns the custom commands of a workspace.
func (c *controllerV1) handleGetWorkspaceCommands(w http.ResponseWriter, r *http.Request) {
	commands, err := c.backend.ListCustomCommands(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, commands)
}

// handlePostWorkspaceMCPEnableDocker enables the Docker MCP server.
func (c *controllerV1) handlePostWorkspaceMCPEnableDocker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := c.backend.EnableDockerMCP(r.Context(), id); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceMCPDisableDocker disables the Docker MCP server.
func (c *controllerV1) handlePostWorkspaceMCPDisableDocker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := c.backend.DisableDockerMCP(id); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceMCPServersDisabled returns the MCP servers disabled
// for the workspace's repository.
//
//	@Summary		List disabled MCP servers
//	@Tags			mcp
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200	{array}	string
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/mcp/disabled [get]
func (c *controllerV1) handleGetWorkspaceMCPServersDisabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	servers, err := c.backend.MCPServersDisabled(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, servers)
}

// handlePostWorkspaceMCPSetServerDisabled toggles a repository-scoped MCP
// override.
//
//	@Summary		Toggle an MCP server for the repository
//	@Tags			mcp
//	@Accept			json
//	@Param			id		path	string						true	"Workspace ID"
//	@Param			request	body	proto.MCPSetServerDisabledRequest	true	"Toggle request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/mcp/disabled [post]
func (c *controllerV1) handlePostWorkspaceMCPSetServerDisabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPSetServerDisabledRequest](c, w, r)
	if !ok {
		return
	}
	if req.Name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := c.backend.SetMCPServerDisabled(r.Context(), id, req.Name, req.Disabled); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceMCPSetServerConfigDisabled toggles an MCP server's
// disabled flag in the global config.
//
//	@Summary		Toggle an MCP server in the config
//	@Tags			mcp
//	@Accept			json
//	@Param			id		path	string						true	"Workspace ID"
//	@Param			request	body	proto.MCPSetServerDisabledRequest	true	"Toggle request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/mcp/config-disabled [post]
func (c *controllerV1) handlePostWorkspaceMCPSetServerConfigDisabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPSetServerDisabledRequest](c, w, r)
	if !ok {
		return
	}
	if req.Name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := c.backend.SetMCPServerConfigDisabled(r.Context(), id, req.Name, req.Disabled); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceMCPServersEnabled returns the MCP servers with a
// repository-scoped enabled override for the workspace's repository.
//
//	@Summary		List enabled-override MCP servers
//	@Tags			mcp
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200	{array}	string
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/mcp/enabled [get]
func (c *controllerV1) handleGetWorkspaceMCPServersEnabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	servers, err := c.backend.MCPServersEnabled(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, servers)
}

// handlePostWorkspaceMCPStartServer starts a named MCP server even when
// its config entry is disabled.
//
//	@Summary		Start an MCP server
//	@Tags			mcp
//	@Accept			json
//	@Param			id		path	string					true	"Workspace ID"
//	@Param			request	body	proto.MCPNameRequest	true	"MCP name request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/mcp/start [post]
func (c *controllerV1) handlePostWorkspaceMCPStartServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPNameRequest](c, w, r)
	if !ok {
		return
	}
	if req.Name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := c.backend.StartMCPServer(r.Context(), id, req.Name); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceMCPRefreshTools refreshes tools for a named MCP server.
func (c *controllerV1) handlePostWorkspaceMCPRefreshTools(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPNameRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.RefreshMCPTools(r.Context(), id, req.Name); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceMCPReadResource reads a resource from an MCP server.
func (c *controllerV1) handlePostWorkspaceMCPReadResource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPReadResourceRequest](c, w, r)
	if !ok {
		return
	}

	contents, err := c.backend.ReadMCPResource(r.Context(), id, req.Name, req.URI)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, contents)
}

// handleGetWorkspaceMCPResources returns the resources of a workspace's MCP servers.
func (c *controllerV1) handleGetWorkspaceMCPResources(w http.ResponseWriter, r *http.Request) {
	resources, err := c.backend.ListMCPResources(r.PathValue("id"), r.URL.Query().Get("session_id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, resources)
}

// handleGetWorkspaceMCPPrompts returns the available MCP prompts for a workspace.
func (c *controllerV1) handleGetWorkspaceMCPPrompts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var prompts []proto.MCPPrompt
	var err error
	if sid := r.URL.Query().Get("session_id"); sid != "" {
		prompts, err = c.backend.ListSessionMCPPrompts(id, sid)
	} else {
		prompts, err = c.backend.ListMCPPrompts(id)
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, prompts)
}

// handlePutWorkspaceSessionContext sets what a client set for one session.
func (c *controllerV1) handlePutWorkspaceSessionContext(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.SessionContextRequest](c, w, r)
	if !ok {
		return
	}
	sc := config.SessionContext{
		Roots:               req.Roots,
		SystemPrompt:        req.SystemPrompt,
		ReplaceSystemPrompt: req.ReplaceSystemPrompt,
	}
	if !sc.Empty() && !c.ownSession(w, r) {
		return
	}
	err := c.backend.SetSessionContext(r.PathValue("id"), r.PathValue("sid"), sc)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePutWorkspaceSessionMCP sets the MCP servers a client added for one
// session.
func (c *controllerV1) handlePutWorkspaceSessionMCP(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.SessionMCPRequest](c, w, r)
	if !ok {
		return
	}
	if len(req.Servers) > 0 && !c.ownSession(w, r) {
		return
	}
	if err := c.backend.SetSessionMCP(r.PathValue("id"), r.PathValue("sid"), req.Servers); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceMCPGetPrompt retrieves a prompt from an MCP server.
func (c *controllerV1) handlePostWorkspaceMCPGetPrompt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPGetPromptRequest](c, w, r)
	if !ok {
		return
	}

	prompt, err := c.backend.GetMCPPrompt(id, req.ClientID, req.PromptID, req.Args)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.MCPGetPromptResponse{Prompt: prompt})
}

// handleGetWorkspaceMCPStates returns the state of all MCP clients.
func (c *controllerV1) handleGetWorkspaceMCPStates(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	states, err := c.backend.MCPGetStates(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	result := make(map[string]proto.MCPClientInfo, len(states))
	for k, v := range states {
		result[k] = proto.MCPClientInfo{
			Name:           v.Name,
			State:          proto.MCPState(v.State),
			Error:          v.Error,
			ToolCount:      v.Counts.Tools,
			PromptCount:    v.Counts.Prompts,
			ResourceCount:  v.Counts.Resources,
			ConnectedAt:    v.ConnectedAt,
			Channel:        v.Channel,
			ChannelOptIn:   v.ChannelOptIn,
			ChannelCapable: v.ChannelCapable,
		}
	}
	jsonEncode(w, result)
}

// handleGetWorkspaceMCPPendingAuth returns the MCP servers awaiting OAuth
// authentication for a workspace.
func (c *controllerV1) handleGetWorkspaceMCPPendingAuth(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	pending, err := c.backend.MCPPendingAuth(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	result := make([]proto.MCPPendingAuthServer, len(pending))
	for i, p := range pending {
		result[i] = proto.MCPPendingAuthServer{Name: p.Name, URL: p.URL}
	}
	jsonEncode(w, result)
}

// handleGetWorkspaceMCPAuthURL returns the current OAuth authorization URL
// for a named MCP server, if a flow is in progress.
func (c *controllerV1) handleGetWorkspaceMCPAuthURL(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := r.URL.Query().Get("name")
	if name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}
	authURL, err := c.backend.MCPAuthURL(id, name)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.MCPAuthResponse{AuthURL: authURL})
}

// handlePostWorkspaceMCPAuth runs the OAuth flow for a named MCP server.
// The local browser is suppressed on the server; the client polls
// pending-auth / auth-url to surface the authorization URL on the user's
// machine. The call blocks until the flow completes or the request context
// is cancelled.
func (c *controllerV1) handlePostWorkspaceMCPAuth(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPNameRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.MCPAuthenticate(r.Context(), id, req.Name); err != nil {
		// If the client went away the request context was cancelled;
		// the error is still surfaced for logging but no response can
		// be written.
		c.handleError(w, r, err)
		return
	}
	// The flow has finished by the time this returns, so there is no
	// in-progress authorization URL to report; the client polls
	// /mcp/auth-url for that while the flow runs.
	jsonEncode(w, proto.MCPAuthResponse{})
}

// handlePostWorkspaceMCPFinishAuth ends the OAuth flow of a named MCP server
// with the address the user's browser was sent to.
func (c *controllerV1) handlePostWorkspaceMCPFinishAuth(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPFinishAuthRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.MCPFinishAuth(id, req.Name, req.URL); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceMCPRefreshPrompts refreshes prompts for a named MCP server.
func (c *controllerV1) handlePostWorkspaceMCPRefreshPrompts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPNameRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.MCPRefreshPrompts(r.Context(), id, req.Name); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceMCPRefreshResources refreshes resources for a named MCP server.
func (c *controllerV1) handlePostWorkspaceMCPRefreshResources(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.MCPNameRequest](c, w, r)
	if !ok {
		return
	}

	if err := c.backend.MCPRefreshResources(r.Context(), id, req.Name); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceSkillsDisabled returns the skills disabled for the
// workspace's repository.
//
//	@Summary		List disabled skills
//	@Tags			skills
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200	{array}	string
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/skills/disabled [get]
func (c *controllerV1) handleGetWorkspaceSkillsDisabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	names, err := c.backend.SkillsDisabled(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, names)
}

// handlePostWorkspaceSetSkillDisabled toggles a repository-scoped skill
// override.
//
//	@Summary		Toggle a skill for the repository
//	@Tags			skills
//	@Accept			json
//	@Param			id		path	string						true	"Workspace ID"
//	@Param			request	body	proto.SkillSetDisabledRequest	true	"Toggle request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/skills/disabled [post]
func (c *controllerV1) handlePostWorkspaceSetSkillDisabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.SkillSetDisabledRequest](c, w, r)
	if !ok {
		return
	}
	if req.Name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := c.backend.SetSkillDisabled(r.Context(), id, req.Name, req.Disabled); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceSkillsEnabled returns the skills with a
// repository-scoped enabled override for the workspace's repository.
//
//	@Summary		List enabled-override skills
//	@Tags			skills
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200	{array}	string
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/skills/enabled [get]
func (c *controllerV1) handleGetWorkspaceSkillsEnabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	names, err := c.backend.SkillsEnabled(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, names)
}

// handlePostWorkspaceSetSkillConfigDisabled toggles a skill's disabled
// flag in the global config.
//
//	@Summary		Toggle a skill in the config
//	@Tags			skills
//	@Accept			json
//	@Param			id		path	string						true	"Workspace ID"
//	@Param			request	body	proto.SkillSetDisabledRequest	true	"Toggle request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/skills/config-disabled [post]
func (c *controllerV1) handlePostWorkspaceSetSkillConfigDisabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, ok := decodeJSON[proto.SkillSetDisabledRequest](c, w, r)
	if !ok {
		return
	}
	if req.Name == "" {
		jsonError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := c.backend.SetSkillConfigDisabled(r.Context(), id, req.Name, req.Disabled); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// sessionExists reports whether the workspace has the session the request
// names, and answers an error if not. Only setting something up asks this:
// what was set up must be undone even for a session deleted since.
func (c *controllerV1) sessionExists(w http.ResponseWriter, r *http.Request) bool {
	if _, err := c.backend.GetSession(r.Context(), r.PathValue("id"), r.PathValue("sid")); err != nil {
		c.handleError(w, r, err)
		return false
	}
	return true
}

// ownSession records the client named by client_id as the one that set up
// the session, which must exist, so what it set up goes with it. It reports
// false once it answered an error.
func (c *controllerV1) ownSession(w http.ResponseWriter, r *http.Request) bool {
	if !c.sessionExists(w, r) {
		return false
	}
	clientID := r.URL.Query().Get("client_id")
	if clientID == "" {
		return true
	}
	if err := c.backend.OwnSession(r.PathValue("id"), r.PathValue("sid"), clientID); err != nil {
		c.handleError(w, r, err)
		return false
	}
	return true
}

// handlePutWorkspaceSessionHost makes a client the host of a session's
// tools, or stops it being one.
func (c *controllerV1) handlePutWorkspaceSessionHost(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[proto.SessionHostRequest](c, w, r)
	if !ok {
		return
	}
	if len(req.Ops) > 0 && !c.sessionExists(w, r) {
		return
	}
	if err := c.backend.SetSessionHost(r.PathValue("id"), r.PathValue("sid"), req.ClientID, req.Ops); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceHostCall answers a host call.
func (c *controllerV1) handlePostWorkspaceHostCall(w http.ResponseWriter, r *http.Request) {
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}
	res, ok := decodeJSON[proto.HostResult](c, w, r)
	if !ok {
		return
	}
	resolved, err := c.backend.RespondHost(r.PathValue("id"), r.PathValue("cid"), clientID, res)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	if !resolved {
		jsonError(w, http.StatusNotFound, "no such host call waits on this client")
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspacePendingPrompts names the prompts still waiting.
func (c *controllerV1) handleGetWorkspacePendingPrompts(w http.ResponseWriter, r *http.Request) {
	pending, err := c.backend.PendingPrompts(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, pending)
}

// handlePostWorkspaceHostOutput passes on output of a host call that
// streams it.
func (c *controllerV1) handlePostWorkspaceHostOutput(w http.ResponseWriter, r *http.Request) {
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}
	res, ok := decodeJSON[proto.HostResult](c, w, r)
	if !ok {
		return
	}
	passed, err := c.backend.HostOutput(r.PathValue("id"), r.PathValue("cid"), clientID, res.Content)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	if !passed {
		jsonError(w, http.StatusNotFound, "no such host call streams to this client")
		return
	}
	w.WriteHeader(http.StatusOK)
}
