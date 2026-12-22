package config

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	hyperp "github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/lock"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/oauth/copilot"
	"github.com/charmbracelet/crush/internal/oauth/generic"
	"github.com/charmbracelet/crush/internal/oauth/grok"
	"github.com/charmbracelet/crush/internal/oauth/hyper"
	"github.com/charmbracelet/crush/internal/oauth/openai"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/sync/singleflight"
)

// configLockDeadline bounds how long lockConfig waits for the
// cross-process flock before giving up. A few seconds is plenty for
// honest contention; longer suggests something is wedged.
const configLockDeadline = 5 * time.Second

// refreshLockDeadline bounds how long RefreshOAuthToken waits for the
// per-provider cross-process refresh lock. It must exceed the token
// exchange HTTP timeout (30s) so that a peer mid-exchange is given time
// to finish and publish its result, which we then adopt instead of
// running our own exchange. Running our own would reuse an
// already-rotated refresh token and trip the provider's reuse detection,
// revoking the whole token family.
const refreshLockDeadline = 45 * time.Second

// credentialWriteLockDeadline bounds how long a credential write (e.g.
// storing the token from a fresh interactive login) waits for the
// per-provider refresh lock. It is deliberately shorter than
// refreshLockDeadline because a user is watching: if a peer is wedged we
// would rather write and risk a rare clobber than hang the UI.
const credentialWriteLockDeadline = 10 * time.Second

// TokenExchangeTimeout bounds a single OAuth token exchange. It matches
// the HTTP timeout the provider clients use, and it is applied to a
// context detached from the caller's, so an exchange that has started is
// always allowed to finish. See refreshOAuthTokenLocked.
const TokenExchangeTimeout = 30 * time.Second

// refreshCooldown is how recently a credential must have been issued for
// a refresh request to be answered with the credential itself rather than
// another exchange.
//
// Several triggers watch the same token (a turn starting, a renewal ahead
// of expiry, a usage panel polling), and they routinely fire within
// seconds of each other off snapshots taken at different moments. On a provider that rotates refresh tokens
// each of those exchanges retires the one before it, so a burst of them
// leaves every other session holding something dead. A refused request
// is not subject to this; see RefreshRejectedOAuthToken.
const refreshCooldown = 60 * time.Second

// ErrSignedOut is returned by a refresh whose login is no longer on disk; the provider needs a new sign-in.
var ErrSignedOut = errors.New("signed out")

// fileSnapshot captures metadata about a config file at a point in time.
type fileSnapshot struct {
	Exists  bool
	Size    int64
	ModTime int64 // UnixNano
}

// RuntimeOverrides holds per-session settings that are never persisted to
// disk. They are applied on top of the loaded Config and survive only for
// the lifetime of the process (or workspace).
type RuntimeOverrides struct {
	PermissionMode permission.PermissionMode
	// EnabledChannels lists the MCP servers opted in as channels for this
	// session (via the --channels flag). A server present in MCP config only
	// pushes channel events when it also appears here. Entries may be written
	// as "server:<name>" or as a bare "<name>".
	EnabledChannels []string
	// Models records the model choices made in this instance, whether
	// persisted or not. They are reapplied after a config reload so that a
	// selection made here always outranks whatever the shared config file
	// happens to hold — see pinPreferredModelLocked.
	Models map[SelectedModelType]SelectedModel
	// Prompts replaces built-in prompts for this session only (via the
	// --prompt flag). Entries win over options.prompts and hold absolute
	// paths, since they were resolved against the invoking shell's cwd.
	Prompts PromptPaths
	// SessionMCP holds the MCP servers a front end added for some of its
	// sessions, keyed by server name. They join the MCP config and survive
	// reloads, but are never written to disk, and the agent hides their
	// tools from every other session.
	SessionMCP map[string]SessionMCP
	// SessionContext holds what a front end set for some of its sessions,
	// keyed by session ID. Like SessionMCP it is never written to disk.
	SessionContext map[string]SessionContext
}

// SessionContext is what a front end set for one session: directories the
// agent may read as freely as the working directory, and instructions it
// adds to the system prompt, or replaces it with.
type SessionContext struct {
	// Roots are absolute directories the session's tools read without
	// asking, as they read the working directory.
	Roots []string
	// SystemPrompt is added to the system prompt, or replaces it when
	// ReplaceSystemPrompt is set.
	SystemPrompt        string
	ReplaceSystemPrompt bool
}

// Empty reports that the session has nothing set.
func (c SessionContext) Empty() bool {
	return len(c.Roots) == 0 && c.SystemPrompt == "" && !c.ReplaceSystemPrompt
}

// SessionMCP is an MCP server that belongs to the sessions that added it.
type SessionMCP struct {
	Sessions []string
	Config   MCPConfig
}

// ConfigStore is the single entry point for all config access. It owns the
// pure-data Config, runtime state (working directory, resolver, known
// providers), and persistence to both global and workspace config files.
//
// mu serialises all config file mutations (SetConfigFields,
// RemoveConfigField, RefreshOAuthToken) to prevent both in-process
// goroutine races and, together with the shared lock.File, cross-process
// races on the config file.
//
// writeMu serialises every operation that produces a new in-memory Config:
// the typed copy-on-write mutators (SetCompactMode, UpdatePreferredModel,
// ...) and ReloadFromDisk. Typed mutators take Lock; autoReload takes
// TryLock so a write triggered re-entrantly during a reload (e.g.
// configureProviders calling RemoveConfigField) skips the nested reload
// instead of deadlocking. This is what lets published Configs be treated
// as immutable: a mutator clones, mutates the clone, and swaps it in under
// writeMu rather than mutating the live Config in place.
type ConfigStore struct {
	config             *Config
	workingDir         string
	resolver           VariableResolver
	globalDataPath     string   // ~/.local/share/crush/crush.json
	workspacePath      string   // .crush/crush.json
	loadedPaths        []string // config files that were successfully loaded
	configuredFromFile bool
	knownProviders     []catwalk.Provider
	providerGens       providerGens // The catalog versions knownProviders came from.
	overrides          RuntimeOverrides
	loading            bool                    // Load has yet to take writeMu; guarded by writeMu
	snapshots          map[string]fileSnapshot // tracked path -> state at last capture; replaced whole under writeMu
	cachedDiscovery    []discoveryJob          // providers whose models came from the discovery cache; guarded by writeMu

	// configMu guards the config pointer field against concurrent
	// readers (Config) and the writeMu-serialised swap (setConfig). It
	// protects the pointer word only; the pointed-to Config is treated
	// as immutable once published, since both reloads and typed mutators
	// build a fresh Config rather than mutating the live one.
	configMu sync.RWMutex

	envVars   map[string]string // resolved env block; guarded by configMu
	exportEnv bool              // see [ConfigStore.ExportEnvToProcess]; guarded by configMu
	shellEnv  []string          // see [ConfigStore.SetShellEnv]; guarded by configMu

	mu      sync.Mutex   // serialises config file writes
	writeMu sync.RWMutex // serialises in-memory config production (mutators + reload); RLock for readers

	// refreshSF collapses concurrent in-process OAuth refreshes for the
	// same provider into a single attempt. Combined with the per-provider
	// cross-process refresh lock, it ensures only one token exchange runs
	// at a time. See RefreshOAuthToken.
	refreshSF singleflight.Group

	// rejectedRefreshTokens remembers refresh tokens a provider has refused
	// for rejectedRefreshTokenTTL, so a dead credential costs one exchange
	// per window rather than one per caller.
	rejectedMu            sync.Mutex
	rejectedRefreshTokens map[string]rejectedRefresh
	// now is the clock for rejectedRefreshTokens; nil means time.Now.
	now func() time.Time

	// tokenMu makes reading a provider's live OAuth credential and
	// replacing it one step, so adopting a token from disk can be
	// compare-and-swap against a refresh or sign-in landing meanwhile.
	tokenMu sync.Mutex
	// beforeAdoptApply, when set, runs between reading a token from disk
	// and applying it. Tests use it to land a competing write in exactly
	// that window.
	beforeAdoptApply func()
	// pendingPersist holds, per provider, a token that was exchanged and
	// published in memory but could not be written to disk. While an
	// entry exists, disk is known to be stale for that provider: nothing
	// may be adopted from it or exchanged until the save succeeds.
	// Guarded by tokenMu.
	pendingPersist map[string]pendingToken
	// exchanges counts, per provider, token exchanges admitted and not
	// yet published, so the managed transition can wait them out. Guarded
	// by tokenMu.
	exchanges map[string]*exchangeGate
	// beforeExchange, when set, runs right after an exchange is admitted;
	// tests use it to hold one in flight.
	beforeExchange func()
	// persistTokenFields writes token fields to the config file. Nil
	// means SetConfigFields; tests substitute a failing writer.
	persistTokenFields func(scope Scope, fields map[string]any) error

	// exchangeToken performs the provider-specific OAuth token exchange.
	// It is a field so tests can substitute a fake exchange without making
	// real network calls. Production code leaves it nil, and exchange falls
	// back to the real provider clients.
	exchangeToken func(ctx context.Context, providerID, refreshToken string) (*oauth.Token, error)

	// authSignalMu guards authSignals, which maps provider IDs to
	// channels that WaitForTokenChange blocks on. SignalAuthComplete
	// closes the channel to unblock waiters; a new channel is created
	// on the next wait.
	authSignalMu sync.Mutex
	authSignals  map[string]chan struct{}

	// managed holds credentials pushed by an external owner (e.g. a
	// bridge driving `crush server`). A managed provider is never
	// refreshed or reconciled with disk; see managed.go. Atomic so it can
	// be read with or without writeMu held; nil when nothing is managed.
	managed atomic.Pointer[ManagedCredentials]
}

// Config returns the pure-data config struct (read-only after load).
//
// The pointer read is guarded by configMu so it can never tear against
// the reload swap in reloadFromDiskLocked. Reloads build a brand-new
// Config and swap it in rather than mutating the live one, so holding the
// returned pointer stays safe even across a concurrent reload — the reader
// keeps reading its (now immutable) snapshot.
func (s *ConfigStore) Config() *Config {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	return s.config
}

// setConfig atomically swaps the active config pointer under configMu.
// Used by the reload path; in-place field mutators leave the pointer
// untouched and run under mu instead.
func (s *ConfigStore) setConfig(cfg *Config) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	s.config = cfg
}

// publish swaps in a reloaded config with its env block and resolver in one
// step, exporting the env block when [ConfigStore.ExportEnvToProcess] asked.
func (s *ConfigStore) publish(cfg *Config, envVars map[string]string, resolver VariableResolver) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	s.config = cfg
	s.envVars = envVars
	s.resolver = resolver
	if s.exportEnv {
		exportToProcess(envVars)
	}
}

// SetShellEnv sets the entries, from the app's ShellEnv, that tag crushrc
// runs on reload so their ssh and gpg prompts reach the app.
func (s *ConfigStore) SetShellEnv(entries []string) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	s.shellEnv = slices.Clone(entries)
}

// WorkingDir returns the current working directory.
func (s *ConfigStore) WorkingDir() string {
	return s.workingDir
}

// Resolver returns the variable resolver.
func (s *ConfigStore) Resolver() VariableResolver {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	return s.resolver
}

