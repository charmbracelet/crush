package config

import (
	"log/slog"
	"slices"
)

// retiredToolNames maps built-in tools folded into another tool to the tool
// that now does their job, so config written for the old name keeps working.
var retiredToolNames = map[string]string{
	"multiedit": "edit",
	"job_list":  "job_output",
}

// upgradeRetiredToolNames rewrites retired tool names in disabled_tools and
// permissions.allowed_tools to the tools that replaced them.
func (c *Config) upgradeRetiredToolNames() {
	if c.Options != nil {
		c.Options.DisabledTools = upgradeToolNames(c.Options.DisabledTools, "options.disabled_tools")
	}
	if c.Permissions != nil {
		c.Permissions.AllowedTools = upgradeToolNames(c.Permissions.AllowedTools, "permissions.allowed_tools")
	}
}

func upgradeToolNames(names []string, field string) []string {
	out := names[:0:0]
	for _, name := range names {
		if to, ok := retiredToolNames[name]; ok {
			slog.Warn("Config names a retired tool; using its replacement", "field", field, "tool", name, "replacement", to)
			name = to
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if names == nil {
		return nil
	}
	return out
}
