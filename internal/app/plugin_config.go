package app

import (
	"log/slog"
	"maps"
	"reflect"
	"slices"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// allowedTools returns the tools that need no permission.
func allowedTools(cfg *config.Config) []string {
	if cfg.Permissions == nil || cfg.Permissions.AllowedTools == nil {
		return nil
	}
	servers := append(slices.Collect(maps.Keys(cfg.MCP)), config.DockerMCPName)
	return mcpname.UpgradeAllowList(cfg.Permissions.AllowedTools, servers)
}

// pluginsChangedConfig has UIs show what plugins changed in the config.
var pluginsChangedConfig = pubsub.Event[proto.ConfigChanged]{
	Type:    pubsub.UpdatedEvent,
	Payload: proto.ConfigChanged{Plugins: true},
}

// followConfig brings the app in line with the config after plugins changed
// it from before.
func (app *App) followConfig(before *config.Config) {
	app.followMu.Lock()
	defer app.followMu.Unlock()
	if app.globalCtx.Err() != nil {
		return
	}
	// A change of nothing but the terminal UI's options leaves the providers
	// alone. Any other sets them up anew.
	if after := app.config.Config(); after.Providers != before.Providers {
		app.followServices(before, after)
	}
	app.SendEvent(pluginsChangedConfig)
}

// followServices has everything but the UI follow a change of the config.
// Much needs nothing: hooks read the config each time, and the agent when a
// turn starts.
func (app *App) followServices(before, after *config.Config) {
	if s, ok := app.Permissions.(interface{ SetAllowedTools([]string) }); ok {
		s.SetAllowedTools(allowedTools(after))
	}
	app.followMCP(before.MCP, after.MCP)
	if !reflect.DeepEqual(before.LSP, after.LSP) {
		app.LSPManager.Reconfigure(app.globalCtx)
	}
	if !slices.Equal(before.Options.DisabledSkills, after.Options.DisabledSkills) {
		if err := app.RefreshSkills(app.globalCtx); err != nil {
			slog.Warn("Failed to refresh skills after a config change", "error", err)
		}
	}
	// A turn that is running gets the new tools, and the rest of Crush hears
	// of a model that can't be used.
	if coord := app.Agent(); coord != nil {
		if err := coord.UpdateModels(app.globalCtx); err != nil {
			slog.Warn("Failed to update agent models after a config change", "error", err)
		}
	}
	if !reflect.DeepEqual(before.Providers.Copy(), after.Providers.Copy()) {
		app.SendEvent(CatalogsRefreshedMsg{}) // for an open model picker
	}
}

// followMCP starts, restarts and stops the MCP servers whose config changed.
// It leaves out those that the user turned on or off for this repository.
func (app *App) followMCP(before, after config.MCPs) {
	disabled, err := app.Sessions.MCPDisabledServers(app.globalCtx)
	if err != nil {
		slog.Warn("Failed to list disabled MCP overrides", "error", err)
	}
	enabled, err := app.Sessions.MCPServersEnabled(app.globalCtx)
	if err != nil {
		slog.Warn("Failed to list enabled MCP overrides", "error", err)
	}
	all := maps.Clone(before)
	if all == nil {
		all = config.MCPs{}
	}
	maps.Copy(all, after)
	var changed []string
	for name := range all {
		if !reflect.DeepEqual(before[name], after[name]) && !slices.Contains(disabled, name) && !slices.Contains(enabled, name) {
			changed = append(changed, name)
		}
	}
	if len(changed) > 0 {
		app.MCPManager.ReinitializeServers(app.globalCtx, changed)
	}
}