// Resolve resolves a variable reference using the configured resolver.
func (s *ConfigStore) Resolve(key string) (string, error) {
	r := s.Resolver()
	if r == nil {
		return "", fmt.Errorf("no variable resolver configured")
	}
	return r.ResolveValue(key)
}

// KnownProviders returns the list of known providers.
func (s *ConfigStore) KnownProviders() []catwalk.Provider {
	s.writeMu.RLock()
	defer s.writeMu.RUnlock()
	return s.knownProviders
}

// ShouldOnboard reports whether the interactive onboarding flow should be
// shown. It stays true for a fresh install even when environment
// credentials already make a default provider usable. Explicit provider
// or model setup in any loaded config counts as an onboarded install, as
// do config files in the user-scoped locations; a repository-local config
// that only carries LSPs, MCPs, etc. does not.
func (s *ConfigStore) ShouldOnboard() bool {
	s.writeMu.RLock()
	defer s.writeMu.RUnlock()
	if !s.config.IsConfigured() {
		return true
	}
	if s.configuredFromFile {
		return false
	}
	userScoped := []string{
		systemConfigPath,
		GlobalConfig(),
		shellConfigSibling(GlobalConfig()),
		GlobalConfigData(),
	}
	for _, loaded := range s.loadedPaths {
		if slices.Contains(userScoped, filepath.Clean(loaded)) {
			return false
		}
	}
	return true
}

// configuredFromFiles reports whether the merged config, before environment
// discovery adds anything, explicitly names providers or model selections.
func configuredFromFiles(c *Config) bool {
	return (c.Providers != nil && c.Providers.Len() > 0) || len(c.Models) > 0
}

// hyperClient fetches the Hyper catalog with the store's live credential.
func (s *ConfigStore) hyperClient() realHyperClient {
	return realHyperClient{
		baseURL: hyperp.BaseURL(),
		resolveKey: func(context.Context) string {
			if cred, ok := s.ManagedCredential(hyperp.Name); ok {
				return cred.AccessToken
			}
			return ResolveHyperAPIKey(s.Config())
		},
		refreshToken: func(ctx context.Context) error {
			return s.RefreshOAuthToken(ctx, ScopeGlobal, hyperp.Name)
		},
		managed: func() bool { return s.IsManagedProvider(hyperp.Name) },
	}
}

// freshOAuthToken renews an expired login and returns its token, or the old
// one when renewal fails so the caller can still try it. It returns nil
// when the login was signed out in the meantime.
func (s *ConfigStore) freshOAuthToken(ctx context.Context, scope Scope, providerID string) *oauth.Token {
	pc, ok := s.Config().Providers.Get(providerID)
	if !ok || pc.OAuthToken == nil || !pc.OAuthToken.IsExpired() {
		return pc.OAuthToken
	}
	if err := s.RefreshOAuthToken(ctx, scope, providerID); errors.Is(err, ErrSignedOut) {
		return nil
	} else if err != nil {
		slog.Warn("Failed to refresh an expired OAuth token", "provider", providerID, "error", err)
	}
	if refreshed, ok := s.Config().Providers.Get(providerID); ok && refreshed.OAuthToken != nil {
		return refreshed.OAuthToken
	}
	return pc.OAuthToken
}

// RefetchHyperProvider re-fetches the Hyper provider catalog from the
// remote API and updates the in-memory known providers list and config.
// This is called after OAuth authentication completes so the latest
// models are available without restarting.
func (s *ConfigStore) RefetchHyperProvider(ctx context.Context) error {
	// The syncer may still hold the client of another store in this
	// process, which would present that store's credential.
	hyperSyncer.SetFetch(s.hyperClient().Get)

	hyperProvider, err := hyperSyncer.Refetch(ctx)
	if err != nil {
		return fmt.Errorf("failed to refetch Hyper provider: %w", err)
	}
	if hyperProvider.ID == "" {
		return nil
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	// Replace or insert the Hyper entry in knownProviders.
	found := false
	for i, p := range s.knownProviders {
		if string(p.ID) == string(hyperProvider.ID) {
			s.knownProviders[i] = hyperProvider
			found = true
			break
		}
	}
	if !found {
		s.knownProviders = append([]catwalk.Provider{hyperProvider}, s.knownProviders...)
	}

	// Update the Hyper provider config with the refreshed model list
	// and endpoint. Use cloneForWrite so readers always see a consistent
	// snapshot (the store's contract forbids in-place config mutation).
	nc := s.config.cloneForWrite()
	if pc, ok := nc.Providers.Get(string(hyperProvider.ID)); ok {
		pc.Models = hyperProvider.Models
		if hyperProvider.APIEndpoint != "" {
			pc.BaseURL = hyperProvider.APIEndpoint
		}
		nc.Providers.Set(string(hyperProvider.ID), pc)
	}
	nc.SetupAgents()
	s.setConfig(nc)
	return nil
}

// SetupAgents configures the coder and task agents on the config.
func (s *ConfigStore) SetupAgents() {
	s.Config().SetupAgents()
}

// Overrides returns a copy of the runtime overrides for this store. A
// reload replaces the overrides under writeMu, so callers get their own
// copy instead of a pointer they would read without the lock. Use
// [ConfigStore.UpdateOverrides] to change them.
func (s *ConfigStore) Overrides() RuntimeOverrides {
	s.writeMu.RLock()
	defer s.writeMu.RUnlock()
	o := s.overrides
	o.EnabledChannels = slices.Clone(o.EnabledChannels)
	o.Models = maps.Clone(o.Models)
	o.Prompts = maps.Clone(o.Prompts)
	o.SessionMCP = maps.Clone(o.SessionMCP)
	o.SessionContext = maps.Clone(o.SessionContext)
	return o
}

// SetSessionContext sets what a front end set for a session, in place of
// what it set before. The zero SessionContext removes it.
func (s *ConfigStore) SetSessionContext(sessionID string, c SessionContext) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if c.Empty() {
		delete(s.overrides.SessionContext, sessionID)
		return
	}
	if s.overrides.SessionContext == nil {
		s.overrides.SessionContext = make(map[string]SessionContext)
	}
	c.Roots = slices.Clone(c.Roots)
	s.overrides.SessionContext[sessionID] = c
}

// SessionContextOf returns what a front end set for a session.
func (s *ConfigStore) SessionContextOf(sessionID string) (SessionContext, bool) {
	s.writeMu.RLock()
	defer s.writeMu.RUnlock()
	c, ok := s.overrides.SessionContext[sessionID]
	return c, ok
}

// UpdateOverrides changes the runtime overrides for this store under
// writeMu.
func (s *ConfigStore) UpdateOverrides(fn func(*RuntimeOverrides)) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	fn(&s.overrides)
}

// AddSessionMCP adds an MCP server for a session. Sessions adding a server
// under the same name share it, so the name must stand for its config. It
// reports whether the server is new, and lives in memory only: see
// [RuntimeOverrides.SessionMCP].
func (s *ConfigStore) AddSessionMCP(name, sessionID string, m MCPConfig) bool {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if cur, ok := s.overrides.SessionMCP[name]; ok {
		if !slices.Contains(cur.Sessions, sessionID) {
			// Readers of the overrides share the old slice.
			cur.Sessions = append(slices.Clip(cur.Sessions), sessionID)
			s.overrides.SessionMCP[name] = cur
		}
		return false
	}
	if s.overrides.SessionMCP == nil {
		s.overrides.SessionMCP = make(map[string]SessionMCP)
	}
	s.overrides.SessionMCP[name] = SessionMCP{Sessions: []string{sessionID}, Config: m}
	nc := s.Config().cloneForWrite()
	if nc.MCP == nil {
		nc.MCP = MCPs{}
	}
	nc.MCP[name] = m
	s.setConfig(nc)
	return true
}

// RemoveSessionMCP takes a session off an MCP server added with
// [ConfigStore.AddSessionMCP], and removes the server once no session has
// it. It reports whether the server was removed.
func (s *ConfigStore) RemoveSessionMCP(name, sessionID string) bool {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	cur, ok := s.overrides.SessionMCP[name]
	if !ok || !slices.Contains(cur.Sessions, sessionID) {
		return false
	}
	if len(cur.Sessions) > 1 {
		cur.Sessions = slices.DeleteFunc(slices.Clone(cur.Sessions), func(id string) bool { return id == sessionID })
		s.overrides.SessionMCP[name] = cur
		return false
	}
	delete(s.overrides.SessionMCP, name)
	nc := s.Config().cloneForWrite()
	delete(nc.MCP, name)
	s.setConfig(nc)
	return true
}

// LoadedPaths returns the config file paths that were successfully loaded.
func (s *ConfigStore) LoadedPaths() []string {
	s.writeMu.RLock()
	defer s.writeMu.RUnlock()
	return slices.Clone(s.loadedPaths)
}

// lockConfig acquires both the in-process mutex and a cross-process flock
// on the config file for the given scope. Callers that need to do I/O
// between reading and writing (e.g. an HTTP token exchange) must use
// lockConfig explicitly rather than atomicWrite.
//
// The returned release function drops both locks. Callers must call it
// as soon as the file access is complete — no I/O should be performed
// while the lock is held.
func (s *ConfigStore) lockConfig(scope Scope) (func(), error) {
	s.mu.Lock()
	path, err := s.configPath(scope)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("create config directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configLockDeadline)
	defer cancel()
	release, err := lock.File(ctx, path+".lock")
	if err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("acquire config lock: %w", err)
	}
	return func() {
		release()
		s.mu.Unlock()
	}, nil
}

// atomicWrite handles the lock-read-transform-write-unlock cycle for
// config file mutations. The fn callback receives the current file
// contents (raw bytes, or {} if the file is missing) and must return the
// new contents. fn must be pure — no I/O, no network calls.
func (s *ConfigStore) atomicWrite(scope Scope, fn func(current []byte) ([]byte, error)) error {
	unlock, err := s.lockConfig(scope)
	if err != nil {
		return err
	}
	defer unlock()

	path, err := s.configPath(scope)
	if err != nil {
		return err
	}

	data, err := fsext.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			data = []byte("{}")
		} else {
			return fmt.Errorf("read config file: %w", err)
		}
	}

	newData, err := fn(data)
	if err != nil {
		return err
	}

	return writeConfigFile(path, newData, 0o600)
}

// configPath returns the file path for the given scope.
func (s *ConfigStore) configPath(scope Scope) (string, error) {
	switch scope {
	case ScopeWorkspace:
		if s.workspacePath == "" {
			return "", ErrNoWorkspaceConfig
		}
		return s.workspacePath, nil
	case ScopeGlobal:
		return s.globalDataPath, nil
	default:
		return "", fmt.Errorf("%w: %v", ErrInvalidScope, scope)
	}
}

// HasConfigField checks whether a key exists in the config file for the given
// scope.
func (s *ConfigStore) HasConfigField(scope Scope, key string) bool {
	path, err := s.configPath(scope)
	if err != nil {
		return false
	}
	data, err := fsext.ReadFile(path)
	if err != nil {
		return false
	}
	return gjson.Get(string(data), key).Exists()
}

// SetConfigField sets a key/value pair in the config file for the given scope.
// After a successful write, it automatically reloads config to keep in-memory
// state fresh.
func (s *ConfigStore) SetConfigField(scope Scope, key string, value any) error {
	return s.SetConfigFields(scope, map[string]any{key: value})
}

