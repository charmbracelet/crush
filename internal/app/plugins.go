package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/lua"
)

// pluginHost carries out what the Lua plugins ask of Crush.
type pluginHost struct {
	app *App
}

var _ lua.Host = pluginHost{}

// Do implements [lua.Host].
func (h pluginHost) Do(ctx context.Context, request any) (any, error) {
	switch request := request.(type) {
	case lua.ProvidersChanged:
		h.app.refreshPluginProviders()
		return nil, nil
	case lua.AddCard:
		return h.app.addCard(ctx, request)
	case lua.UpdateCard:
		return nil, h.app.updateCard(ctx, request.Plugin, request.ID, request.Data)
	case lua.RemoveCard:
		return nil, h.app.removeCard(ctx, request.Plugin, request.ID)
	}
	agent, err := h.agent(ctx)
	if err != nil {
		return nil, err
	}
	switch request := request.(type) {
	case lua.LLM:
		return agent.AskModel(ctx, request)
	case lua.ListTools:
		return agent.ListTools(ctx)
	case lua.CallTool:
		return agent.CallTool(ctx, request)
	}
	return nil, fmt.Errorf("the app can't handle a %T", request)
}

// pluginAgent is the agent coordinator as plugins need it.
type pluginAgent interface {
	lua.Toolbox
	AskModel(ctx context.Context, request lua.LLM) (string, error)
}

// agent returns the agent. Plugins start before it, and it may be waiting for
// the user to sign in, so this waits too.
func (h pluginHost) agent(ctx context.Context) (pluginAgent, error) {
	for {
		if coordinator := h.app.Agent(); coordinator != nil {
			agent, ok := coordinator.(pluginAgent)
			if !ok {
				return nil, errors.New("this agent can't be used by plugins")
			}
			return agent, nil
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(50 * time.Millisecond):
		}
	}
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
