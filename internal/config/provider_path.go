package config

import (
	"strings"

	"github.com/tidwall/gjson"
)

const providersPathPrefix = "providers."

// ProviderPath returns the config path of a provider field, escaping the ID so any ID addresses exactly its own entry.
func ProviderPath(providerID, field string) string {
	return providersPathPrefix + gjson.Escape(providerID) + "." + field
}

// MCPPath returns the config path of an MCP server field, escaping the name so any name addresses exactly its own entry.
func MCPPath(name, field string) string {
	return "mcp." + gjson.Escape(name) + "." + field
}

// ParseProviderPath splits a providers.<id>.<field> path into its unescaped provider ID and field; ok is false if the ID is empty or has an unescaped wildcard or modifier.
func ParseProviderPath(key string) (providerID, field string, ok bool) {
	rest, found := strings.CutPrefix(key, providersPathPrefix)
	if !found {
		return "", "", false
	}
	var id strings.Builder
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; c {
		case '\\':
			if i++; i == len(rest) {
				return "", "", false
			}
			id.WriteByte(rest[i])
		case '*', '?', '|', '#', '@':
			return "", "", false
		case '.':
			providerID, field = id.String(), rest[i+1:]
			return providerID, field, providerID != "" && field != ""
		default:
			id.WriteByte(c)
		}
	}
	return "", "", false
}
