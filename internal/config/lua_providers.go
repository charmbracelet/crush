package config

import (
	"cmp"
	"log/slog"
	"reflect"
	"slices"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/lua"
)

// TypeLua is the type of the providers that Lua plugins serve. They have no
// endpoint and need no key: the plugin answers.
const TypeLua catwalk.Type = "lua"

// addLuaProviders adds the providers of the Lua plugins to the configured
// ones, and to known, the providers that need no more checks. What the user
// configured under the ID of one applies to it, unless it is a provider of its
// own.
func (c *Config) addLuaProviders(plugins *lua.Manager, known map[string]bool) {
	c.luaProviders = plugins.Providers()
	for _, p := range c.luaProviders {
		pc, _ := c.Providers.Get(p.ID)
		if pc.Disable {
			continue
		}
		if known[p.ID] || pc.BaseURL != "" {
			slog.Warn("Skipping a plugin's provider because there is another one with its ID", "provider", p.ID)
			continue
		}
		known[p.ID] = true
		pc.ID, pc.Name, pc.Type, pc.Models = p.ID, cmp.Or(pc.Name, p.Name), TypeLua, p.Models
		c.Providers.Set(p.ID, pc)
	}
}

// LuaProvidersChanged reports whether the Lua plugins offer other models by
// now than when the config was loaded, so that it needs a reload.
func (s *ConfigStore) LuaProvidersChanged() bool {
	return !slices.EqualFunc(s.Config().luaProviders, s.luaPlugins.Providers(), func(a, b *lua.Provider) bool {
		return a.ID == b.ID && a.Name == b.Name && reflect.DeepEqual(a.Models, b.Models)
	})
}