// SetConfigFields sets multiple key/value pairs in the config file for the
// given scope in a single write, after removing the keys in remove, then
// reloads in-memory state from disk.
//
// Use this for arbitrary external edits where the in-memory effect of the
// change is not known ahead of time. The typed mutators (which know exactly
// what changed) go through update instead and skip the reload.
//
// The write is protected by an in-process mutex and a cross-process flock
// to prevent races between concurrent writers in different processes.
func (s *ConfigStore) SetConfigFields(scope Scope, kv map[string]any) error {
	if err := s.atomicEdit(scope, kv, nil); err != nil {
		return err
	}
	s.reloadAfterWrite()
	return nil
}

// atomicEdit deletes, then sets, JSON-path fields in the scope's config file in
// one locked write. It leaves memory and the staleness snapshot to callers.
func (s *ConfigStore) atomicEdit(scope Scope, set map[string]any, del []string) error {
	// Sorted so output is deterministic and overlapping paths apply in order.
	keys := slices.Sorted(maps.Keys(set))
	return s.atomicWrite(scope, func(data []byte) ([]byte, error) {
		v := string(data)
		var err error
		for _, key := range del {
			if v, err = sjson.Delete(v, key); err != nil {
				return nil, fmt.Errorf("failed to delete config field %s: %w", key, err)
			}
		}
		for _, key := range keys {
			// sjson takes a name that is a number for a place in a list, but
			// not where an object is already.
			if section, _, ok := strings.Cut(key, "."); ok && gjson.Get(v, section).Type == gjson.Null {
				if v, err = sjson.SetRaw(v, section, "{}"); err != nil {
					return nil, fmt.Errorf("failed to set config field %s: %w", section, err)
				}
			}
			if v, err = sjson.Set(v, key, set[key]); err != nil {
				return nil, fmt.Errorf("failed to set config field %s: %w", key, err)
			}
		}
		return []byte(v), nil
	})
}

// mutateInMemory applies a copy-on-write change to the config without
// persisting. Under writeMu it clones the live config, lets mutate edit the
// clone, and publishes it. This is the single primitive every in-memory
// config change goes through, so a published Config is never mutated in
// place and readers always see a consistent snapshot.
func (s *ConfigStore) mutateInMemory(mutate func(*Config)) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	nc := s.Config().cloneForWrite()
	mutate(nc)
	s.setConfig(nc)
}

// update applies a copy-on-write change and persists the reported fields.
// mutate edits the clone and returns the JSON-path fields to write to disk;
// because the clone already reflects the change, no reload is needed.
// Returning an empty map publishes the clone without a disk write.
func (s *ConfigStore) update(scope Scope, mutate func(*Config) map[string]any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.updateLocked(scope, mutate)
}

// updateLocked is the lock-free core of update. Caller must hold writeMu.
func (s *ConfigStore) updateLocked(scope Scope, mutate func(*Config) map[string]any) error {
	// Reject a bad scope before the in-memory change is published.
	if _, err := s.configPath(scope); errors.Is(err, ErrInvalidScope) {
		return err
	}
	nc := s.Config().cloneForWrite()
	fields := mutate(nc)
	s.setConfig(nc)
	if len(fields) == 0 {
		return nil
	}
	if err := s.atomicEdit(scope, fields, nil); err != nil {
		return err
	}
	// Refresh the staleness snapshot so the file watcher does not treat
	// our own write as an external change. Safe to touch the snapshot map
	// here because we hold writeMu.
	if path, err := s.configPath(scope); err == nil {
		s.captureStalenessSnapshotLocked(append(slices.Clone(s.loadedPaths), path))
	}
	return nil
}

// OverridePreferredModel sets the preferred model for the given type in
// memory only, without persisting. It is for per-run overrides (such as the
// non-interactive --model flags) that must not be written to the user's
// config file.
func (s *ConfigStore) OverridePreferredModel(modelType SelectedModelType, model SelectedModel) {
	s.mutateInMemory(func(c *Config) {
		if c.Models == nil {
			c.Models = make(map[SelectedModelType]SelectedModel)
		}
		c.Models[modelType] = model
		s.pinPreferredModelLocked(modelType, model)
	})
}

// pinPreferredModelLocked records a model choice made in this instance so
// that a later config reload cannot replace it with a choice made
// somewhere else. Several Crush instances share one global config file, so
// a reload triggered by an unrelated write (a token refresh, say) would
// otherwise import whichever model a sibling instance last selected and
// switch models out from under the user mid-session.
//
// Caller must hold writeMu.
func (s *ConfigStore) pinPreferredModelLocked(modelType SelectedModelType, model SelectedModel) {
	if s.overrides.Models == nil {
		s.overrides.Models = make(map[SelectedModelType]SelectedModel)
	}
	s.overrides.Models[modelType] = model
}

// RemoveConfigField removes a key from the config file for the given scope.
// After a successful write, it automatically reloads config to keep in-memory
// state fresh.
//
// The write is protected by an in-process mutex and a cross-process flock.
func (s *ConfigStore) RemoveConfigField(scope Scope, key string) error {
	if err := s.atomicEdit(scope, nil, []string{key}); err != nil {
		return err
	}
	s.reloadAfterWrite()
	return nil
}

// reloadAfterWrite refreshes in-memory state from disk after a write. The
// write has landed either way, so a failed reload is only logged.
func (s *ConfigStore) reloadAfterWrite() {
	if err := s.autoReload(context.Background()); err != nil {
		slog.Warn("Config file updated but failed to reload in-memory state", "error", err)
	}
}

// SignOut removes everything signing in to a provider stored, and extraFields,
// in one write under the refresh lock.
func (s *ConfigStore) SignOut(ctx context.Context, scope Scope, providerID string, extraFields ...string) error {
	lockCtx, cancel := context.WithTimeout(ctx, refreshLockDeadline)
	defer cancel()
	release, err := lock.File(lockCtx, s.refreshLockPath(providerID))
	if err != nil {
		return fmt.Errorf("acquire refresh lock for provider %s: %w", providerID, err)
	}
	defer release()
	if s.IsManagedProvider(providerID) {
		return fmt.Errorf("sign out of provider %s: %w", providerID, ErrCredentialManaged)
	}

	del := CredentialFields(providerID)
	for _, field := range extraFields {
		del = append(del, ProviderPath(providerID, field))
	}
	if err := s.atomicEdit(scope, nil, del); err != nil {
		return err
	}
	// Drop the unsaved token too, or the next refresh would save it back.
	s.tokenMu.Lock()
	delete(s.pendingPersist, providerID)
	if pc, ok := s.Config().Providers.Get(providerID); ok {
		pc.OAuthToken, pc.APIKey = nil, ""
		s.Config().Providers.Set(providerID, pc)
	}
	s.tokenMu.Unlock()
	s.reloadAfterWrite()
	return nil
}

// UpdatePreferredModel updates the preferred model for the given type and
// persists it to the config file at the given scope. The selected model and
// the recent-models list are written together in a single config write.
//
// The write skips the full disk reparse/reload (which would rebuild the
// provider catalog and agents on every model switch and dominate selection
// latency); agents are refreshed separately by the caller (see
// UpdateAgentModel).
func (s *ConfigStore) UpdatePreferredModel(scope Scope, modelType SelectedModelType, model SelectedModel) error {
	return s.update(scope, func(c *Config) map[string]any {
		return s.updatePreferredModelFields(c, modelType, model)
	})
}

// updatePreferredModelFields builds the fields map for persisting a preferred
// model change. Shared between UpdatePreferredModel and direct updateLocked
// callers (e.g. Load). Caller must hold writeMu.
func (s *ConfigStore) updatePreferredModelFields(c *Config, modelType SelectedModelType, model SelectedModel) map[string]any {
	if c.Models == nil {
		c.Models = make(map[SelectedModelType]SelectedModel)
	}
	c.Models[modelType] = model
	s.pinPreferredModelLocked(modelType, model)

	fields := map[string]any{
		fmt.Sprintf("models.%s", modelType): model,
	}
	if updated, changed := nextRecentModels(c, modelType, model); changed {
		if c.RecentModels == nil {
			c.RecentModels = make(map[SelectedModelType][]SelectedModel)
		}
		c.RecentModels[modelType] = updated
		fields[fmt.Sprintf("recent_models.%s", modelType)] = updated
	}
	return fields
}

// SetCompactMode sets the compact mode setting and persists it.
func (s *ConfigStore) SetCompactMode(scope Scope, enabled bool) error {
	return s.update(scope, func(c *Config) map[string]any {
		c.ensureTUI().CompactMode = enabled
		return map[string]any{"options.tui.compact_mode": enabled}
	})
}

// SetTransparentBackground sets the transparent background setting and persists it.
func (s *ConfigStore) SetTransparentBackground(scope Scope, enabled bool) error {
	return s.update(scope, func(c *Config) map[string]any {
		c.ensureTUI().Transparent = &enabled
		return map[string]any{"options.tui.transparent": enabled}
	})
}

// SetProviderAPIKey stores an API key or OAuth token as the provider's
// credential. A provider holds exactly one: a login replaces the key, and a
// key removes the login.
func (s *ConfigStore) SetProviderAPIKey(scope Scope, providerID string, apiKey any) error {
	// Reject a bad scope before waiting for the refresh lock.
	if _, err := s.configPath(scope); err != nil {
		return err
	}
	var set map[string]any
	var del []string
	var apply func(*ProviderConfig)
	_, isToken := apiKey.(*oauth.Token)
	switch v := apiKey.(type) {
	case string:
		set = map[string]any{ProviderPath(providerID, "api_key"): v}
		del = CredentialFields(providerID)
		apply = func(pc *ProviderConfig) {
			pc.APIKey = v
			pc.OAuthToken, pc.ChatGPTModels, pc.GrokModels = nil, nil, nil
		}
	case *oauth.Token:
		set = tokenFields(providerID, v)
		if providerID == string(catwalk.InferenceProviderOpenAI) {
			del = []string{ProviderPath(providerID, "api_key")}
		}
		apply = func(pc *ProviderConfig) {
			*pc = withToken(*pc, providerID, v)
			if providerID == string(catwalk.InferenceProviderOpenAI) {
				pc.APIKey = ""
			}
		}
	default:
		return fmt.Errorf("unsupported credential type for provider %s", providerID)
	}

	// Under the refresh lock, so a refresh in flight cannot write the old login back over this.
	if err := s.withRefreshLock(providerID, func() error {
		if err := s.atomicEdit(scope, set, del); err != nil {
			return fmt.Errorf("failed to save credential to config file: %w", err)
		}
		// Published after the reload, which re-derives catalog defaults such as a key template.
		s.reloadAfterWrite()
		return s.publishCredential(providerID, apply)
	}); err != nil {
		return err
	}

	// After authenticating with Hyper, re-fetch the provider catalog so
	// the latest models are available without restarting.
	if providerID == "hyper" {
		if refetchErr := s.RefetchHyperProvider(context.Background()); refetchErr != nil {
			slog.Warn("Failed to refetch Hyper provider after auth", "error", refetchErr)
		}
	}
	// After authenticating with a ChatGPT account, fetch the Codex model
	// catalog the subscription grants and persist it so the models
	// dialog can offer it beside the API-key catalog.
	if providerID == string(catwalk.InferenceProviderOpenAI) && isToken {
		s.refetchOpenAIModels(context.Background(), scope)
	}
	// Same for a Grok account: fetch the model catalog the Grok plan
	// grants and persist it.
	if providerID == string(catwalk.InferenceProviderXAI) && isToken {
		s.refetchGrokModels(context.Background(), scope)
	}
	// A provider whose catalog sits behind its login lists no models until
	// signed in, so read the catalog now rather than at the next start.
	if pc, ok := s.Config().Providers.Get(providerID); isToken && ok && pc.Catalog != nil {
		s.refetchCatalog(providerID, pc)
	}
	return nil
}

