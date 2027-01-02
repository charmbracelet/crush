package pinentry

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/tempdir"
)

const (
	envSocket = "CRUSH_PINENTRY_SOCK"
	envCache  = "CRUSH_PINENTRY_CACHE"
	envTouch  = "CRUSH_PINENTRY_TOUCH"

	gpgProgramKey = "gpg.program"
)

// IntegrationConfig configures the process-wide integrated pinentry.
type IntegrationConfig struct {
	// CacheTimeout enables the optional in-memory credential cache.
	CacheTimeout time.Duration
	// GPGPath overrides PATH lookup for the gpg binary, when set.
	GPGPath string
	// WrapperPath is the path to the git gpg wrapper script. Empty on
	// platforms without a POSIX shell (integration is disabled there).
	WrapperPath string
	// SocketPath is the CRUSH_PINENTRY_SOCK socket path.
	SocketPath string

	// files makes both again when they are gone. Nil when a test brings its
	// own paths.
	files *tempdir.Dir
}

var (
	integrationMu    sync.RWMutex
	integrationCfg   *IntegrationConfig
	integrationRuns  *Runner
	integrationCache *passphraseCache
)

// ConfigureIntegration enables the in-process integrated pinentry for
// the lifetime of the process. See DisableIntegration.
func ConfigureIntegration(cfg IntegrationConfig) {
	integrationMu.Lock()
	defer integrationMu.Unlock()
	integrationCache.clear()
	integrationCfg = &cfg
	integrationCache = newPassphraseCache(cfg.CacheTimeout)
	integrationRuns = &Runner{Prompter: hostPrompt, Notice: noticeScope, GPGPath: cfg.GPGPath}
	if integrationCache != nil {
		integrationRuns.store = integrationCache
	}
}

// promptScope asks the prompt service registered for scope.
func promptScope(ctx context.Context, scope string, req PromptRequest) (string, error) {
	prompts, ok := scopes.For(scope)
	if !ok {
		return "", ErrNoPrompter
	}
	return prompts.Prompt(ctx, req)
}

// noticeRetry is how often a notice that nobody could see is offered again.
const noticeRetry = time.Second

// noticeScope shows req to the clients of the app registered for scope until
// ctx ends. The service drops a notice nobody is there to see, but GPG goes on
// waiting, so a client that connects meanwhile must still get it.
func noticeScope(ctx context.Context, scope string, req PromptRequest) {
	prompts, ok := scopes.For(scope)
	if !ok {
		return
	}
	for {
		prompts.Notice(ctx, req)
		select {
		case <-ctx.Done():
			return
		case <-time.After(noticeRetry):
		}
	}
}

// DisableIntegration disables the integrated pinentry and drops any
// cached credentials.
func DisableIntegration() {
	integrationMu.Lock()
	defer integrationMu.Unlock()
	integrationCache.clear()
	integrationCfg = nil
	integrationRuns = nil
	integrationCache = nil
}

// hostCache is the cache shared by the in-process runner and the socket.
func hostCache() *passphraseCache {
	integrationMu.RLock()
	defer integrationMu.RUnlock()
	return integrationCache
}

// hostPrompt answers a first attempt from scope's cached credentials,
// else asks the user through the prompt service registered for scope.
func hostPrompt(ctx context.Context, scope string, req PromptRequest) (string, error) {
	if req.RetryCount == 0 {
		if secret, ok := hostCache().get(scopedCacheKey(scope, req.cacheKey())); ok {
			return secret, nil
		}
	}
	return promptScope(ctx, scope, req)
}

// IntegrationEnabled reports whether the integrated pinentry is active.
func IntegrationEnabled() bool {
	integrationMu.RLock()
	defer integrationMu.RUnlock()
	return integrationCfg != nil
}

// DefaultRunner returns the process-wide gpg runner, or nil when
// integration is disabled.
func DefaultRunner() *Runner {
	integrationMu.RLock()
	defer integrationMu.RUnlock()
	return integrationRuns
}

// UseHost makes the process-wide gpg runner ask the Crush host that spawned
// this process, when one did.
func UseHost() {
	runner := WrapperRunner()
	if runner == nil {
		return
	}
	integrationMu.Lock()
	defer integrationMu.Unlock()
	integrationRuns = runner
}

// GitWrapperEnv returns environment variables that redirect git's gpg
// program to the Crush wrapper for Crush-spawned processes without
// changing any configuration files, after any config entries base already
// passes to git. Empty when integration is disabled or there is no wrapper
// script.
//
// The wrapper and its socket are made again first if something has cleaned
// the temp folder.
func GitWrapperEnv(base []string) []string {
	integrationMu.RLock()
	defer integrationMu.RUnlock()
	if integrationCfg == nil || integrationCfg.WrapperPath == "" {
		return nil
	}
	if err := integrationCfg.files.Restore(); err != nil {
		slog.Warn("Integrated pinentry unavailable", "error", err)
		return nil
	}
	n := userGitConfigCount(env.Parse(base), integrationCfg.WrapperPath)
	vars := []string{
		fmt.Sprintf("GIT_CONFIG_COUNT=%d", n+1),
		fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, gpgProgramKey),
		fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, integrationCfg.WrapperPath),
		envSocket + "=" + integrationCfg.SocketPath,
		envTouch + "=1",
	}
	// Advertised only by hosts that cache, so wrappers never send cache
	// ops to an older host that would mistake them for prompts. The same
	// goes for touches.
	if integrationCache != nil {
		vars = append(vars, envCache+"=1")
	}
	return vars
}

// userGitConfigCount returns how many GIT_CONFIG_* entries in vars were not
// added by Crush. A shell keeps its environment between commands, so vars
// may hold an earlier run's wrapper entry and whatever followed it.
func userGitConfigCount(vars map[string]string, wrapperPath string) int {
	count, _ := strconv.Atoi(vars["GIT_CONFIG_COUNT"])
	for i := range count {
		key, ok := vars[fmt.Sprintf("GIT_CONFIG_KEY_%d", i)]
		if !ok || key == gpgProgramKey && vars[fmt.Sprintf("GIT_CONFIG_VALUE_%d", i)] == wrapperPath {
			return i
		}
	}
	return max(count, 0)
}

// WrapperRunner returns the git gpg wrapper's runner, which asks the host
// over its socket, or nil when not spawned by a Crush host.
func WrapperRunner() *Runner {
	sock := os.Getenv(envSocket)
	if sock == "" {
		return nil
	}
	r := &Runner{Prompter: socketPrompter(sock)}
	if os.Getenv(envCache) != "" {
		r.store = socketStore(sock)
	}
	if os.Getenv(envTouch) != "" {
		r.Notice = socketNoticer(sock)
	}
	return r
}

// WriteGPGWrapper creates a POSIX sh wrapper in dir that invokes the Crush
// binary's hidden __pinentry-gpg subcommand and returns its path. Git
// execs gpg.program directly (never through a shell), so a single file
// path that carries the subcommand is required.
//
// Returns ("", nil) on platforms without a POSIX sh (Windows), where git
// is pointed back at its own gpg and integration is disabled.
func WriteGPGWrapper(dir, executable string) (string, error) {
	if runtime.GOOS == "windows" {
		return "", nil
	}
	path := filepath.Join(dir, "gpg-wrapper")
	script := "#!/bin/sh\nexec " + shellQuote(executable) + " __pinentry-gpg \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// shellQuote single-quotes s for POSIX sh, escaping embedded quotes.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
