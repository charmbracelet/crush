package config

import (
	"strings"

	"github.com/tidwall/gjson"
)

const providersPathPrefix = "providers."

// KeyPath returns the config path of the key that parts lead to. It escapes
// each part, so a name that holds a dot or a wildcard stays a single key.
func KeyPath(parts ...string) string {
	escaped := make([]string, len(parts))
	for i, part := range parts {
		escaped[i] = gjson.Escape(part)
	}
	return strings.Join(escaped, ".")
}

// ProviderPath returns the config path of a provider field, escaping the ID so any ID addresses exactly its own entry.
func ProviderPath(providerID, field string) string {
	return KeyPath("providers", providerID, field)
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
