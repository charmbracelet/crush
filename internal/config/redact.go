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
	if c.Tools.WebSearch.Providers != nil {
		providers := make(map[string]WebSearchProvider, len(c.Tools.WebSearch.Providers))
		for name, p := range c.Tools.WebSearch.Providers {
			providers[name] = p.redacted()
		}
		nc.Tools.WebSearch.Providers = providers
	}
	nc.Env = redactMap(c.Env)
	return &nc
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