// refetchCatalog reads a provider's declared model catalog with its fresh
// credential and keeps the result in memory. A failure leaves the existing
// models in place and the login still succeeds.
func (s *ConfigStore) refetchCatalog(providerID string, pc ProviderConfig) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	models, err := discover.Catalog(ctx, discover.CatalogConfig{
		ID:       cmp.Or(pc.ID, providerID),
		Spec:     pc.Catalog,
		BaseURL:  pc.BaseURL,
		Bearer:   pc.OAuthToken.AccessToken,
		Headers:  pc.ExtraHeaders,
		Existing: pc.Models,
	}, s.Resolver())
	if err != nil {
		slog.Warn("Failed to fetch provider model catalog after sign-in", "provider", providerID, "error", err)
		return
	}
	pc.Models = models
	s.Config().Providers.Set(providerID, pc)
}

// publishCredential applies a new credential to the live provider config,
// creating it from the known catalog if needed. Under tokenMu so a disk
// adoption that read the previous credential cannot overwrite it.
func (s *ConfigStore) publishCredential(providerID string, apply func(*ProviderConfig)) error {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	pc, ok := s.Config().Providers.Get(providerID)
	if !ok {
		i := slices.IndexFunc(s.knownProviders, func(p catwalk.Provider) bool { return string(p.ID) == providerID })
		if i < 0 {
			return fmt.Errorf("provider with ID %s not found in known providers", providerID)
		}
		known := s.knownProviders[i]
		pc = ProviderConfig{
			ID:           providerID,
			Name:         known.Name,
			BaseURL:      known.APIEndpoint,
			Type:         known.Type,
			ExtraHeaders: make(map[string]string),
			ExtraParams:  make(map[string]string),
			Models:       known.Models,
		}
	}
	apply(&pc)
	s.Config().Providers.Set(providerID, pc)
	// The new credential supersedes an unsaved refreshed token.
	delete(s.pendingPersist, providerID)
	return nil
}

// fetchOpenAIModels fetches the ChatGPT model catalog from the Codex
// backend. A package variable so tests can stub the network call,
// matching how the catwalk and hyper syncers are swappable globals.
var fetchOpenAIModels = openai.Models

// refetchOpenAIModels stores the Codex model catalog the ChatGPT plan
// grants next to the provider's API-key models. Best effort: a failure
// leaves the existing catalog in place and the login still succeeds.
func (s *ConfigStore) refetchOpenAIModels(ctx context.Context, scope Scope) {
	const providerID = string(catwalk.InferenceProviderOpenAI)
	// The models endpoint rejects a stale token with a 401.
	token := s.freshOAuthToken(ctx, scope, providerID)
	if token == nil {
		return
	}
	models, err := fetchOpenAIModels(ctx, token)
	if err != nil {
		slog.Warn("Failed to fetch ChatGPT model catalog after auth", "error", err)
		return
	}
	if err := s.update(scope, func(c *Config) map[string]any {
		p, ok := c.Providers.Get(providerID)
		if !ok {
			return nil
		}
		p.ChatGPTModels = models
		c.Providers.Set(providerID, p)
		return map[string]any{
			"providers.openai.chatgpt_models": models,
		}
	}); err != nil {
		slog.Warn("Failed to persist ChatGPT model catalog", "error", err)
	}
}

// RefetchOpenAIChatGPTModels fills in the ChatGPT model catalog when the
// OpenAI provider is signed in but has none — because the fetch at login
// time failed, or the credentials predate the catalog. A no-op once the
// catalog exists, so callers can invoke it freely on model updates: an
// existing catalog is refreshed at startup instead, when Catwalk delivers
// a new one (see Load).
func (s *ConfigStore) RefetchOpenAIChatGPTModels(ctx context.Context) {
	cfg := s.Config()
	pc, ok := cfg.Providers.Get(string(catwalk.InferenceProviderOpenAI))
	if !ok || pc.OAuthToken == nil || len(pc.ChatGPTModels) > 0 {
		return
	}
	s.refetchOpenAIModels(ctx, ScopeGlobal)
}

// fetchGrokModels fetches the Grok model catalog from the xAI API. A
// package variable so tests can stub the network call, matching how the
// catwalk and hyper syncers are swappable globals.
var fetchGrokModels = grok.Models

// refetchGrokModels stores the model catalog the Grok plan grants next
// to the provider's API-key models. Best effort: a failure leaves the
// existing catalog in place and the login still succeeds.
func (s *ConfigStore) refetchGrokModels(ctx context.Context, scope Scope) {
	const providerID = string(catwalk.InferenceProviderXAI)
	// The models endpoint rejects a stale token with a 401.
	token := s.freshOAuthToken(ctx, scope, providerID)
	if token == nil {
		return
	}
	models, err := fetchGrokModels(ctx, token)
	if err != nil {
		slog.Warn("Failed to fetch Grok model catalog after auth", "error", err)
		return
	}
	if err := s.update(scope, func(c *Config) map[string]any {
		p, ok := c.Providers.Get(providerID)
		if !ok {
			return nil
		}
		p.GrokModels = models
		c.Providers.Set(providerID, p)
		return map[string]any{
			"providers.xai.grok_models": models,
		}
	}); err != nil {
		slog.Warn("Failed to persist Grok model catalog", "error", err)
	}
}

// RefetchGrokModels fills in the Grok model catalog when the xAI
// provider is signed in but has none — because the fetch at login time
// failed, or the credentials predate the catalog. A no-op once the
// catalog exists, so callers can invoke it freely on model updates: an
// existing catalog is refreshed at startup instead, when Catwalk
// delivers a new one (see Load).
func (s *ConfigStore) RefetchGrokModels(ctx context.Context) {
	cfg := s.Config()
	pc, ok := cfg.Providers.Get(string(catwalk.InferenceProviderXAI))
	if !ok || pc.OAuthToken == nil || len(pc.GrokModels) > 0 {
		return
	}
	s.refetchGrokModels(ctx, ScopeGlobal)
}

// RefreshOAuthToken refreshes the OAuth token for the given provider.
//
// Providers like Hyper rotate refresh tokens: each exchange consumes the
// caller's refresh token, issues a new pair, and revokes the old one. If
// two crush instances (or two goroutines) refresh concurrently with the
// same stored refresh token, the second exchange reuses an already-revoked
// token, trips the provider's reuse detection, and revokes the entire
// token family. Both are then left with dead tokens even though each
// refresh "succeeded".
//
// To prevent that, refreshes are single-flighted at two levels:
//
//   - In-process: refreshSF collapses concurrent goroutines for the same
//     provider into one attempt.
//   - Cross-process: a per-provider advisory lock is held across the whole
//     read-decide-exchange-write cycle, so only one process exchanges at a
//     time. A process that acquires the lock after a peer rotated finds the
//     peer's refresh token on disk and uses it instead of its own.
//
// A credential issued within refreshCooldown is left alone, since a renewal
// that just happened answers this request too. Use RefreshRejectedOAuthToken
// when a request was refused, so that cooldown does not apply.
func (s *ConfigStore) RefreshOAuthToken(ctx context.Context, scope Scope, providerID string) error {
	if s.IsManagedProvider(providerID) {
		// Exchanging a refresh token here would race the external owner,
		// which is the only party allowed to rotate this credential.
		return managedRefreshError(providerID)
	}
	key := fmt.Sprintf("%d\x00%s", scope, providerID)
	_, err, _ := s.refreshSF.Do(key, func() (any, error) {
		return nil, s.refreshOAuthTokenLocked(ctx, scope, providerID, nil)
	})
	return err
}

// RefreshRejectedOAuthToken renews the credential after a provider refused
// rejected, the token the failed request was sent with.
//
// Several requests in flight on the same token tend to fail together, and
// each asks for a renewal. Only the first should exchange: by the time the
// others get here the live token differs from the one they were refused
// with, so they report success and retry with it. A request refused on the
// live token itself is always renewed, however recently that token was
// issued, because the provider has just said it is no good.
func (s *ConfigStore) RefreshRejectedOAuthToken(ctx context.Context, scope Scope, providerID string, rejected *oauth.Token) error {
	if s.IsManagedProvider(providerID) {
		return managedRefreshError(providerID)
	}
	if rejected == nil {
		return s.RefreshOAuthToken(ctx, scope, providerID)
	}
	key := fmt.Sprintf("%d\x00%s\x00rejected\x00%s", scope, providerID, oauth.FingerprintSecret(rejected.AccessToken))
	_, err, _ := s.refreshSF.Do(key, func() (any, error) {
		return nil, s.refreshOAuthTokenLocked(ctx, scope, providerID, rejected)
	})
	return err
}

// ErrNoLogin is returned for refreshing the login of a provider that is
// unknown or not signed in.
var ErrNoLogin = errors.New("no login to refresh")

// liveToken returns the provider's in-memory OAuth token.
func (s *ConfigStore) liveToken(providerID string) (*oauth.Token, error) {
	providerConfig, exists := s.Config().Providers.Get(providerID)
	if !exists {
		return nil, fmt.Errorf("%w: provider %s not found", ErrNoLogin, providerID)
	}
	if providerConfig.OAuthToken == nil {
		return nil, fmt.Errorf("%w: provider %s does not have an OAuth token", ErrNoLogin, providerID)
	}
	return providerConfig.OAuthToken, nil
}

