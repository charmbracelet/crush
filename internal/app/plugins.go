package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// pluginHost carries out what the Lua plugins ask of Crush.
type pluginHost struct {
	app *App
}

var _ lua.Host = pluginHost{}

// Do implements [lua.Host].
func (h pluginHost) Do(ctx context.Context, request any) (any, error) {
	switch request := request.(type) {
	case lua.Notify:
		// Without a UI of its own, this is a server whose clients have one,
		// or crush run, where only the log has a use for it.
		slog.Info("Plugin message", "plugin", request.Plugin, "level", request.Level, "message", request.Text)
		h.app.SendEvent(pubsub.Event[lua.Notify]{Type: pubsub.CreatedEvent, Payload: request})
		return nil, nil
	case lua.ProvidersChanged:
		h.app.refreshPluginProviders()
		return nil, nil
	case lua.AddCard:
		return h.app.addCard(ctx, request)
	case lua.UpdateCard:
		return nil, h.app.updateCard(ctx, request.Plugin, request.ID, request.Data)
	case lua.RemoveCard:
		return nil, h.app.removeCard(ctx, request.Plugin, request.ID)
	case lua.LLM, lua.ListTools, lua.CallTool:
		return h.askAgent(ctx, request)
	case lua.SendPrompt:
		return nil, h.sendPrompt(ctx, request)
	case lua.StopAgent:
		return nil, h.stopAgent(ctx, request)
	case lua.AgentBusy:
		return h.agentBusy(ctx, request.Session), nil
	case lua.AwaitAgent:
		return nil, h.awaitAgent(ctx, request.Session)
	case lua.CompactSession:
		return nil, h.compactSession(ctx, request)
	case lua.CurrentModel:
		return h.currentModel(ctx, request)
	case lua.UseModel:
		return nil, h.useModel(ctx, request)
	case lua.CurrentMode:
		return agent.Mode(h.app.Agent(), h.app.Permissions), nil
	case lua.SetMode:
		return nil, h.setMode(ctx, request)
	case lua.GetSession:
		return h.session(ctx, request.ID)
	case lua.ListSessions:
		return h.listSessions(ctx)
	case lua.ListMessages:
		return h.listMessages(ctx, request.Session)
	case lua.NewSession:
		return h.newSession(ctx, request.Title)
	case lua.OpenSession:
		return nil, h.openSession(ctx, request)
	case lua.RenameSession:
		return nil, h.renameSession(ctx, request)
	case lua.DeleteSession:
		return nil, h.deleteSession(ctx, request.ID)
	case lua.ForkSession:
		return h.forkSession(ctx, request)
	case lua.RootSession:
		return h.app.SessionRoots.Resolve(ctx, h.app.Sessions, request.ID)
	}
	return nil, fmt.Errorf("the app can't handle a %T", request)
}

// pluginAgent is what plugins ask of the agent coordinator itself.
type pluginAgent interface {
	lua.Toolbox
	AskModel(ctx context.Context, request lua.LLM) (string, error)
}

// askAgent hands a request to the agent.
func (h pluginHost) askAgent(ctx context.Context, request any) (any, error) {
	coord, err := h.agent(ctx)
	if err != nil {
		return nil, err
	}
	inner, ok := coord.(pluginAgent)
	if !ok {
		return nil, errors.New("this agent can't be used by plugins")
	}
	switch request := request.(type) {
	case lua.LLM:
		return inner.AskModel(ctx, request)
	case lua.ListTools:
		return inner.ListTools(ctx)
	case lua.CallTool:
		return inner.CallTool(ctx, request)
	}
	return nil, fmt.Errorf("the agent can't handle a %T", request)
}

// providersSettle is how long plugins have to leave their providers alone
// before Crush looks at them. A reload takes all of them away and brings them
// back moments later.
const providersSettle = 100 * time.Millisecond

// watchPluginProviders keeps the models on offer up to date when plugins take
// their providers back or are loaded again.
func (app *App) watchPluginProviders() {
	timer := time.AfterFunc(time.Hour, app.refreshPluginProviders)
	timer.Stop()
	app.Plugins.OnChange(func() { timer.Reset(providersSettle) })
	app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
		timer.Stop()
		return nil
	})
}

// awaitPlugins waits until there is true, for as long as plugins are starting
// and may see to that. It returns what there is in the end.
func (app *App) awaitPlugins(ctx context.Context, there func() bool) bool {
	if there() {
		return true
	}
	started := make(chan struct{})
	go func() {
		defer close(started)
		app.Plugins.AwaitStart(ctx)
	}()
	for {
		select {
		case <-started:
			return there()
		case <-time.After(20 * time.Millisecond):
			if there() {
				return true
			}
		}
	}
}

// AwaitProvider reports whether there is a provider, if only once the plugins
// have started.
func (app *App) AwaitProvider(ctx context.Context) bool {
	return app.awaitPlugins(ctx, func() bool { return app.Config().IsConfigured() })
}

// awaitModel waits for plugins to add the model that a run needs, in the given
// session or a new one. If they don't, another model must not take the place
// of the one that the user selected without them knowing.
func (app *App) awaitModel(ctx context.Context, sessionID string) error {
	if app.awaitPlugins(ctx, func() bool { return !agent.MissesModel(ctx, app.Agent(), sessionID) }) {
		return nil
	}
	if missing, ok := app.Config().MissingModel(config.SelectedModelTypeLarge); ok && ctx.Err() == nil {
		return fmt.Errorf("the selected model %s/%s is not available, and no plugin added it; choose another one with --model, or see why with crush logs", missing.Provider, missing.Model)
	}
	return ctx.Err()
}

func (app *App) refreshPluginProviders() {
	defer log.RecoverPanic("app.refreshPluginProviders", nil)
	app.Plugins.Settle(app.globalCtx)
	if !app.config.LuaProvidersChanged() {
		return
	}
	if err := app.config.ReloadFromDisk(app.globalCtx); err != nil {
		slog.Error("Failed to apply the providers of plugins", "error", err)
		return
	}
	if coordinator := app.Agent(); coordinator != nil {
		if err := coordinator.UpdateModels(app.globalCtx); err != nil {
			slog.Warn("Failed to update agent models after a plugin changed its provider", "error", err)
		}
	}
	app.SendEvent(CatalogsRefreshedMsg{})
}
