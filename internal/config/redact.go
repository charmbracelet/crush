package config

import (
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/oauth"
)

// Redacted returns a read-only copy of c, sharing unredacted fields, with every secret replaced by oauth.RedactedValue.
func (c *Config) Redacted() *Config {
	if c == nil {
		return nil
	}
	nc := *c
	if c.Providers != nil {
		providers := make(map[string]ProviderConfig, c.Providers.Len())
		for id, p := range c.Providers.Seq2() {
			providers[id] = p.redacted()
		}
		nc.Providers = csync.NewMapFrom(providers)
	}
	if c.MCP != nil {
		nc.MCP = make(MCPs, len(c.MCP))
		for name, m := range c.MCP {
			nc.MCP[name] = m.redacted()
		}
	}
	if c.LSP != nil {
		nc.LSP = make(LSPs, len(c.LSP))
		for name, l := range c.LSP {
			nc.LSP[name] = l.redacted()
		}
	}
	if c.CustomTools != nil {
		nc.CustomTools = make(map[string]CustomToolConfig, len(c.CustomTools))
		for name, t := range c.CustomTools {
			nc.CustomTools[name] = t.redacted()
		}
	}
	nc.Widgets = redactEnvs(c.Widgets, func(w *WidgetConfig) *map[string]string { return &w.Env })
	nc.Schedules = redactEnvs(c.Schedules, func(s *ScheduleConfig) *map[string]string { return &s.Env })
	nc.PaletteCommands = redactEnvs(c.PaletteCommands, func(p *PaletteCommandConfig) *map[string]string { return &p.Env })
	if c.Plugins != nil {
		nc.Plugins = make(map[string]PluginConfig, len(c.Plugins))
		for name, p := range c.Plugins {
			// Any setting can be a secret, and only the plugin needs them.
			nc.Plugins[name] = PluginConfig{Disabled: p.Disabled}
		}
	}
	nc.Env = redactMap(c.Env)
	return &nc
}

// redactEnvs returns a copy of m with the environment env points to in each
// value redacted.
func redactEnvs[T any](m map[string]T, env func(*T) *map[string]string) map[string]T {
	if m == nil {
		return nil
	}
	out := make(map[string]T, len(m))
	for k, v := range m {
		e := env(&v)
		*e = redactMap(*e)
		out[k] = v
	}
	return out
}

// redactMap returns a copy of m with every value redacted.
func redactMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = oauth.RedactSecret(v)
	}
	return out
}