// refreshOAuthTokenLocked performs the cross-process single-flighted
// refresh. It is invoked through refreshSF. When rejected is set, the
// refresh answers a refused request; see RefreshRejectedOAuthToken.
func (s *ConfigStore) refreshOAuthTokenLocked(ctx context.Context, scope Scope, providerID string, rejected *oauth.Token) error {
	if _, err := s.configPath(scope); errors.Is(err, ErrInvalidScope) {
		return err
	}
	entryToken, err := s.liveToken(providerID)
	if err != nil {
		return err
	}
	slog.Info("Refreshing OAuth token",
		"provider", providerID,
		"refresh_token", entryToken.Fingerprint(),
		"expires_in_s", entryToken.ExpiresInSeconds(),
		"after_rejection", rejected != nil)

	// Acquire the per-provider cross-process refresh lock. This is a
	// dedicated lock file, not the config-write lock, and it does not take
	// s.mu, so the network exchange below cannot stall unrelated config
	// operations. The deadline exceeds the exchange timeout so that a peer
	// mid-exchange has time to publish a token we can adopt. Lock ordering:
	// the refresh lock is always taken before the config-write lock (via
	// SetConfigFields), never the reverse, so no deadlock is possible.
	lockCtx, cancel := context.WithTimeout(ctx, refreshLockDeadline)
	defer cancel()
	release, lockErr := lock.File(lockCtx, s.refreshLockPath(providerID))
	if lockErr != nil {
		if err := ctx.Err(); err != nil {
			// The caller went away (shutdown, say) while we waited.
			return fmt.Errorf("refresh OAuth token for provider %s: %w", providerID, err)
		}
		if _, pending := s.pendingToken(providerID); pending {
			// Disk is stale for this provider until our own token is
			// saved, so there is nothing safe to adopt from it.
			return fmt.Errorf("acquire refresh lock for provider %s: %w", providerID, lockErr)
		}
		// Could not acquire the lock (peer wedged or deadline hit). Prefer a
		// usable token already on disk over forcing our own exchange, which
		// would risk reusing a rotated refresh token.
		diskToken, readErr := s.usableDiskToken(scope, providerID, entryToken)
		if readErr != nil {
			return fmt.Errorf("acquire refresh lock for provider %s: %w (and could not read the config file: %v)", providerID, lockErr, readErr)
		}
		if diskToken != nil {
			slog.Warn("Refresh lock unavailable; adopting token from disk", "provider", providerID, "error", lockErr)
			s.applyTokenIfUnchanged(providerID, entryToken, diskToken)
			return nil
		}
		return fmt.Errorf("acquire refresh lock for provider %s: %w", providerID, lockErr)
	}
	defer release()

	// The provider may have become managed while we queued for the lock.
	// Its owner is the only party allowed to rotate it, and disk and any
	// unsaved token are no longer its source of truth.
	if s.IsManagedProvider(providerID) {
		return managedRefreshError(providerID)
	}

	// Another goroutine in this process may have replaced the credential
	// while we waited, so decide against the live token, not the one we
	// saw on the way in.
	if entryToken, err = s.liveToken(providerID); err != nil {
		return err
	}

	// A token we exchanged earlier but failed to save is newer than
	// anything on disk, and the refresh token disk holds is already
	// retired. Save it before anything else, and do not go near disk or
	// the provider until that works.
	if _, pending := s.pendingToken(providerID); pending {
		if err := s.retryPendingPersistLocked(providerID); err != nil {
			return fmt.Errorf("refresh OAuth token for provider %s: an earlier refreshed token is still unsaved: %w", providerID, err)
		}
		if entryToken, err = s.liveToken(providerID); err != nil {
			return err
		}
	}

	// An API key that another session saved in place of the login wins over
	// the token we still hold, so take the key instead of overwriting it.
	if s.HasConfigField(scope, ProviderPath(providerID, "api_key")) &&
		!s.HasConfigField(scope, ProviderPath(providerID, "oauth")) {
		if err := s.autoReload(ctx); err != nil {
			return fmt.Errorf("refresh OAuth token for provider %s: load the API key that replaced it: %w", providerID, err)
		}
		if _, err := s.liveToken(providerID); err != nil {
			slog.Info("Not refreshing OAuth token; an API key replaced it", "provider", providerID)
			return nil
		}
	}
	// A reload that read disk before a sign-out can resurrect the token in memory, so disk decides.
	switch onDisk, err := s.diskHoldsLogin(providerID); {
	case err != nil:
		return fmt.Errorf("refresh OAuth token for provider %s: cannot tell whether it was signed out: %w", providerID, err)
	case !onDisk:
		slog.Info("Not refreshing OAuth token; the login was removed from disk", "provider", providerID)
		s.applyTokenIfUnchanged(providerID, entryToken, nil)
		return fmt.Errorf("refresh OAuth token for provider %s: %w", providerID, ErrSignedOut)
	}

	// Now that we hold the lock, disk is the authority on which credential
	// is current: a peer may have rotated ours away while we waited. A
	// failed read is not the same as "nothing newer", because spending our
	// own refresh token after a peer rotated it revokes the whole family.
	// So when disk cannot be read, nothing is exchanged.
	diskToken, readErr := s.newerDiskToken(scope, providerID, entryToken)
	if readErr != nil {
		return fmt.Errorf("refresh OAuth token for provider %s: cannot tell whether another session rotated it: %w", providerID, readErr)
	}
	// Disk may hold the very access token the provider just refused, under
	// a refresh token a peer rotated. Adopting it would not repair
	// anything, so spend its refresh token instead.
	diskHoldsRejected := rejected != nil && diskToken != nil && diskToken.AccessToken == rejected.AccessToken
	if diskToken != nil && !diskToken.IsExpired() && !diskHoldsRejected {
		slog.Info("Adopting token refreshed by another session",
			"provider", providerID,
			"refresh_token", entryToken.Fingerprint(),
			"new_refresh_token", diskToken.Fingerprint())
		s.applyTokenIfUnchanged(providerID, entryToken, diskToken)
		return nil
	}

	if diskHoldsRejected {
		slog.Info("Disk holds the rejected access token; exchanging its refresh token",
			"provider", providerID,
			"refresh_token", diskToken.Fingerprint())
	} else if rejected != nil {
		// The request was refused on rejected. If that is no longer the
		// live credential, someone has already replaced it and the retry
		// should simply use the replacement.
		if entryToken.AccessToken != rejected.AccessToken {
			slog.Info("Skipping OAuth refresh; the rejected credential was already replaced",
				"provider", providerID,
				"refresh_token", entryToken.Fingerprint())
			return nil
		}
	} else if diskToken == nil && entryToken.JustIssued(refreshCooldown) && !entryToken.IsExpired() {
		// A renewal that already happened moments ago answers this one.
		// The triggers that ask for a refresh do not coordinate with each
		// other, so several routinely arrive just after a renewal landed.
		// Rotating again would retire a credential the other sessions have
		// not read yet.
		slog.Info("Skipping OAuth refresh; the credential was just issued",
			"provider", providerID,
			"refresh_token", entryToken.Fingerprint(),
			"expires_in_s", entryToken.ExpiresInSeconds())
		return nil
	}

	// The refresh token to spend is the one disk holds when it differs
	// from ours: a peer rotated, and ours is already retired.
	spend := entryToken
	if diskToken != nil {
		slog.Info("Exchanging with refresh token rotated by another session",
			"provider", providerID,
			"refresh_token", diskToken.Fingerprint())
		spend = diskToken
	}

	// Admission under tokenMu: refused once the provider is managed, and
	// otherwise registered so a push waits for this exchange (and the
	// publish that follows it) before marking the provider managed.
	release, admitted := s.admitExchange(providerID)
	if !admitted {
		return managedRefreshError(providerID)
	}
	defer release()
	refreshedToken, refreshErr := s.exchangeDetached(ctx, providerID, spend.RefreshToken)
	if refreshErr != nil {
		// The exchange may have failed because a peer rotated the refresh
		// token in a window we did not cover. Re-check disk, still under
		// the lock: adopt a usable token, or retry once with the peer's
		// newer refresh token.
		peerToken, readErr := s.newerDiskToken(scope, providerID, spend)
		if readErr != nil {
			return fmt.Errorf("failed to refresh OAuth token for provider %s: %w (and could not read the config file: %v)", providerID, refreshErr, readErr)
		}
		if peerToken != nil {
			if !peerToken.IsExpired() {
				slog.Info("Adopting token refreshed by another session after exchange failure", "provider", providerID)
				s.applyTokenIfUnchanged(providerID, entryToken, peerToken)
				return nil
			}
			if peerToken.RefreshToken != spend.RefreshToken {
				if s.IsManagedProvider(providerID) {
					return managedRefreshError(providerID)
				}
				slog.Info("Retrying exchange with refresh token rotated by another session", "provider", providerID)
				spend = peerToken
				refreshedToken, refreshErr = s.exchangeDetached(ctx, providerID, spend.RefreshToken)
			}
		}
	}
	if refreshErr != nil {
		return fmt.Errorf("failed to refresh OAuth token for provider %s: %w", providerID, refreshErr)
	}

	slog.Info("Successfully refreshed OAuth token",
		"provider", providerID,
		"refresh_token", spend.Fingerprint(),
		"new_refresh_token", refreshedToken.Fingerprint(),
		"rotated", refreshedToken.RefreshToken != spend.RefreshToken,
		"expires_in", refreshedToken.ExpiresIn)
	s.persistThenPublishLocked(scope, providerID, refreshedToken, spend)
	return nil
}

// persistThenPublishLocked saves a freshly exchanged token and then makes
// it the live credential. The caller holds the refresh lock, and every
// other credential write (an interactive login, another refresh) takes it
// too, so nothing can have replaced the credential since the exchange.
//
// Disk comes first so that peers, which read disk, never see a credential
// older than the one in use here. If the save fails the token is published
// anyway, because the provider has already retired the refresh token we
// spent and this is the only copy of its replacement. The provider is then
// marked pending, and every later refresh or adoption retries the save
// before touching disk or the provider.
func (s *ConfigStore) persistThenPublishLocked(scope Scope, providerID string, token, spent *oauth.Token) {
	err := s.writeTokenFields(scope, providerID, token)

	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	if s.IsManagedProvider(providerID) {
		// Became managed mid-exchange. The token is still the user's own
		// credential, saved above for when the provider stops being
		// managed, but it is neither published nor kept pending.
		delete(s.pendingPersist, providerID)
		if err != nil {
			slog.Warn("Could not save a token refreshed just before the provider became managed",
				"provider", providerID, "error", err)
		}
		return
	}
	if providerConfig, ok := s.Config().Providers.Get(providerID); ok {
		s.setTokenLocked(providerConfig, providerID, token)
	}
	if err == nil {
		delete(s.pendingPersist, providerID)
		return
	}
	if s.pendingPersist == nil {
		s.pendingPersist = make(map[string]pendingToken)
	}
	s.pendingPersist[providerID] = pendingToken{scope: scope, token: token}
	slog.Error("Refreshed OAuth token could not be saved; keeping it in memory and retrying the save on the next refresh",
		"provider", providerID,
		"new_refresh_token", token.Fingerprint(),
		"rotated", token.RefreshToken != spent.RefreshToken,
		"error", err)
}

// pendingToken is a refreshed token that is live in memory but not yet on
// disk.
type pendingToken struct {
	scope Scope
	token *oauth.Token
}

// pendingToken reports the provider's unsaved refreshed token, if any.
func (s *ConfigStore) pendingToken(providerID string) (pendingToken, bool) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	p, ok := s.pendingPersist[providerID]
	return p, ok
}

// retryPendingPersistLocked tries again to save the provider's unsaved
// refreshed token. The caller holds the refresh lock.
func (s *ConfigStore) retryPendingPersistLocked(providerID string) error {
	p, ok := s.pendingToken(providerID)
	if !ok {
		return nil
	}
	if err := s.writeTokenFields(p.scope, providerID, p.token); err != nil {
		slog.Warn("Still could not save refreshed OAuth token", "provider", providerID, "error", err)
		return err
	}
	s.tokenMu.Lock()
	if cur, ok := s.pendingPersist[providerID]; ok && cur.token == p.token {
		delete(s.pendingPersist, providerID)
	}
	s.tokenMu.Unlock()
	slog.Info("Saved previously unsaved refreshed OAuth token",
		"provider", providerID,
		"refresh_token", p.token.Fingerprint())
	return nil
}

// retryPendingPersist takes the refresh lock and retries a pending save.
func (s *ConfigStore) retryPendingPersist(ctx context.Context, providerID string) error {
	lockCtx, cancel := context.WithTimeout(ctx, credentialWriteLockDeadline)
	defer cancel()
	release, err := lock.File(lockCtx, s.refreshLockPath(providerID))
	if err != nil {
		return fmt.Errorf("acquire refresh lock for provider %s: %w", providerID, err)
	}
	defer release()
	return s.retryPendingPersistLocked(providerID)
}

