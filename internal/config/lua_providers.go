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

// pluginProviders returns the providers that Lua plugins serve. While those
// are loaded again it has the ones from before as well, which will be back in
// a moment, or the configuration would go to other models meanwhile.
func (s *ConfigStore) pluginProviders() []*lua.Provider {
	providers := s.luaPlugins.Providers()
	if s.luaPlugins.Reloading() {
		for _, had := range s.Config().luaProviders {
			if !slices.ContainsFunc(providers, func(p *lua.Provider) bool { return p.ID == had.ID }) {
				providers = append(providers, had)
			}
		}
	}
	return providers
}

// addLuaProviders adds the providers of the Lua plugins to the configured
// ones, and to known, the providers that need no more checks. What the user
// configured under the ID of one applies to it, unless it is a provider of its
// own.
func (c *Config) addLuaProviders(providers []*lua.Provider, known map[string]bool) {
	c.luaProviders = providers
	for _, p := range providers {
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
