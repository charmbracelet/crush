package app

import (
	"context"
	"fmt"

	"github.com/charmbracelet/crush/internal/lua"
)

// pluginHost carries out what the Lua plugins ask of Crush.
type pluginHost struct {
	app *App
}

var _ lua.Host = pluginHost{}

// Do implements [lua.Host].
func (h pluginHost) Do(_ context.Context, request any) (any, error) {
	return nil, fmt.Errorf("the app can't handle a %T", request)
}