// writeTokenFields persists token as the provider's credential. A --clean
// start saves it back to the file its login came from as well, since the
// refresh token that file holds has just been spent.
func (s *ConfigStore) writeTokenFields(scope Scope, providerID string, token *oauth.Token) error {
	fields := tokenFields(providerID, token)
	if path := cleanLoginsPath(); path != "" && scope == ScopeGlobal {
		// The token is still saved for this session below; failing here only
		// means other sessions must sign in again, so it does not fail the
		// refresh.
		if err := saveLoginBack(path, providerID, fields); err != nil {
			slog.Warn("Failed to save a refreshed login back for other sessions", "provider", providerID, "path", path, "error", err)
		}
	}
	if s.persistTokenFields != nil {
		return s.persistTokenFields(scope, fields)
	}
	return s.SetConfigFields(scope, fields)
}

// tokenFields builds the config fields that persist an OAuth token. The
// OpenAI provider does not mirror the access token into api_key so a
// manually entered API key can coexist with the ChatGPT login.
func tokenFields(providerID string, token *oauth.Token) map[string]any {
	fields := map[string]any{
		ProviderPath(providerID, "oauth"): token,
	}
	if providerID != string(catwalk.InferenceProviderOpenAI) {
		fields[ProviderPath(providerID, "api_key")] = token.AccessToken
	}
	return fields
}

// WaitForTokenChange blocks until SignalAuthComplete is called for the
// given provider or the context is cancelled. It is used by OnAuthRefresh
// callbacks to wait for interactive re-authentication to complete before
// retrying a failed request. The channel is created atomically with the
// wait registration so a concurrent SignalAuthComplete cannot miss it.
func (s *ConfigStore) WaitForTokenChange(ctx context.Context, providerID string) error {
	s.authSignalMu.Lock()
	ch, ok := s.authSignals[providerID]
	if !ok {
		ch = make(chan struct{})
		if s.authSignals == nil {
			s.authSignals = make(map[string]chan struct{})
		}
		s.authSignals[providerID] = ch
	}
	s.authSignalMu.Unlock()

	select {
	case <-ch:
		// Remove the consumed signal so a subsequent
		// SignalAuthComplete does not close an already-closed
		// channel.
		s.authSignalMu.Lock()
		if s.authSignals[providerID] == ch {
			delete(s.authSignals, providerID)
		}
		s.authSignalMu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SignalAuthComplete unblocks any goroutine waiting in WaitForTokenChange
// for the given provider. If no waiter exists yet, it pre-creates and
// immediately closes the channel so a subsequent WaitForTokenChange
// returns without blocking. This eliminates the race where the signal
// fires before the waiter registers.
func (s *ConfigStore) SignalAuthComplete(providerID string) {
	s.authSignalMu.Lock()
	defer s.authSignalMu.Unlock()
	if ch, ok := s.authSignals[providerID]; ok {
		delete(s.authSignals, providerID)
		select {
		case <-ch:
			// Already closed by a previous signal; nothing to do.
		default:
			close(ch)
		}
	} else {
		// No waiter yet. Pre-create a closed channel so the next
		// WaitForTokenChange returns immediately.
		if s.authSignals == nil {
			s.authSignals = make(map[string]chan struct{})
		}
		ch := make(chan struct{})
		close(ch)
		s.authSignals[providerID] = ch
	}
}

// AdoptNewerDiskToken reconciles the in-memory OAuth token for a provider
// with the copy on disk, adopting the peer's credential when it is newer
// and still usable. It reports whether anything was adopted.
//
// A session that has sat idle still holds whatever token it loaded when it
// started, which a peer may have rotated away hours ago. Deciding anything
// from that stale snapshot is what makes a retired refresh token get
// presented to a provider that rotates them, and presenting a retired one
// costs the whole token family rather than just the attempt. Consulting
// disk first means the decision is made against the credential that is
// actually current, and costs one file read.
//
// Adoption is compare-and-swap: if the live credential changed while disk
// was being read (a refresh or a sign-in landed), it is left alone.
func (s *ConfigStore) AdoptNewerDiskToken(scope Scope, providerID string) (bool, error) {
	if s.IsManagedProvider(providerID) {
		// The external owner is the only source of truth.
		return false, nil
	}
	providerConfig, exists := s.Config().Providers.Get(providerID)
	if !exists || providerConfig.OAuthToken == nil {
		return false, nil
	}
	if _, pending := s.pendingToken(providerID); pending {
		// Our unsaved token is newer than anything on disk. Try the save
		// again, and adopt nothing either way.
		return false, s.retryPendingPersist(context.Background(), providerID)
	}
	observed := providerConfig.OAuthToken
	diskToken, err := s.usableDiskToken(scope, providerID, observed)
	if err != nil || diskToken == nil {
		return false, err
	}
	if s.beforeAdoptApply != nil {
		s.beforeAdoptApply()
	}
	if !s.applyTokenIfUnchanged(providerID, observed, diskToken) {
		slog.Info("Not adopting token from disk; the credential changed while reading it", "provider", providerID)
		return false, nil
	}
	slog.Info("Adopted token refreshed by another session",
		"provider", providerID,
		"refresh_token", observed.Fingerprint(),
		"new_refresh_token", diskToken.Fingerprint(),
		"expires_in_s", diskToken.ExpiresInSeconds())
	return true, nil
}

// AdoptPeerRefreshedToken looks for a usable credential published by
// another session, for use after our own exchange came back rejected. It
// reports whether one was adopted.
//
// A rejected exchange reads as a revoked credential, but it has a second
// cause that looks identical: a peer rotated the family in a window we did
// not cover, and its replacement had not reached disk by the time we looked.
// Waiting for the refresh lock lets an exchange that is still in flight
// finish and publish, which separates the two. The difference matters,
// because one of them costs the user an interactive sign-in and the other
// costs a file read.
//
// The read and the apply both happen while the lock is held, and the apply
// is compare-and-swap, so a credential that changed in the meantime is
// never rolled back to what disk held when we looked.
func (s *ConfigStore) AdoptPeerRefreshedToken(ctx context.Context, scope Scope, providerID string) (bool, error) {
	if s.IsManagedProvider(providerID) {
		return false, nil
	}
	providerConfig, exists := s.Config().Providers.Get(providerID)
	if !exists || providerConfig.OAuthToken == nil {
		return false, nil
	}
	observed := providerConfig.OAuthToken

	lockCtx, cancel := context.WithTimeout(ctx, refreshLockDeadline)
	defer cancel()
	release, err := lock.File(lockCtx, s.refreshLockPath(providerID))
	if err != nil {
		return false, fmt.Errorf("acquire refresh lock for provider %s: %w", providerID, err)
	}
	defer release()

	if _, pending := s.pendingToken(providerID); pending {
		// Our unsaved token is newer than anything on disk. Try the save
		// again, and adopt nothing either way.
		return false, s.retryPendingPersistLocked(providerID)
	}

	diskToken, err := s.usableDiskToken(scope, providerID, observed)
	if err != nil || diskToken == nil {
		return false, err
	}
	if s.beforeAdoptApply != nil {
		s.beforeAdoptApply()
	}
	if !s.applyTokenIfUnchanged(providerID, observed, diskToken) {
		slog.Info("Not adopting token from disk; the credential changed while reading it", "provider", providerID)
		return false, nil
	}
	slog.Info("Adopted token refreshed by another session after our exchange was rejected",
		"provider", providerID,
		"refresh_token", observed.Fingerprint(),
		"new_refresh_token", diskToken.Fingerprint(),
		"expires_in_s", diskToken.ExpiresInSeconds())
	return true, nil
}

// newerDiskToken returns the on-disk token for the provider when it
// supersedes entryToken, meaning another session (possibly in another
// process) has replaced the credential. It returns nil when disk holds
// nothing newer, and an error when disk could not be read, which callers
// must not mistake for "nothing newer".
//
// Rotation is judged by refresh-token identity. Every exchange this process
// makes is written to disk before the refresh lock is released, so a
// different refresh token on disk can only have been put there afterwards
// by someone else, and ours is the one that is retired. Expiry times are
// not consulted for that decision: a peer's token may well have been issued
// with a shorter lifetime than ours. Only when the refresh tokens match
// (providers like Copilot that never rotate them) does expiry decide which
// access token is the newer one.
//
// The result may itself be expired: providers that rotate refresh tokens
// invalidate ours the moment a peer refreshes, so the peer's refresh token
// is the only one the provider will still accept even after its access
// token ages out. Callers decide whether to adopt the token wholesale or
// merely spend its refresh token.
func (s *ConfigStore) newerDiskToken(scope Scope, providerID string, entryToken *oauth.Token) (*oauth.Token, error) {
	diskToken, err := s.loadTokenFromDisk(scope, providerID)
	if err != nil {
		slog.Warn("Failed to read token from config file", "provider", providerID, "error", err)
		return nil, err
	}
	if diskToken == nil {
		return nil, nil
	}
	if diskToken.RefreshToken == "" && entryToken.RefreshToken != "" {
		// Adopting would strand us with no way to refresh later, and
		// there is nothing to spend on an exchange.
		return nil, nil
	}
	if diskToken.RefreshToken != entryToken.RefreshToken {
		return diskToken, nil
	}
	if diskToken.AccessToken == entryToken.AccessToken || diskToken.ExpiresAt <= entryToken.ExpiresAt {
		return nil, nil
	}
	return diskToken, nil
}

// usableDiskToken returns the on-disk token only when it supersedes
// entryToken and is still valid, meaning it can be adopted as-is with no
// exchange at all.
func (s *ConfigStore) usableDiskToken(scope Scope, providerID string, entryToken *oauth.Token) (*oauth.Token, error) {
	diskToken, err := s.newerDiskToken(scope, providerID, entryToken)
	if err != nil || diskToken == nil || diskToken.IsExpired() {
		return nil, err
	}
	return diskToken, nil
}

// rejectedRefreshTokenTTL is how long a refused refresh token is answered
// from memory. It is short so one mistaken refusal cannot outlast an outage.
const rejectedRefreshTokenTTL = 5 * time.Minute

type rejectedRefresh struct {
	err   error
	until time.Time
}

// exchangeDetached performs a token exchange on a context detached from
// the caller's, with a budget of its own.
//
// A successful exchange rotates the credential at the provider, so
// abandoning one halfway retires the refresh token we presented and leaves
// its replacement nowhere. That costs an interactive sign-in, and it costs
// it for every session sharing the account rather than only the one that
// gave up. Callers ask for a refresh from whatever happens to be running
// at the time (a turn that can end, a panel poll with seconds to spend),
// and their deadlines are the right bound on how long to wait for the
// refresh lock, never on whether an exchange already in flight may finish.
func (s *ConfigStore) exchangeDetached(ctx context.Context, providerID, refreshToken string) (*oauth.Token, error) {
	// Until the request goes out nothing has been spent, so a caller that
	// has gone away (shutdown, say) still gets to stop us here.
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("not starting token exchange for provider %s: %w", providerID, err)
	}
	exchangeCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx), TokenExchangeTimeout)
	defer cancel()
	return s.exchange(exchangeCtx, providerID, refreshToken)
}

