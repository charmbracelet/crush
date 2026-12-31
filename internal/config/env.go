package config

import (
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/crush/internal/env"
)

// ServerTokenEnv names the environment variable that sets the token a TCP
// server requires and its clients send. Authentication is off unless it is
// set. It only counts in the environment Crush starts with: env blocks reach
// every command run for a workspace, so they never carry it.
const ServerTokenEnv = "CRUSH_SERVER_AUTH_TOKEN"

// overlayEnv is the process environment as Crush started with it, with a
// config's resolved env block laid over it; it never writes to the process.
type overlayEnv struct {
	vars map[string]string // never mutated once published
}

// Get implements env.Env.
func (e overlayEnv) Get(key string) string {
	v, _ := e.lookup(key)
	return v
}

func (e overlayEnv) lookup(key string) (string, bool) {
	if v, ok := env.Lookup(e.vars, key); ok {
		return v, true
	}
	return lookupStartEnv(key)
}

// Env implements env.Env.
func (e overlayEnv) Env() []string {
	return env.Merge(startEnviron(), e.vars)
}

// crushAliasEnv makes CRUSH_X override X, so provider credentials can be
// given to Crush alone.
type crushAliasEnv struct{ overlayEnv }

// Get implements env.Env.
func (e crushAliasEnv) Get(key string) string {
	if v, ok := e.lookup("CRUSH_" + key); ok {
		return v
	}
	return e.overlayEnv.Get(key)
}

// Env implements env.Env.
func (e crushAliasEnv) Env() []string {
	environ := e.overlayEnv.Env()
	aliases := make(map[string]string)
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		if name, ok := strings.CutPrefix(k, "CRUSH_"); ok && name != "" {
			aliases[name] = v
		}
	}
	return env.Merge(environ, aliases)
}

// resolveEnvironment resolves the config's env block, with a resolver for
// the workspace and an env and resolver honouring CRUSH_X for providers.
func (c *Config) resolveEnvironment(workingDir string) (vars map[string]string, resolver VariableResolver, providerEnv env.Env, providerResolver VariableResolver) {
	vars = c.resolveEnv(workingDir)
	overlay := overlayEnv{vars: vars}
	// Keep either opt-out before exports can mask the process setting or
	// redaction can hide the workspace setting from a client.
	if MetricsDisabledByEnv(overlayEnv{}.Get) || MetricsDisabledByEnv(overlay.Get) {
		c.Options.DisableMetrics = true
	}
	providerEnv = crushAliasEnv{overlay}
	return vars, NewShellVariableResolver(overlay, WithWorkingDir(workingDir)), providerEnv, NewShellVariableResolver(providerEnv, WithWorkingDir(workingDir))
}

// MetricsDisabledByEnv reports whether the environment opts out of metrics.
func MetricsDisabledByEnv(getenv func(string) string) bool {
	disabled, _ := strconv.ParseBool(getenv("CRUSH_DISABLE_METRICS"))
	doNotTrack, _ := strconv.ParseBool(getenv("DO_NOT_TRACK"))
	return disabled || doNotTrack
}

// resolveEnv expands the config's env block in sorted key order, each key
// seeing the ones before it, so the result is deterministic.
func (c *Config) resolveEnv(workingDir string) map[string]string {
	vars := make(map[string]string, len(c.Env))
	resolver := NewShellVariableResolver(overlayEnv{vars: vars}, WithWorkingDir(workingDir))
	for _, k := range slices.Sorted(maps.Keys(c.Env)) {
		if strings.EqualFold(k, ServerTokenEnv) {
			continue
		}
		resolved, err := resolver.ResolveValue(c.Env[k])
		if err != nil {
			slog.Warn("Skipping env var due to resolution failure.", "key", k, "value", c.Env[k], "error", err)
			continue
		}
		vars[k] = resolved
	}
	return vars
}

// Env returns the environment for processes run for this workspace: the
// process environment with the config's env block over it, kept off the
// process itself because a server hosts many workspaces. A nil store
// returns os.Environ().
func (s *ConfigStore) Env() []string {
	if s == nil {
		return os.Environ()
	}
	return s.EnvOn(startEnviron())
}

// EnvOn returns base with the config's env block laid over it; a nil store
// returns base.
func (s *ConfigStore) EnvOn(base []string) []string {
	if s == nil {
		return base
	}
	s.configMu.RLock()
	vars := s.envVars
	s.configMu.RUnlock()
	return env.Merge(base, vars)
}

// ExportEnvToProcess writes the config's env block into the process
// environment, now and after every reload, for code that reads it
// directly, like the AWS SDK. Only a process hosting one workspace, or the
// server for its global config, may call it.
func (s *ConfigStore) ExportEnvToProcess() {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	s.exportEnv = true
	exportToProcess(s.envVars)
}

// startEnv holds, for each variable exported to the process, the value it
// had before (nil: unset), so env blocks never resolve against exports.
var (
	startEnvMu sync.RWMutex
	startEnv   = map[string]*string{}
)

func lookupStartEnv(key string) (string, bool) {
	startEnvMu.RLock()
	orig, exported := startEnv[key]
	startEnvMu.RUnlock()
	if !exported {
		return os.LookupEnv(key)
	}
	if orig == nil {
		return "", false
	}
	return *orig, true
}

// startEnviron returns the process environment without Crush's exports.
func startEnviron() []string {
	environ := os.Environ()
	startEnvMu.RLock()
	defer startEnvMu.RUnlock()
	if len(startEnv) == 0 {
		return environ
	}
	environ = slices.DeleteFunc(environ, func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		_, exported := startEnv[k]
		return exported
	})
	for _, k := range slices.Sorted(maps.Keys(startEnv)) {
		if v := startEnv[k]; v != nil {
			environ = append(environ, k+"="+*v)
		}
	}
	return environ
}

func exportToProcess(vars map[string]string) {
	startEnvMu.Lock()
	defer startEnvMu.Unlock()
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if _, seen := startEnv[k]; !seen {
			if v, ok := os.LookupEnv(k); ok {
				startEnv[k] = &v
			} else {
				startEnv[k] = nil
			}
		}
		if err := os.Setenv(k, vars[k]); err != nil {
			slog.Warn("Failed to export env var", "key", k, "error", err)
		}
	}
}
