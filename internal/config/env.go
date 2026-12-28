package config

import (
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/crush/internal/env"
)

// ServerTokenEnv names the environment variable that sets the token a TCP
// server requires and its clients send. Authentication is off unless it is
// set. It only counts in the environment Crush starts with: env blocks reach
// every command run for a workspace, so they never carry it.
const ServerTokenEnv = "CRUSH_SERVER_AUTH_TOKEN"

// overlayEnv is a base environment with a config's resolved env block laid
// over it; it never writes to the process.
type overlayEnv struct {
	vars    map[string]string // never mutated once published
	environ []string          // the base, see [baseEnviron]
}

// baseEnviron returns environ, the environment of the client a workspace
// belongs to, or without one the process environment as Crush started with
// it.
func baseEnviron(environ []string) []string {
	if len(environ) > 0 {
		return environ
	}
	return startEnviron()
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
	if len(e.environ) > 0 {
		return env.Lookup(env.Parse(e.environ), key)
	}
	return lookupStartEnv(key)
}

// Env implements env.Env.
func (e overlayEnv) Env() []string {
	return env.Merge(baseEnviron(e.environ), e.vars)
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

// resolveEnvironment resolves the config's env block over [baseEnviron] of
// environ, with a resolver for the workspace and an env and resolver
// honouring CRUSH_X for providers.
func (c *Config) resolveEnvironment(workingDir string, environ ...string) (vars map[string]string, resolver VariableResolver, providerEnv env.Env, providerResolver VariableResolver) {
	vars = c.resolveEnv(workingDir, environ...)
	overlay := overlayEnv{vars: vars, environ: environ}
	providerEnv = crushAliasEnv{overlay}
	return vars, NewShellVariableResolver(overlay, WithWorkingDir(workingDir)), providerEnv, NewShellVariableResolver(providerEnv, WithWorkingDir(workingDir))
}

// resolveEnv expands the config's env block in sorted key order, each key
// seeing the ones before it, so the result is deterministic.
func (c *Config) resolveEnv(workingDir string, environ ...string) map[string]string {
	vars := make(map[string]string, len(c.Env))
	resolver := NewShellVariableResolver(overlayEnv{vars: vars, environ: environ}, WithWorkingDir(workingDir))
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

// Env returns the environment for processes run for this workspace: that of
// the client that opened it (see [LoadWithEnviron]) or the process
// environment, with the config's env block over it, kept off the process
// itself because a server hosts many workspaces. A nil store returns
// os.Environ().
func (s *ConfigStore) Env() []string {
	if s == nil {
		return os.Environ()
	}
	return s.EnvOn(baseEnviron(s.environ))
}

// SessionEnv returns [ConfigStore.Env] for the commands of one session, which
// start from the environment [ConfigStore.SetSessionEnviron] gave it. What it
// returns keeps to the one the session has now.
func (s *ConfigStore) SessionEnv(sessionID string) func() []string {
	if s == nil {
		return os.Environ
	}
	environ := s.SessionEnviron(sessionID)
	if len(environ) == 0 {
		return s.Env
	}
	return func() []string { return s.EnvOn(environ) }
}

// SessionEnviron returns what [ConfigStore.SetSessionEnviron] last set for a
// session, if anything.
func (s *ConfigStore) SessionEnviron(sessionID string) []string {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	return s.sessionEnviron[sessionID]
}

// SetSessionEnviron makes the commands of a session start from environ, the
// environment of the client whose prompt it is working on. Without one they
// start from the workspace's.
func (s *ConfigStore) SetSessionEnviron(sessionID string, environ []string) {
	if s == nil {
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	if s.sessionEnviron == nil {
		s.sessionEnviron = make(map[string][]string)
	}
	s.sessionEnviron[sessionID] = environ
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
