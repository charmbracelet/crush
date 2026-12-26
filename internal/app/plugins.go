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
	case lua.LLM:
		return h.askModel(ctx, request)
	case lua.ProvidersChanged:
		h.app.refreshPluginProviders()
		return nil, nil
	}
	return nil, fmt.Errorf("the app can't handle a %T", request)
}

// modelAsker is the agent coordinator as crush.llm needs it.
type modelAsker interface {
	AskModel(ctx context.Context, request lua.LLM) (string, error)
}

// askModel waits for the agent if need be, since plugins start before it.
func (h pluginHost) askModel(ctx context.Context, request lua.LLM) (any, error) {
	for h.app.Agent() == nil {
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-time.After(50 * time.Millisecond):
		}
	}
	asker, ok := h.app.Agent().(modelAsker)
	if !ok {
		return nil, errors.New("this agent has no models to ask")
	}
	return asker.AskModel(ctx, request)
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