// exchange performs the provider-specific OAuth token exchange, answering
// from memory for a refresh token the provider recently refused.
func (s *ConfigStore) exchange(ctx context.Context, providerID, refreshToken string) (*oauth.Token, error) {
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	s.rejectedMu.Lock()
	rejected, ok := s.rejectedRefreshTokens[refreshToken]
	if ok && !now().Before(rejected.until) {
		delete(s.rejectedRefreshTokens, refreshToken)
		ok = false
	}
	s.rejectedMu.Unlock()
	if ok {
		return nil, rejected.err
	}
	token, err := s.exchangeWithProvider(ctx, providerID, refreshToken)
	var exchangeErr *oauth.TokenExchangeError
	if errors.As(err, &exchangeErr) && exchangeErr.IsRefreshTokenRevoked() {
		s.rejectedMu.Lock()
		if s.rejectedRefreshTokens == nil {
			s.rejectedRefreshTokens = make(map[string]rejectedRefresh)
		}
		s.rejectedRefreshTokens[refreshToken] = rejectedRefresh{err: err, until: now().Add(rejectedRefreshTokenTTL)}
		s.rejectedMu.Unlock()
	}
	return token, err
}

// exchangeWithProvider calls the provider's token endpoint. Tests may
// override it via the exchangeToken field.
func (s *ConfigStore) exchangeWithProvider(ctx context.Context, providerID, refreshToken string) (*oauth.Token, error) {
	if s.exchangeToken != nil {
		return s.exchangeToken(ctx, providerID, refreshToken)
	}
	switch providerID {
	case string(catwalk.InferenceProviderCopilot):
		return copilot.RefreshToken(ctx, refreshToken)
	case string(catwalk.InferenceProviderOpenAI):
		return openai.RefreshToken(ctx, refreshToken)
	case string(catwalk.InferenceProviderXAI):
		return grok.RefreshToken(ctx, refreshToken)
	case hyperp.Name:
		return hyper.ExchangeToken(ctx, refreshToken)
	default:
		// A provider declared in config drives its own refresh from the
		// OAuth block that declared it, so plugins need no code here.
		if pc, ok := s.Config().Providers.Get(providerID); ok && pc.DeclaresOAuth() {
			return generic.RefreshToken(ctx, pc.Auth, refreshToken)
		}
		return nil, fmt.Errorf("OAuth refresh not supported for provider %s", providerID)
	}
}

// withRefreshLock runs fn while holding the per-provider cross-process
// refresh lock, so a credential write cannot interleave with a peer's
// token exchange. Acquisition is best effort: when the lock cannot be
// taken in time, fn runs anyway rather than blocking a write the user is
// waiting on.
func (s *ConfigStore) withRefreshLock(providerID string, fn func() error) error {
	ctx, cancel := context.WithTimeout(context.Background(), credentialWriteLockDeadline)
	defer cancel()
	release, err := lock.File(ctx, s.refreshLockPath(providerID))
	if err != nil {
		slog.Warn("Writing credentials without the refresh lock", "provider", providerID, "error", err)
		return fn()
	}
	defer release()
	return fn()
}

// refreshLockPath returns the path to the per-provider cross-process refresh
// lock file. Lock files live under a dedicated locks/ subdirectory of the
// data dir so they do not clutter the config directory. The file is created
// on demand by lock.File and is never removed (flock keys on inode, not
// path).
func (s *ConfigStore) refreshLockPath(providerID string) string {
	// A --clean start shares the lock of the sessions its logins came from.
	// A store with no data path (only a test builds one) locks under the
	// temp dir rather than the current one, which is a source tree in tests.
	base := filepath.Dir(cmp.Or(cleanLoginsPath(), s.globalDataPath))
	if base == "." {
		base = filepath.Join(os.TempDir(), "crush")
	}
	dir := filepath.Join(base, "locks")
	_ = os.MkdirAll(dir, 0o755)
	// Escaped so an ID with a slash, colon, or dots stays one valid file name in dir.
	return filepath.Join(dir, url.QueryEscape(providerID)+".refresh.lock")
}

// applyToken installs token as the provider's live credential.
func (s *ConfigStore) applyToken(providerID string, token *oauth.Token) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	if providerConfig, ok := s.Config().Providers.Get(providerID); ok {
		s.setTokenLocked(providerConfig, providerID, token)
	}
}

// applyTokenIfUnchanged installs token only if the live credential is
// still observed, reporting whether it did. Adopting from disk is a
// read-then-write, and a refresh or sign-in that lands in between must not
// be rolled back to what disk held when we looked.
func (s *ConfigStore) applyTokenIfUnchanged(providerID string, observed, token *oauth.Token) bool {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	providerConfig, ok := s.Config().Providers.Get(providerID)
	if !ok || !sameCredential(providerConfig.OAuthToken, observed) {
		return false
	}
	return s.setTokenLocked(providerConfig, providerID, token)
}

// sameCredential reports whether a and b are the same OAuth credential.
func sameCredential(a, b *oauth.Token) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.AccessToken == b.AccessToken && a.RefreshToken == b.RefreshToken
}

// reapplyPendingTokens puts unsaved refreshed tokens back into cfg, which
// was just loaded from disk and so holds the older credentials.
func (s *ConfigStore) reapplyPendingTokens(cfg *Config) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	for providerID, p := range s.pendingPersist {
		if s.IsManagedProvider(providerID) {
			continue
		}
		if providerConfig, ok := cfg.Providers.Get(providerID); ok {
			cfg.Providers.Set(providerID, withToken(providerConfig, providerID, p.token))
		}
	}
}

// setTokenLocked writes token into providerConfig and publishes it. The
// caller holds tokenMu and passes the provider config it just read, so no
// other field can be rolled back by a stale copy.
func (s *ConfigStore) setTokenLocked(providerConfig ProviderConfig, providerID string, token *oauth.Token) bool {
	// Checked under tokenMu, which SyncManagedProvider also takes, so an
	// exchange or adoption already in flight when the provider became
	// managed cannot land on top of it.
	if s.IsManagedProvider(providerID) {
		slog.Info("Discarding a token obtained for a provider that is now managed", "provider", providerID)
		return false
	}
	s.Config().Providers.Set(providerID, withToken(providerConfig, providerID, token))
	return true
}

// withToken returns providerConfig carrying token as its credential.
func withToken(providerConfig ProviderConfig, providerID string, token *oauth.Token) ProviderConfig {
	if token == nil {
		// Signing out also drops the key that only mirrored the login.
		if old := providerConfig.OAuthToken; old != nil && providerConfig.APIKey == old.AccessToken {
			providerConfig.APIKey = ""
		}
		providerConfig.OAuthToken = nil
		return providerConfig
	}
	providerConfig.OAuthToken = token
	// The OpenAI provider holds exactly one credential, so a ChatGPT
	// token means there is no API key side by side with it.
	if providerID != string(catwalk.InferenceProviderOpenAI) {
		providerConfig.APIKey = token.AccessToken
	}
	if providerID == string(catwalk.InferenceProviderCopilot) {
		providerConfig.SetupGitHubCopilot()
	}
	return providerConfig
}

// loadTokenFromDisk reads the OAuth token for the given provider from the
// config file on disk. Returns nil if the token is not found or matches the
// current in-memory token.
func (s *ConfigStore) loadTokenFromDisk(scope Scope, providerID string) (*oauth.Token, error) {
	path, err := s.configPath(scope)
	if err != nil {
		return nil, err
	}
	// A --clean start watches the file its logins came from, where other
	// sessions save the tokens they refresh.
	if clean := cleanLoginsPath(); clean != "" && scope == ScopeGlobal {
		path = clean
	}

	data, err := fsext.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	// gjson finds nothing in a file it cannot parse, which would read as
	// "no token on disk". A truncated or half-written file says nothing
	// about whether a peer rotated, so report it as the read failure it is.
	if !json.Valid(data) {
		return nil, fmt.Errorf("config file %s is not valid JSON", path)
	}

	oauthKey := ProviderPath(providerID, "oauth")
	oauthResult := gjson.Get(string(data), oauthKey)
	if !oauthResult.Exists() {
		return nil, nil
	}

	var token oauth.Token
	if err := json.Unmarshal([]byte(oauthResult.Raw), &token); err != nil {
		return nil, err
	}

	if token.AccessToken == "" {
		return nil, nil
	}

	return &token, nil
}

// diskHoldsLogin reports whether any JSON config file the store reads holds
// an OAuth login for the provider, whichever scope it was saved in.
func (s *ConfigStore) diskHoldsLogin(providerID string) (bool, error) {
	key := ProviderPath(providerID, "oauth")
	for _, path := range append(s.LoadedPaths(), s.globalDataPath, s.workspacePath) {
		if filepath.Ext(path) != ".json" {
			continue
		}
		data, err := fsext.ReadFile(path)
		if os.IsNotExist(err) || (err == nil && len(bytes.TrimSpace(data)) == 0) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !json.Valid(data) {
			return false, fmt.Errorf("config file %s is not valid JSON", path)
		}
		if gjson.GetBytes(data, key).Exists() {
			return true, nil
		}
	}
	return false, nil
}

// nextRecentModels computes the recent-models list for the given type
// after recording the supplied model at the front, operating on the
// provided config without persisting anything. It returns the new slice
// and whether it differs from cfg's current list. Callers fold the result
// into a clone they are about to publish.
func nextRecentModels(cfg *Config, modelType SelectedModelType, model SelectedModel) ([]SelectedModel, bool) {
	if model.Provider == "" || model.Model == "" {
		return nil, false
	}

	eq := func(a, b SelectedModel) bool {
		return a.Provider == b.Provider && a.Model == b.Model
	}

	entry := SelectedModel{
		Provider: model.Provider,
		Model:    model.Model,
	}

	current := cfg.RecentModels[modelType]
	withoutCurrent := slices.DeleteFunc(slices.Clone(current), func(existing SelectedModel) bool {
		return eq(existing, entry)
	})

	updated := append([]SelectedModel{entry}, withoutCurrent...)
	if len(updated) > maxRecentModelsPerType {
		updated = updated[:maxRecentModelsPerType]
	}

	if slices.EqualFunc(current, updated, eq) {
		return current, false
	}

	return updated, true
}

// NewTestStore creates a ConfigStore for testing purposes.
func NewTestStore(cfg *Config, loadedPaths ...string) *ConfigStore {
	return &ConfigStore{
		config:      cfg,
		loadedPaths: loadedPaths,
		resolver:    NewShellVariableResolver(env.New()),
	}
}

// NewTestStoreAt is [NewTestStore] for a store whose working directory is
// dir.
func NewTestStoreAt(dir string, cfg *Config) *ConfigStore {
	s := NewTestStore(cfg)
	s.workingDir = dir
	return s
}

// ImportCopilot attempts to import a GitHub Copilot token from disk.
func (s *ConfigStore) ImportCopilot() (*oauth.Token, bool) {
	if s.HasConfigField(ScopeGlobal, "providers.copilot.api_key") || s.HasConfigField(ScopeGlobal, "providers.copilot.oauth") {
		return nil, false
	}

	diskToken, hasDiskToken := copilot.RefreshTokenFromDisk()
	if !hasDiskToken {
		return nil, false
	}

	slog.Info("Found existing GitHub Copilot token on disk. Authenticating...")
	token, err := copilot.RefreshToken(context.TODO(), diskToken)
	if err != nil {
		slog.Error("Unable to import GitHub Copilot token", "error", err)
		return nil, false
	}

	if err := s.SetProviderAPIKey(ScopeGlobal, string(catwalk.InferenceProviderCopilot), token); err != nil {
		slog.Error("Unable to save GitHub Copilot token", "error", err)
		return token, false
	}

	slog.Info("GitHub Copilot successfully imported")
	return token, true
}

