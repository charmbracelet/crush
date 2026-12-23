package config

import (
	"slices"
	"strings"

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

// sensitiveKeyParts, when contained in a key folded to lowercase letters and
// digits, mark that key's value as a secret. They mirror the key names the
// repo's other redactors hide: internal/redact's secret rule, the log field
// list in internal/agent/tools, and internal/log's header filter.
var sensitiveKeyParts = []string{
	"accesskey",
	"accountkey",
	"apikey",
	"appkey",
	"authorization",
	"clientkeydata",
	"credential",
	"passphrase",
	"passwd",
	"password",
	"privatekey",
	"secret",
	"token",
}

// sensitiveKey reports whether k names a secret, as "api_key",
// "X-Auth-Token", or "vertex_credentials" do. Case and separators are
// ignored, so every spelling of "API key" matches.
func sensitiveKey(k string) bool {
	k = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(k))
	return slices.ContainsFunc(sensitiveKeyParts, func(part string) bool {
		return strings.Contains(k, part)
	})
}

// redactMapAny returns a copy of m with the value of every sensitive key
// replaced by oauth.RedactedValue, recursing into the maps and slices a JSON
// object holds so {"gateway": {"client_secret": ...}} is covered too. Values
// under other keys survive: unlike the map[string]string fields redactMap
// clears wholesale, ExtraBody and ProviderOptions mix credentials with plain
// model options a client may still want to see.
func redactMapAny(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sensitiveKey(k) {
			out[k] = redactAny(v)
			continue
		}
		out[k] = redactContainer(v)
	}
	return out
}

// redactContainer walks redactMapAny through the maps and slices v may hold
// and returns any other value as is.
func redactContainer(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return redactMapAny(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = redactContainer(e)
		}
		return out
	default:
		return v
	}
}

// redactAny replaces v with the redaction marker, whatever its type, keeping
// empty values empty the way oauth.RedactSecret does.
func redactAny(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		return oauth.RedactSecret(t)
	default:
		return oauth.RedactedValue
	}
}
