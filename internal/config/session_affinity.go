package config

import (
	"fmt"
	"log/slog"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// Session Affinity Header
//
// A provider's session_affinity_header names one extra header that
// carries the session hash, for gateways that pin a session to one
// backend by a header of their own rather than x-session-id. The value
// comes from the user's config first and the catwalk provider second,
// so a known provider such as OpenCode works with no config while a
// custom one (a LiteLLM proxy, say) sets it explicitly.
//
// An invalid name from the user fails the load. An invalid name from
// catwalk is logged and dropped: every catwalk provider passes through
// here, keyed or not, so one bad entry in the remote list must not stop
// Crush from starting for everyone.
func resolveSessionAffinityHeader(providerID, configured, catalog string) (string, error) {
	if name := strings.TrimSpace(configured); name != "" {
		if !httpguts.ValidHeaderFieldName(name) {
			return "", fmt.Errorf("provider %s: session_affinity_header %q is not a valid HTTP header name", providerID, name)
		}
		return name, nil
	}
	name := strings.TrimSpace(catalog)
	if name == "" {
		return "", nil
	}
	if !httpguts.ValidHeaderFieldName(name) {
		slog.Warn("Ignoring invalid session affinity header from provider catalog", "provider", providerID, "header", name)
		return "", nil
	}
	return name, nil
}