// StalenessResult contains the result of a staleness check.
type StalenessResult struct {
	Dirty   bool
	Changed []string
	Missing []string
	Errors  map[string]error // stat errors by path
}

// ConfigStaleness checks whether any tracked config files have changed on disk
// since the last snapshot. Returns dirty=true if any files changed or went
// missing, along with sorted lists of affected paths. Stat errors are
// captured in Errors map but still treated as non-existence for dirty detection.
func (s *ConfigStore) ConfigStaleness() StalenessResult {
	var result StalenessResult
	result.Errors = make(map[string]error)

	s.writeMu.RLock()
	snapshots := s.snapshots
	s.writeMu.RUnlock()

	for path, snapshot := range snapshots {
		info, err := os.Stat(path)
		exists := err == nil && !info.IsDir()

		if err != nil && !os.IsNotExist(err) {
			// Capture permission/IO errors separately from non-existence
			result.Errors[path] = err
			result.Dirty = true
		}

		if !exists {
			if snapshot.Exists {
				// File existed before but now missing
				result.Missing = append(result.Missing, path)
				result.Dirty = true
			}
			continue
		}

		// File exists now
		if !snapshot.Exists {
			// File didn't exist before but does now
			result.Changed = append(result.Changed, path)
			result.Dirty = true
			continue
		}

		// Check for content or metadata changes
		if snapshot.Size != info.Size() || snapshot.ModTime != info.ModTime().UnixNano() {
			result.Changed = append(result.Changed, path)
			result.Dirty = true
		}
	}

	// Sort for deterministic output
	slices.Sort(result.Changed)
	slices.Sort(result.Missing)

	return result
}

// CaptureStalenessSnapshot tracks the given paths, plus the workspace and
// global config, and records their current state.
func (s *ConfigStore) CaptureStalenessSnapshot(paths []string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.captureStalenessSnapshotLocked(paths)
}

// captureStalenessSnapshotLocked is CaptureStalenessSnapshot for callers that
// hold writeMu.
func (s *ConfigStore) captureStalenessSnapshotLocked(paths []string) {
	snapshots := make(map[string]fileSnapshot)
	for _, path := range slices.Concat(paths, []string{s.workspacePath, s.globalDataPath}) {
		if path == "" {
			continue
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		var snapshot fileSnapshot
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			snapshot = fileSnapshot{Exists: true, Size: info.Size(), ModTime: info.ModTime().UnixNano()}
		}
		snapshots[path] = snapshot
	}
	s.snapshots = snapshots
}

// ReloadFromDisk re-runs the config load/merge flow and updates the in-memory
// config atomically. It rebuilds the staleness snapshot after successful reload.
// On failure, the store state is rolled back to its previous state.
// Concurrent calls are serialised via writeMu.
func (s *ConfigStore) ReloadFromDisk(ctx context.Context) error {
	if s.workingDir == "" {
		return fmt.Errorf("cannot reload: working directory not set")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.reloadFromDiskLocked(ctx)
}

// reloadFromDiskLocked performs the actual reload. Caller must hold writeMu.
func (s *ConfigStore) reloadFromDiskLocked(ctx context.Context) error {
	// Migrate deprecated disable_notifications before reloading config.
	migrateDisableNotifications()

	s.configMu.RLock()
	shellEnv := s.shellEnv
	s.configMu.RUnlock()
	configPaths := lookupConfigs(s.workingDir)
	cfg, loadedPaths, err := loadFromConfigPaths(shell.WithEnv(ctx, shellEnv...), configPaths)
	if err != nil {
		return fmt.Errorf("failed to reload config: %w", err)
	}

	// Apply defaults (using existing data directory if set)
	var dataDir string
	if cur := s.Config(); cur != nil && cur.Options != nil {
		dataDir = cur.Options.DataDirectory
	}
	cfg.setDefaults(s.workingDir, dataDir)

	// Merge workspace config if present
	workspacePath := filepath.Join(cfg.Options.DataDirectory, fmt.Sprintf("%s.json", appName))
	if wsData, err := fsext.ReadFile(workspacePath); err == nil && len(wsData) > 0 {
		if !json.Valid(wsData) {
			return fmt.Errorf("invalid JSON in config file %s", workspacePath)
		}
		wsData = migrateCatwalkV2File(workspacePath, wsData)
		merged, mergeErr := loadFromBytes(append([][]byte{mustMarshalConfig(cfg)}, wsData))
		if mergeErr == nil {
			dataDir := cfg.Options.DataDirectory
			*cfg = *merged
			cfg.setDefaults(s.workingDir, dataDir)
			loadedPaths = append(loadedPaths, workspacePath)
		}
	}

	cfg.pruneLeftoverMCPs()

	// Validate hooks after all config merging is complete so matcher
	// regexes are recompiled on the reloaded config (mirrors Load).
	if err := cfg.ValidateHooks(); err != nil {
		return fmt.Errorf("invalid hook configuration on reload: %w", err)
	}
	if err := cfg.ValidateCustomTools(); err != nil {
		return fmt.Errorf("invalid tool configuration on reload: %w", err)
	}

	// Preserve runtime overrides
	overrides := s.overrides

	// Capture explicit provider/model setup before environment discovery
	// and this instance's runtime overrides are layered on (mirrors Load).
	configuredFromFile := configuredFromFiles(cfg)

	// Reapply model choices made in this instance. The global config file is
	// shared, so it may now name a model a sibling instance selected; a
	// reload triggered by an unrelated write must not swap the user's model
	// mid-session. An external edit to the config still takes effect for any
	// model type this instance never chose.
	maps.Copy(cfg.Models, overrides.Models)
	for name, m := range overrides.SessionMCP {
		if cfg.MCP == nil {
			cfg.MCP = MCPs{}
		}
		cfg.MCP[name] = m.Config
	}

	envVars, resolver, providerEnv, providerResolver := cfg.resolveEnvironment(s.workingDir)

	gens := currentProviderGens()
	providers, err := Providers(cfg)
	if err != nil {
		if len(providers) == 0 {
			return fmt.Errorf("failed to load providers during reload: %w", err)
		}
		slog.Warn("Reload continuing with the previously known providers", "error", err)
	}

	if err := cfg.configureProviders(ctx, s, providerEnv, providerResolver, providers); err != nil {
		return fmt.Errorf("failed to configure providers during reload: %w", err)
	}
	// Managed credentials beat whatever disk and env just produced.
	s.syncAllManagedLocked(cfg)

	// A refreshed token that could not be saved is newer than what the
	// reload just read from disk, so carry it over.
	s.reapplyPendingTokens(cfg)

	// Finish models and agents before publishing, so readers never see a
	// half-set-up config.
	if !cfg.IsConfigured() {
		slog.Warn("No providers configured after reload")
	} else {
		resolved, err := resolveSelectedModels(cfg, providers)
		if err != nil {
			return fmt.Errorf("failed to configure selected models during reload: %w", err)
		}
		cfg.Models[SelectedModelTypeLarge] = resolved.Large
		cfg.Models[SelectedModelTypeSmall] = resolved.Small
		// Logging out of the selected provider leaves nothing usable
		// to build an agent with; the picker still lists its models,
		// and signing in again completes the setup.
		if !cfg.HasUsableSelection() {
			slog.Warn("No signed-in provider after reload, waiting for a sign-in")
		} else {
			cfg.SetupAgents()
		}
	}

	s.publish(cfg, envVars, resolver)
	s.loadedPaths = loadedPaths
	s.configuredFromFile = configuredFromFile
	s.knownProviders = providers
	s.providerGens = gens
	s.overrides = overrides
	s.workspacePath = workspacePath

	// Rebuild staleness tracking. Track every discovered config path, not
	// just the ones that loaded, so a config file created after this reload
	// is detected as a change on the next staleness check.
	s.captureStalenessSnapshotLocked(append(slices.Clone(configPaths), loadedPaths...))

	return nil
}

// autoReload conditionally reloads config from disk after writes.
// It returns nil (no error) for expected skip cases: when auto-reload is
// disabled during load/reload flows, or when working directory is not set
// (e.g., during testing). Only actual reload failures return an error.
func (s *ConfigStore) autoReload(ctx context.Context) error {
	if s.workingDir == "" {
		return nil // Expected skip: working directory not set
	}
	// Skip if a reload is already in progress. This handles both
	// concurrent auto-reloads after parallel writes and re-entrant
	// calls from configureProviders during a reload.
	//
	// Note: if a write completes after the in-progress reload has
	// already read the config file, that write won't be reflected in
	// memory until the next reload. This is acceptable because writes
	// are rare and the next user action or file-watch tick will pick
	// up the change. Callers that need guaranteed fresh state after a
	// write should call ReloadFromDisk explicitly.
	if !s.writeMu.TryLock() {
		return nil
	}
	defer s.writeMu.Unlock()
	// Load may be holding a catalog lock that a reload needs.
	if s.loading {
		return nil
	}
	return s.reloadFromDiskLocked(ctx)
}

// exchangeGate tracks the exchanges in flight for one provider; done is
// closed when the last one finishes.
type exchangeGate struct {
	n    int
	done chan struct{}
}

// admitExchange registers a token exchange for providerID unless the
// provider is managed, returning the release to call once the exchange's
// result is published.
func (s *ConfigStore) admitExchange(providerID string) (release func(), admitted bool) {
	s.tokenMu.Lock()
	if s.IsManagedProvider(providerID) {
		s.tokenMu.Unlock()
		return nil, false
	}
	if s.exchanges == nil {
		s.exchanges = make(map[string]*exchangeGate)
	}
	g := s.exchanges[providerID]
	if g == nil {
		g = &exchangeGate{done: make(chan struct{})}
		s.exchanges[providerID] = g
	}
	g.n++
	s.tokenMu.Unlock()
	if s.beforeExchange != nil {
		s.beforeExchange()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			s.tokenMu.Lock()
			defer s.tokenMu.Unlock()
			if g.n--; g.n == 0 {
				close(g.done)
				if s.exchanges[providerID] == g {
					delete(s.exchanges, providerID)
				}
			}
		})
	}, true
}

// managedTransitionWait bounds how long making a provider managed waits
// for exchanges already in flight: one exchange plus its retry.
const managedTransitionWait = 2 * TokenExchangeTimeout

// waitForExchanges blocks until no exchange is in flight for providerID,
// or the bound passes. Called with no store locks held: an exchange's
// publish takes them.
func (s *ConfigStore) waitForExchanges(providerID string) {
	deadline := time.NewTimer(managedTransitionWait)
	defer deadline.Stop()
	for {
		s.tokenMu.Lock()
		g := s.exchanges[providerID]
		s.tokenMu.Unlock()
		if g == nil {
			return
		}
		select {
		case <-g.done:
		case <-deadline.C:
			slog.Warn("Marking provider managed while a token exchange is still running", "provider", providerID)
			return
		}
	}
}
