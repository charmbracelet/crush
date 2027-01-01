package backend

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/gitutil"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/usage"
)

// publishConfigChanged publishes a ConfigChanged event on the workspace's
// event broker so all subscribers (e.g. remote clients) refresh their
// cached config snapshot. It also re-initializes any MCP servers whose
// configuration changed as a result of the write.
func publishConfigChanged(ws *Workspace) {
	if ws == nil || ws.App == nil {
		return
	}

	// Re-init this workspace's MCP servers whose config changed. Run async
	// so unrelated config writes (model switches, API keys) don't block on
	// MCP reconciliation. Bound to the workspace ctx so teardown cancels
	// any in-flight init.
	go ws.MCPManager.Reinitialize(ws.ctx)

	announceConfigChanged(ws)
}

// announceConfigChanged publishes only the ConfigChanged event, for
// writes that must leave MCP servers alone. A reconcile ignores the
// repository-scoped toggles, so it would stop a config-disabled server
// enabled for this repository and start one disabled here.
func announceConfigChanged(ws *Workspace) {
	ws.SendEvent(pubsub.Event[proto.ConfigChanged]{
		Type:    pubsub.UpdatedEvent,
		Payload: proto.ConfigChanged{WorkspaceID: ws.ID},
	})
}

// ReloadConfig re-reads the server's and every hosted workspace's config
// from disk, so edits take effect without a restart. A config that fails
// to load keeps its previous state and does not hold back the others.
func (b *Backend) ReloadConfig(ctx context.Context) error {
	workspaces := slices.Collect(b.workspaces.Seq())

	errs := make([]error, len(workspaces)+1)
	if b.cfg != nil {
		errs[0] = b.cfg.ReloadFromDisk(ctx)
	}
	var wg sync.WaitGroup
	for i, ws := range workspaces {
		wg.Go(func() {
			if err := ws.reloadConfig(ctx); err != nil {
				errs[i+1] = fmt.Errorf("workspace %s: %w", ws.ID, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// reloadConfig re-reads the workspace config and rebuilds the agent from it.
func (w *Workspace) reloadConfig(ctx context.Context) error {
	if err := w.Cfg.ReloadFromDisk(ctx); err != nil {
		return err
	}
	if coord := w.Coordinator(); coord != nil {
		if err := coord.UpdateModels(ctx); err != nil {
			return err
		}
	}
	publishConfigChanged(w)
	return nil
}

// MCPResourceContents holds the contents of an MCP resource returned
// by the backend.
type MCPResourceContents struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mime_type,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     []byte `json:"blob,omitempty"`
}

// SetConfigField sets a key/value pair in the config file for the
// given scope.
func (b *Backend) SetConfigField(workspaceID string, scope config.Scope, key string, value any) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SetConfigField(scope, key, value); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// RemoveConfigField removes a key from the config file for the given
// scope.
func (b *Backend) RemoveConfigField(workspaceID string, scope config.Scope, key string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.RemoveConfigField(scope, key); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// SignOut removes a provider's stored credential; see
// [config.ConfigStore.SignOut].
func (b *Backend) SignOut(ctx context.Context, workspaceID string, scope config.Scope, providerID string, extraFields ...string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SignOut(ctx, scope, providerID, extraFields...); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// UpdatePreferredModel updates the preferred model for the given type
// and persists it to the config file at the given scope.
func (b *Backend) UpdatePreferredModel(workspaceID string, scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if modelType != config.SelectedModelTypeLarge && modelType != config.SelectedModelTypeSmall {
		return fmt.Errorf("%w: model_type must be %q or %q", ErrInvalidModel, config.SelectedModelTypeLarge, config.SelectedModelTypeSmall)
	}
	if model.Provider == "" || model.Model == "" {
		return fmt.Errorf("%w: provider and model are required", ErrInvalidModel)
	}
	if err := ws.Cfg.UpdatePreferredModel(scope, modelType, model); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// SetCompactMode sets the compact mode setting and persists it.
func (b *Backend) SetCompactMode(workspaceID string, scope config.Scope, enabled bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SetCompactMode(scope, enabled); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// SetProviderAPIKey sets the API key for a provider and persists it.
func (b *Backend) SetProviderAPIKey(workspaceID string, scope config.Scope, providerID string, apiKey any) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SetProviderAPIKey(scope, providerID, apiKey); err != nil {
		return err
	}
	ws.Cfg.SignalAuthComplete(providerID)
	publishConfigChanged(ws)
	return nil
}

// ImportCopilot attempts to import a GitHub Copilot token from disk. It
// reports only whether the import succeeded; the token stays on the
// server.
func (b *Backend) ImportCopilot(workspaceID string) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	_, ok := ws.Cfg.ImportCopilot()
	if ok {
		publishConfigChanged(ws)
	}
	return ok, nil
}

// RefreshOAuthToken refreshes the OAuth token for a provider.
func (b *Backend) RefreshOAuthToken(ctx context.Context, workspaceID string, scope config.Scope, providerID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.RefreshOAuthToken(ctx, scope, providerID); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// ProviderUsage reads a provider's quota with the server's credential.
func (b *Backend) ProviderUsage(ctx context.Context, workspaceID, providerID string) ([]usage.Meter, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	meters, refreshed, err := ws.Cfg.ProviderUsage(ctx, providerID)
	if refreshed {
		announceConfigChanged(ws)
	}
	return meters, err
}

// HyperCredits fetches the hypercredit balance; ok is false when Hyper has no credential.
func (b *Backend) HyperCredits(ctx context.Context, workspaceID string) (credits *int, ok bool, err error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, false, err
	}
	credits, ok, refreshed, err := ws.Cfg.HyperCredits(ctx)
	if refreshed {
		announceConfigChanged(ws)
	}
	return credits, ok, err
}

// ProjectNeedsInitialization checks whether the project in this
// workspace needs initialization.
func (b *Backend) ProjectNeedsInitialization(workspaceID string) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	return config.ProjectNeedsInitialization(ws.Cfg)
}

// MarkProjectInitialized marks the project as initialized.
func (b *Backend) MarkProjectInitialized(workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := config.MarkProjectInitialized(ws.Cfg); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// InitializePrompt builds the initialization prompt for the workspace.
func (b *Backend) InitializePrompt(workspaceID string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return agent.InitializePrompt(ws.Cfg)
}

// GitBranch returns the current Git branch of the workspace's working
// directory, or an empty string when it is not a Git repository or HEAD
// is detached.
func (b *Backend) GitBranch(workspaceID string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return gitutil.CurrentBranch(ws.Cfg.WorkingDir()), nil
}

// ReadSkill reads a skill's content by ID.
func (b *Backend) ReadSkill(ctx context.Context, workspaceID, skillID string) ([]byte, proto.SkillReadResult, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, proto.SkillReadResult{}, err
	}

	mgr := ws.Skills
	content, result, err := skills.ReadContent(
		mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir(), skillID,
	)
	if err != nil {
		return nil, proto.SkillReadResult{}, err
	}
	return content, proto.SkillReadResult{
		Name:        result.Name,
		Description: result.Description,
		Source:      string(result.Source),
		Builtin:     result.Builtin,
	}, nil
}

// ListSkills returns the effective visible skills for a workspace.
func (b *Backend) ListSkills(workspaceID string) ([]proto.SkillInfo, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	mgr := ws.Skills
	entries := skills.Catalog(mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir())
	result := make([]proto.SkillInfo, len(entries))
	for i, entry := range entries {
		result[i] = proto.SkillInfo{
			ID:            entry.ID,
			Name:          entry.Name,
			Description:   entry.Description,
			Label:         entry.Label,
			Source:        string(entry.Source),
			UserInvocable: entry.UserInvocable,
		}
	}
	return result, nil
}

// ListCustomCommands returns the custom commands the workspace can run, read
// from the commands folders on the server's machine.
func (b *Backend) ListCustomCommands(workspaceID string) ([]proto.CustomCommand, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	loaded, err := commands.LoadCustomCommands(ws.Cfg.Config())
	if err != nil {
		return nil, err
	}
	result := make([]proto.CustomCommand, len(loaded))
	for i, command := range loaded {
		result[i] = proto.CustomCommand{ID: command.ID, Content: command.Content}
		for _, argument := range command.Arguments {
			result[i].Arguments = append(result[i].Arguments, proto.MCPPromptArgument(argument))
		}
	}
	return result, nil
}

// EnableDockerMCP validates Docker MCP availability, stages the
// configuration, starts the MCP client, and persists the config.
func (b *Backend) EnableDockerMCP(ctx context.Context, workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	mcpConfig, err := ws.Cfg.PrepareDockerMCPConfig()
	if err != nil {
		return err
	}

	if err := ws.MCPManager.InitializeSingle(ctx, config.DockerMCPName); err != nil {
		disableErr := ws.MCPManager.DisableSingle(config.DockerMCPName)
		ws.Cfg.RemoveDockerMCPInMemory()
		return fmt.Errorf("failed to start docker MCP: %w", errors.Join(err, disableErr))
	}

	if err := ws.Cfg.PersistDockerMCPConfig(mcpConfig); err != nil {
		disableErr := ws.MCPManager.DisableSingle(config.DockerMCPName)
		ws.Cfg.RemoveDockerMCPInMemory()
		return fmt.Errorf("docker MCP started but failed to persist configuration: %w", errors.Join(err, disableErr))
	}

	publishConfigChanged(ws)
	return nil
}

// DisableDockerMCP closes the Docker MCP client, removes the
// configuration, and persists the change.
func (b *Backend) DisableDockerMCP(workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if err := ws.MCPManager.DisableSingle(config.DockerMCPName); err != nil {
		return fmt.Errorf("failed to disable docker MCP: %w", err)
	}

	if err := ws.Cfg.DisableDockerMCP(); err != nil {
		return err
	}

	publishConfigChanged(ws)
	return nil
}

// RefreshMCPTools refreshes the tools for a named MCP server.
func (b *Backend) RefreshMCPTools(ctx context.Context, workspaceID, name string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	return ws.MCPManager.RefreshTools(ctx, name)
}

// ReadMCPResource reads a resource from a named MCP server.
func (b *Backend) ReadMCPResource(ctx context.Context, workspaceID, name, uri string) ([]MCPResourceContents, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	contents, err := ws.MCPManager.ReadResource(ctx, name, uri)
	if err != nil {
		return nil, err
	}
	result := make([]MCPResourceContents, len(contents))
	for i, c := range contents {
		result[i] = MCPResourceContents{
			URI:      c.URI,
			MIMEType: c.MIMEType,
			Text:     c.Text,
			Blob:     c.Blob,
		}
	}
	return result, nil
}

// ListMCPResources returns the resources of the workspace's MCP servers by
// server name, without the servers that have none. With a session, it leaves
// out the servers front ends added only for other sessions.
func (b *Backend) ListMCPResources(workspaceID, sessionID string) (map[string][]proto.MCPResource, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	var owners map[string]config.SessionMCP
	if sessionID != "" {
		owners = ws.Cfg.Overrides().SessionMCP
	}
	result := make(map[string][]proto.MCPResource)
	for name, resources := range ws.MCPManager.Resources() {
		if o, ok := owners[name]; ok && !slices.Contains(o.Sessions, sessionID) {
			continue
		}
		for _, r := range resources {
			result[name] = append(result[name], proto.MCPResource{
				URI:         r.URI,
				Name:        r.Name,
				Title:       r.Title,
				Description: r.Description,
				MIMEType:    r.MIMEType,
			})
		}
	}
	return result, nil
}

// GetMCPPrompt retrieves a prompt from a named MCP server.
func (b *Backend) GetMCPPrompt(workspaceID, clientID, promptID string, args map[string]string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return commands.GetMCPPrompt(ws.MCPManager, clientID, promptID, args)
}

func (b *Backend) ListMCPPrompts(workspaceID string) ([]proto.MCPPrompt, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	prompts, err := commands.LoadMCPPrompts(ws.MCPManager)
	if err != nil {
		return nil, err
	}
	result := make([]proto.MCPPrompt, len(prompts))
	for i, prompt := range prompts {
		arguments := make([]proto.MCPPromptArgument, len(prompt.Arguments))
		for j, argument := range prompt.Arguments {
			arguments[j] = proto.MCPPromptArgument{
				ID:          argument.ID,
				Title:       argument.Title,
				Description: argument.Description,
				Required:    argument.Required,
			}
		}
		result[i] = proto.MCPPrompt{
			ID:          prompt.ID,
			Title:       prompt.Title,
			Description: prompt.Description,
			PromptID:    prompt.PromptID,
			ClientID:    prompt.ClientID,
			Arguments:   arguments,
		}
	}
	return result, nil
}

// GetWorkingDir returns the working directory for a workspace.
func (b *Backend) GetWorkingDir(workspaceID string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return ws.Cfg.WorkingDir(), nil
}
