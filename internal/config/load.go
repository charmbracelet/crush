package config

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"

	"charm.land/catwalk/v3/pkg/catwalk"
	powernapConfig "charm.land/powernap/config"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/filepathext"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/gateway"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/jq"
	"github.com/charmbracelet/crush/internal/plugins"
	"github.com/charmbracelet/crush/internal/shellconfig"
	"github.com/qjebbs/go-jsons"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const defaultCatwalkURL = "https://catwalk.charm.land"

// legacyProviderTypes maps provider type values from the catwalk v2
// schema onto the v3 endpoint types that describe the same API format, so
// configs written before the migration keep working. Custom provider
// types with registered enrichers (ollama, litellm, ...) are not listed
// here and pass through unchanged.
var legacyProviderTypes = map[catwalk.Type]catwalk.Type{
	"openai":        catwalk.TypeResponses,
	"openai-compat": catwalk.TypeCompletions,
	"openrouter":    catwalk.TypeCompletions,
	"vercel":        catwalk.TypeCompletions,
	"anthropic":     catwalk.TypeMessages,
	"azure":         catwalk.TypeResponses,
	"bedrock":       catwalk.TypeMessages,
	"google":        catwalk.TypeCompletions,
	"google-vertex": catwalk.TypeCompletions,
}

// NormalizeProviderType maps a catwalk v2 provider type onto the v3
// endpoint type describing the same API format. Types that are already
// v3 or are not legacy names pass through unchanged. catwalk's v3 data
// still carries v2 names for some providers (OpenAI, MiniMax, ...).
func NormalizeProviderType(t catwalk.Type) catwalk.Type {
	if mapped, ok := legacyProviderTypes[t]; ok {
		return mapped
	}
	return t
}

// migrateCatwalkV2 rewrites a merged user config from the catwalk v2
// schema onto the v3 schema so pre-migration configs decode correctly.
// In v3, flat model fields moved into nested structures: the cost
// fields became pricing, supports_attachments became
// capabilities.vision, and the can_reason/reasoning_levels/
// default_reasoning_effort trio became the reasoning object. The
// rewrite is pure and is a no-op for configs already written with v3
// fields; use migrateCatwalkV2File to persist the result.
func migrateCatwalkV2(data []byte) ([]byte, bool) {
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return data, false
	}
	providers, ok := root["providers"].(map[string]any)
	if !ok {
		return data, false
	}

	changed := false
	for _, raw := range providers {
		provider, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range []string{"models", "chatgpt_models"} {
			models, ok := provider[key].([]any)
			if !ok {
				continue
			}
			for i, rawModel := range models {
				model, ok := rawModel.(map[string]any)
				if !ok {
					continue
				}
				if discover.MigrateV2Model(model) {
					models[i] = model
					changed = true
				}
			}
		}
	}
	if !changed {
		return data, false
	}

	out, err := json.Marshal(root)
	if err != nil {
		return data, false
	}
	return out, true
}

// migrateCatwalkV2File migrates a JSON config file from the catwalk v2
// model schema onto v3 and persists the rewrite atomically, preserving
// the file's permissions. The returned bytes are always the migrated
// form, so loading continues even when the write fails.
func migrateCatwalkV2File(path string, data []byte) []byte {
	migrated, changed := migrateCatwalkV2(data)
	if !changed {
		return data
	}
	perm := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	if err := atomicWriteFile(path, migrated, perm); err != nil {
		slog.Warn("Failed to write migrated config", "path", path, "error", err)
	} else {
		slog.Info("Migrated config file to the catwalk v3 model schema", "path", path)
	}
	return migrated
}

// Load loads the configuration from the default paths and returns a
// ConfigStore that owns both the pure-data Config and all runtime state.
func Load(ctx context.Context, workingDir, dataDir string, debug bool) (*ConfigStore, error) {
	// The CRUSH_DATA_DIR env var overrides the per-project data directory
	// when no --data-dir flag is given. Relative paths resolve against the
	// working directory, like the data_directory config option.
	// Config env blocks never set it, so one project can't move another's.
	dataDir = cmp.Or(dataDir, os.Getenv("CRUSH_DATA_DIR"))

	// Migrate deprecated disable_notifications before loading config.
	migrateDisableNotifications()

	configPaths := lookupConfigs(workingDir)

	cfg, loadedPaths, err := loadFromConfigPaths(ctx, configPaths)
	if err != nil {
		return nil, fmt.Errorf("failed to load config from paths %v: %w", configPaths, err)
	}

	cfg.setDefaults(workingDir, dataDir)

	store := &ConfigStore{
		config:         cfg,
		workingDir:     workingDir,
		globalDataPath: GlobalConfigData(),
		workspacePath:  filepath.Join(cfg.Options.DataDirectory, fmt.Sprintf("%s.json", appName)),
		loadedPaths:    loadedPaths,
		loading:        true,
	}
	store.pluginFlags, _ = ctx.Value(pluginFlagsKey{}).(PluginFlags)

	if debug {
		cfg.Options.Debug = true
	}

	// Load workspace config last so it has highest priority.
	if wsData, err := fsext.ReadFile(store.workspacePath); err == nil && len(wsData) > 0 {
		if !json.Valid(wsData) {
			return nil, fmt.Errorf("invalid JSON in config file %s", store.workspacePath)
		}
		wsData = migrateCatwalkV2File(store.workspacePath, wsData)
		merged, mergeErr := loadFromBytes(append([][]byte{mustMarshalConfig(cfg)}, wsData))
		if mergeErr == nil {
			// Preserve defaults that setDefaults already applied.
			dataDir := cfg.Options.DataDirectory
			*cfg = *merged
			cfg.setDefaults(workingDir, dataDir)
			store.config = cfg
			store.loadedPaths = append(store.loadedPaths, store.workspacePath)
		}
	}

	// Validate hooks after all config merging is complete so workspace
	// hooks also get their matcher regexes compiled.
	if err := cfg.ValidateHooks(); err != nil {
		return nil, fmt.Errorf("invalid hook configuration: %w", err)
	}
	if err := cfg.ValidateCustomTools(); err != nil {
		return nil, fmt.Errorf("invalid tool configuration: %w", err)
	}
	if err := cfg.ValidateRouters(); err != nil {
		return nil, fmt.Errorf("invalid router configuration: %w", err)
	}
	if err := cfg.ValidateExtensions(); err != nil {
		return nil, fmt.Errorf("invalid plugin configuration: %w", err)
	}

	if err := cfg.ValidatePrompts(); err != nil {
		return nil, fmt.Errorf("invalid prompt configuration: %w", err)
	}

	if err := cfg.ValidateCoreutils(); err != nil {
		return nil, fmt.Errorf("invalid coreutils configuration: %w", err)
	}

	if err := cfg.ValidateDefaultMode(); err != nil {
		return nil, fmt.Errorf("invalid default mode configuration: %w", err)
	}

	if err := cfg.ValidateAutoSummarizeThreshold(); err != nil {
		return nil, fmt.Errorf("invalid auto-summarize configuration: %w", err)
	}

	cfg.setHostDefaults(workingDir)
	if err := store.applyPluginFlags(cfg); err != nil {
		return nil, err
	}

	// Plugins can change anything, so they run before any of it is used.
	envVars, resolver, providerEnv, providerResolver := cfg.resolveEnvironment(workingDir)
	store.envVars, store.resolver = envVars, resolver
	envBlock := cfg.Env
	files, pluginErr := store.loadPlugins(ctx, cfg)
	if !maps.Equal(envBlock, cfg.Env) {
		envVars, resolver, providerEnv, providerResolver = cfg.resolveEnvironment(workingDir)
		store.publish(cfg, envVars, resolver)
	}
	store.configuredFromFile = configuredFromFiles(cfg)

	// Only an empty list is fatal: stale providers beat none.
	gens := currentProviderGens()
	initSyncers(cfg)
	hyperSyncer.SetFetch(store.hyperClient().Get)
	providers, err := loadProviders(ctx, cfg)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		if len(providers) == 0 {
			return nil, err
		}
		slog.Warn("Continuing with the previously known providers", "error", err)
	}
	store.knownProviders, store.providerGens = providers, gens

	// Renew catalog credentials before taking writeMu: refreshing persists
	// the token through the same config-write path.
	for id, pc := range cfg.Providers.Seq2() {
		if pc.Catalog == nil || pc.Disable || pc.BaseURL == "" || pc.OAuthToken == nil || !pc.OAuthToken.IsExpired() {
			continue
		}
		if err := store.RefreshOAuthToken(ctx, ScopeGlobal, id); err != nil {
			slog.Warn("Failed to refresh OAuth token before fetching model catalog", "provider", id, "error", err)
		}
	}
	cfg = store.Config()

	// Hold writeMu during initial load to prevent configureProviders
	// from triggering auto-reload via RemoveConfigField.
	store.writeMu.Lock()
	defer store.writeMu.Unlock()
	store.loading = false

	err = cfg.configureProviders(ctx, store, providerEnv, providerResolver, store.knownProviders)
	if values := store.pluginValues(); len(values) > 0 && cmp.Or(err, pluginErr) != nil {
		// A plugin's mistake is no reason not to start, nor to go without
		// what the others set.
		if cfg, err = store.layPlugins(files, nil); err == nil {
			err = store.rebuildLocked(ctx, cfg, 0, values, false)
			cfg, store.pluginLayer.before = store.Config(), nil
		}
	} else if err == nil {
		store.pluginLayer.commit(nil, values, values, files, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to configure providers: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if !cfg.IsConfigured() {
		slog.Warn("No providers configured")
		return store, nil
	}

	resolved, err := resolveSelectedModels(cfg, store.knownProviders)
	if err != nil {
		return nil, fmt.Errorf("failed to configure selected models: %w", err)
	}
	cfg.useModels(resolved, store.hadPlugins.Load())

	if cfg.HasUsableSelection() {
		store.SetupAgents()
	} else {
		slog.Warn("No signed-in provider yet, sign in to one of the configured providers")
	}

	// Capture initial staleness snapshot. Track every discovered config path,
	// not just the ones that loaded, so a config file created after startup
	// (e.g. a crushrc added mid-session) is detected as a change.
	store.captureStalenessSnapshotLocked(append(slices.Clone(configPaths), loadedPaths...))

	return store, nil
}

// mustMarshalConfig marshals the config to JSON bytes, returning empty JSON on
// error.
func mustMarshalConfig(cfg *Config) []byte {
	data, err := json.Marshal(cfg)
	if err != nil {
		return []byte("{}")
	}
	return data
}

func (c *Config) configureProviders(ctx context.Context, store *ConfigStore, env env.Env, resolver VariableResolver, knownProviders []catwalk.Provider) error {
	knownProviderNames := make(map[string]bool)

	// When disable_default_providers is enabled, skip all default/embedded
	// providers entirely. Users must fully specify any providers they want.
	// We skip to the custom provider validation loop which handles all
	// user-configured providers uniformly.
	if c.Options.DisableDefaultProviders {
		knownProviders = nil
	}

	for _, p := range knownProviders {
		knownProviderNames[string(p.ID)] = true
		config, configExists := c.Providers.Get(string(p.ID))
		// if the user configured a known provider we need to allow it to override a couple of parameters
		if configExists {
			if config.BaseURL != "" {
				p.APIEndpoint = config.BaseURL
			}
			if config.APIKey != "" {
				p.APIKey = config.APIKey
			}
			if len(config.Models) > 0 {
				models := []catwalk.Model{}
				seen := make(map[string]bool)
				catalog := make(map[string]catwalk.Model, len(p.Models))
				for _, model := range p.Models {
					catalog[model.ID] = model
				}

				for _, model := range config.Models {
					if seen[model.ID] {
						continue
					}
					seen[model.ID] = true
					if known, ok := catalog[model.ID]; ok {
						model = inheritCatalogModel(model, known)
					}
					if model.Name == "" {
						model.Name = model.ID
					}
					models = append(models, model)
				}
				for _, model := range p.Models {
					if seen[model.ID] {
						continue
					}
					seen[model.ID] = true
					if model.Name == "" {
						model.Name = model.ID
					}
					models = append(models, model)
				}

				p.Models = models
			}
		}

		headers := map[string]string{}
		if len(p.DefaultHeaders) > 0 {
			maps.Copy(headers, p.DefaultHeaders)
		}
		if len(config.ExtraHeaders) > 0 {
			maps.Copy(headers, config.ExtraHeaders)
		}
		// Provider headers use the same error contract as MCP headers:
		// a failing $(...) aborts the provider load with a clear
		// message, and a header that resolves to the empty string
		// (unset bare $VAR under lenient nounset, $(echo), or literal
		// "") is dropped from the outgoing request.
		for k, v := range headers {
			resolved, err := resolver.ResolveValue(v)
			if err != nil {
				return fmt.Errorf("resolving provider %s header %q: %w", p.ID, k, err)
			}
			if resolved == "" {
				delete(headers, k)
				continue
			}
			headers[k] = resolved
		}
		// Start from user config so all user fields survive without
		// explicit copying. Overlay catwalk identity/endpoint fields
		// (already merged with user overrides above).
		prepared := config
		prepared.ID = string(p.ID)
		prepared.Name = p.Name
		prepared.BaseURL = p.APIEndpoint
		prepared.APIKey = p.APIKey
		prepared.APIKeyTemplate = p.APIKey // Store original template for re-resolution
		prepared.Type = p.Type
		prepared.Models = p.Models
		prepared.ExtraHeaders = headers
		affinityHeader, err := resolveSessionAffinityHeader(string(p.ID), config.SessionAffinityHeader, p.SessionAffinityHeader)
		if err != nil {
			return err
		}
		prepared.SessionAffinityHeader = affinityHeader
		if prepared.ExtraParams == nil {
			prepared.ExtraParams = make(map[string]string)
		}

		switch {
		case p.ID == catwalk.InferenceProviderAnthropic && config.OAuthToken != nil:
			// Claude Code subscription is not supported anymore. Remove to show onboarding.
			// RemoveConfigField persists the deletion to disk. The in-memory
			// state is kept consistent by the Providers.Del call below; any
			// concurrent reload that races with this write will also see the
			// removal because it re-reads from disk.
			// If the login is another file's, such as a project's, the user's
			// own entry has to stay: it may hold their API key.
			if store.HasConfigField(ScopeGlobal, "providers.anthropic.oauth") {
				store.RemoveConfigField(ScopeGlobal, "providers.anthropic")
			}
			c.Providers.Del(string(p.ID))
			continue
		case p.ID == catwalk.InferenceProviderCopilot && config.OAuthToken != nil:
			prepared.SetupGitHubCopilot()
		}

		switch p.ID {
		// Handle specific providers that require additional configuration
		case catwalk.InferenceProviderVertexAI:
			var (
				project  = env.Get("VERTEXAI_PROJECT")
				location = env.Get("VERTEXAI_LOCATION")
			)
			if project == "" || location == "" {
				if configExists {
					slog.Warn("Skipping Vertex AI provider due to missing credentials")
					c.Providers.Del(string(p.ID))
				}
				continue
			}
			prepared.ExtraParams["project"] = project
			prepared.ExtraParams["location"] = location
		case catwalk.InferenceProviderAzure:
			endpoint, err := resolver.ResolveValue(p.APIEndpoint)
			if err != nil || endpoint == "" {
				if configExists {
					slog.Warn("Skipping Azure provider due to missing API endpoint", "provider", p.ID, "error", err)
					c.Providers.Del(string(p.ID))
				}
				continue
			}
			prepared.BaseURL = endpoint
			prepared.ExtraParams["apiVersion"] = env.Get("AZURE_OPENAI_API_VERSION")
		case catwalk.InferenceProviderBedrock, catwalk.InferenceProviderBedrockEurope:
			if p.APIKey == "" && !hasAWSCredentials(env) {
				if configExists {
					slog.Warn("Skipping Bedrock provider due to missing AWS credentials")
					c.Providers.Del(string(p.ID))
				}
				continue
			}
			if prepared.APIKey == "" {
				prepared.APIKey = env.Get("AWS_BEARER_TOKEN_BEDROCK")
			}
		case catwalk.InferenceProvider("hyper"):
			if apiKey := env.Get("HYPER_API_KEY"); apiKey != "" {
				prepared.APIKey = apiKey
				prepared.APIKeyTemplate = apiKey
			} else {
				v, err := resolver.ResolveValue(p.APIKey)
				if v == "" || err != nil {
					if configExists {
						slog.Warn("Skipping Hyper provider due to missing API key", "provider", p.ID)
						c.Providers.Del(string(p.ID))
					}
					continue
				}
			}
		default:
			// An OAuth login is a credential too: providers signed in
			// through OAuth (e.g. OpenAI with a ChatGPT account) are
			// configured even when no API key is present.
			if config.OAuthToken != nil {
				break
			}
			// if the provider api or endpoint are missing we skip them
			v, err := resolver.ResolveValue(p.APIKey)
			if v == "" || err != nil {
				if configExists {
					slog.Warn("Skipping provider due to missing API key", "provider", p.ID)
					c.Providers.Del(string(p.ID))
				}
				continue
			}
		}
		if err := prepareGateway(string(p.ID), &prepared); err != nil {
			return err
		}
		c.Providers.Set(string(p.ID), prepared)
	}

	c.addLuaProviders(store.pluginProviders(), knownProviderNames)

	// A declared catalog is discovery in its own right: the provider publishes
	// a listing whose shape only the plugin understands. Its program is
	// compiled before any fetching starts, so a jq typo is a load error naming
	// the provider rather than a provider quietly left without models.
	for id, pc := range c.Providers.Seq2() {
		if pc.Catalog == nil {
			continue
		}
		if !pc.Catalog.Usable() {
			return fmt.Errorf("invalid catalog for provider %s: a catalog needs both a url and a program", id)
		}
		if _, err := jq.Compile(pc.Catalog.Program); err != nil {
			return fmt.Errorf("invalid catalog for provider %s: %w", id, err)
		}
	}

	// A provider with a declared catalog reads its models from there; the
	// standard listing is OpenAI-shaped and would report ids alone, so
	// discoveryJobs leaves these providers out.
	type catalogResult struct {
		models []catwalk.Model
		err    error
	}
	catalogResults := make(map[string]catalogResult)
	var mu sync.Mutex
	var wg sync.WaitGroup
	catalogCtx, catalogCancel := context.WithTimeout(ctx, 3*time.Second)
	for id, pc := range c.Providers.Seq2() {
		if knownProviderNames[id] || pc.Disable || pc.BaseURL == "" || pc.Catalog == nil {
			continue
		}
		bearer := pc.APIKey
		if pc.OAuthToken != nil && pc.OAuthToken.AccessToken != "" {
			bearer = pc.OAuthToken.AccessToken
		}
		cfg := discover.CatalogConfig{
			ID:       cmp.Or(pc.ID, id),
			Spec:     pc.Catalog,
			BaseURL:  pc.BaseURL,
			Bearer:   bearer,
			Headers:  pc.ExtraHeaders,
			Existing: pc.Models,
		}
		wg.Go(func() {
			models, err := discover.Catalog(catalogCtx, cfg, resolver)
			mu.Lock()
			catalogResults[id] = catalogResult{models: models, err: err}
			mu.Unlock()
		})
	}
	wg.Wait()
	catalogCancel()

	discovered := store.resolveDiscoveredModels(ctx, discoveryJobs(c, knownProviderNames), resolver)

	// Validate the custom providers.
	for id, providerConfig := range c.Providers.Seq2() {
		if knownProviderNames[id] {
			continue
		}

		// Make sure the provider ID is set.
		providerConfig.ID = id
		providerConfig.Name = cmp.Or(providerConfig.Name, id) // Use ID as name if not set
		// Migrate legacy provider types onto the catwalk v3 endpoint types.
		providerConfig.Type = NormalizeProviderType(providerConfig.Type)
		// Default to OpenAI chat completions if not set.
		providerConfig.Type = cmp.Or(providerConfig.Type, catwalk.TypeCompletions)
		if !slices.Contains(catwalk.KnownProviderTypes(), providerConfig.Type) &&
			providerConfig.Type != hyper.Name &&
			providerConfig.Type != ProviderTypeTypeSafe &&
			!discover.IsKnownCustomProvider(string(providerConfig.Type)) {
			slog.Warn("Skipping custom provider due to unsupported provider type", "provider", id)
			c.Providers.Del(id)
			continue
		}

		if providerConfig.Disable {
			slog.Debug("Skipping custom provider due to disable flag", "provider", id)
			c.Providers.Del(id)
			continue
		}
		if providerConfig.UsesOAuth() && !providerConfig.Auth.Usable() {
			slog.Warn(
				"Skipping custom provider whose OAuth configuration names no authorization server",
				"provider", id,
				"hint", "set auth.issuer, or auth.token_url together with auth.authorize_url or auth.device_auth_url",
			)
			c.Providers.Del(id)
			continue
		}
		apiKey, err := resolver.ResolveValue(providerConfig.APIKey)
		if (apiKey == "" || err != nil) && !providerConfig.UsesOAuth() {
			slog.Warn("Provider is missing API key, this might be OK for local providers", "provider", id)
		}
		baseURL, err := resolver.ResolveValue(providerConfig.BaseURL)
		if baseURL == "" || err != nil {
			slog.Warn("Skipping custom provider due to missing API endpoint", "provider", id, "error", err)
			c.Providers.Del(id)
			continue
		}

		if models, ok := discovered[id]; ok {
			providerConfig.Models = mergeModels(providerConfig.Models, models)
		}
		if result, ok := catalogResults[id]; ok {
			if result.err != nil {
				// The provider is kept even with no models to show for it: a
				// catalog is usually behind the credential, so a failure here
				// is often "not signed in yet", and dropping the provider
				// would drop the sign-in that would fix it. The branch below
				// keeps an OAuth provider that has yet to list models.
				slog.Warn("Model discovery failed", "provider", id, "error", result.err)
			} else if len(result.models) > 0 {
				providerConfig.Models = result.models
				slog.Info("Discovered models for provider", "provider", id, "count", len(result.models))
			}
		}

		if len(providerConfig.Models) == 0 {
			if providerConfig.UsesOAuth() {
				// An unsigned-in provider cannot list its models: the
				// catalog is behind the credential. Keeping it is what
				// makes the sign-in reachable, and the reload after a
				// successful login discovers the models.
				slog.Info("Keeping OAuth provider with no models until it is signed in", "provider", id)
			} else {
				slog.Warn("Skipping custom provider because the provider has no models", "provider", id)
				c.Providers.Del(id)
				continue
			}
		}

		// Custom-provider headers share the MCP error contract; see
		// the known-provider loop above.
		for k, v := range providerConfig.ExtraHeaders {
			resolved, err := resolver.ResolveValue(v)
			if err != nil {
				return fmt.Errorf("resolving provider %s header %q: %w", id, k, err)
			}
			if resolved == "" {
				delete(providerConfig.ExtraHeaders, k)
				continue
			}
			providerConfig.ExtraHeaders[k] = resolved
		}

		affinityHeader, err := resolveSessionAffinityHeader(id, providerConfig.SessionAffinityHeader, "")
		if err != nil {
			return err
		}
		providerConfig.SessionAffinityHeader = affinityHeader

		if err := prepareDeclaredSpecs(id, &providerConfig, resolver); err != nil {
			return err
		}

		c.Providers.Set(id, providerConfig)
	}

	// With plugins it may be one of them that was to add the only provider.
	// The user can fix that only once Crush runs and says what is wrong.
	if c.Providers.Len() == 0 && c.Options.DisableDefaultProviders && !store.hadPlugins.Load() {
		return fmt.Errorf("default providers are disabled and there are no custom providers are configured")
	}

	return nil
}

// inheritCatalogModel fills the fields a user model leaves unset from the
// catalog model with the same ID, so a partial override (a crushrc
// `model add` that only sets a name or a default effort, say) doesn't drop
// the catalog's effort levels, context window, pricing, or capabilities.
// Fields the user did set always win.
func inheritCatalogModel(user, known catwalk.Model) catwalk.Model {
	user.Type = cmp.Or(user.Type, known.Type)
	user.Name = cmp.Or(user.Name, known.Name)
	user.Pricing.Input = cmp.Or(user.Pricing.Input, known.Pricing.Input)
	user.Pricing.Output = cmp.Or(user.Pricing.Output, known.Pricing.Output)
	user.Pricing.CacheCreate = cmp.Or(user.Pricing.CacheCreate, known.Pricing.CacheCreate)
	user.Pricing.CacheHit = cmp.Or(user.Pricing.CacheHit, known.Pricing.CacheHit)
	user.ContextWindow = cmp.Or(user.ContextWindow, known.ContextWindow)
	user.DefaultMaxTokens = cmp.Or(user.DefaultMaxTokens, known.DefaultMaxTokens)
	user.MaxAttachments = cmp.Or(user.MaxAttachments, known.MaxAttachments)
	if user.Capabilities == (catwalk.Capabilities{}) {
		user.Capabilities = known.Capabilities
	}

	// Effort levels only carry over while the user keeps the catalog's
	// thinking mode: they make no sense on a model marked as never
	// thinking, and a user's own levels replace the catalog's outright.
	if user.Reasoning.Thinking == "" {
		user.Reasoning.Thinking = known.Reasoning.Thinking
	}
	if len(user.Reasoning.EffortLevels) == 0 && user.Reasoning.Thinking == known.Reasoning.Thinking {
		user.Reasoning.EffortLevels = slices.Clone(known.Reasoning.EffortLevels)
	}
	if user.Reasoning.DefaultEffortLevel == "" && slices.Contains(user.ReasoningEffortLevels(), known.Reasoning.DefaultEffortLevel) {
		user.Reasoning.DefaultEffortLevel = known.Reasoning.DefaultEffortLevel
	}

	opts := &user.Options
	opts.Temperature = cmp.Or(opts.Temperature, known.Options.Temperature)
	opts.TopP = cmp.Or(opts.TopP, known.Options.TopP)
	opts.TopK = cmp.Or(opts.TopK, known.Options.TopK)
	opts.FrequencyPenalty = cmp.Or(opts.FrequencyPenalty, known.Options.FrequencyPenalty)
	opts.PresencePenalty = cmp.Or(opts.PresencePenalty, known.Options.PresencePenalty)
	if len(known.Options.ProviderOptions) > 0 {
		merged := maps.Clone(known.Options.ProviderOptions)
		maps.Copy(merged, opts.ProviderOptions)
		opts.ProviderOptions = merged
	}
	return user
}

// prepareDeclaredSpecs expands OAuth and usage values and validates the gateway.
func prepareDeclaredSpecs(id string, pc *ProviderConfig, resolver VariableResolver) error {
	resolve := func(spec string, fields ...*string) error {
		for _, field := range fields {
			if *field == "" {
				continue
			}
			value, err := resolver.ResolveValue(*field)
			if err != nil {
				return fmt.Errorf("resolving provider %s %s value: %w", id, spec, err)
			}
			*field = value
		}
		return nil
	}

	// Resolve OAuth references without requiring plugins to embed secrets.
	if auth := pc.Auth; auth != nil {
		if err := resolve("OAuth", &auth.Issuer, &auth.ClientID, &auth.ClientSecret,
			&auth.AuthorizeURL, &auth.TokenURL, &auth.DeviceAuthURL, &auth.RedirectURI); err != nil {
			return err
		}
		for _, values := range []map[string]string{auth.ExtraParams, auth.TokenHeaders} {
			for k, v := range values {
				resolved, err := resolver.ResolveValue(v)
				if err != nil {
					return fmt.Errorf("resolving provider %s OAuth value %q: %w", id, k, err)
				}
				values[k] = resolved
			}
		}
	}

	if err := prepareGateway(id, pc); err != nil {
		return err
	}

	if usage := pc.Usage; usage != nil {
		if err := resolve("usage", &usage.URL, &usage.Body); err != nil {
			return err
		}
		if usage.URL == "" {
			slog.Warn("Skipping provider usage report with no endpoint", "provider", id,
				"hint", "set usage.url to the endpoint that reports remaining quota")
			pc.Usage = nil
		}
	}
	return nil
}

// prepareGateway reports invalid jq at load time rather than during a request.
func prepareGateway(id string, pc *ProviderConfig) error {
	switch {
	case pc.Gateway == nil:
		return nil
	case !pc.Gateway.Usable():
		slog.Warn("Skipping provider gateway adapter with incomplete programs",
			"provider", id,
			"hint", "a gateway needs both a request and a response jq program")
		pc.Gateway = nil
		return nil
	case id != string(catwalk.InferenceProviderGemini) && pc.Type != catwalk.TypeMessages && pc.Type != catwalk.TypeCompletions:
		// Only google, anthropic, and chat-completions SDKs take the
		// adapter's client.
		slog.Warn("Gateway adapter is only applied to google- and anthropic-type providers",
			"provider", id, "type", string(pc.Type))
	}
	if _, err := gateway.New(pc.Gateway, "", nil); err != nil {
		return fmt.Errorf("invalid gateway adapter for provider %s: %w", id, err)
	}
	return nil
}

// NormalizeOptions allocates Options and Options.TUI and fills in the option
// defaults the UI relies on, so readers can dereference them without guarding.
// Configs loaded from disk get this via setDefaults; configs arriving over the
// wire from a Crush server need the same treatment before the UI reads them.
//
// DiffMode is deliberately left alone: the permissions dialog reads its zero
// value as "choose split or unified from the terminal width".
func (c *Config) NormalizeOptions() {
	if c.Options == nil {
		c.Options = &Options{}
	}
	if c.Options.TUI == nil {
		c.Options.TUI = &TUIOptions{}
	}
	if c.Options.TUI.Scrollbar == "" {
		c.Options.TUI.Scrollbar = ScrollbarDefault
	}
	if c.Options.TUI.ExitBanner == "" {
		c.Options.TUI.ExitBanner = ExitBannerDefault
	}
	if c.Options.TUI.Verbosity == "" {
		c.Options.TUI.Verbosity = VerbosityMax
	}
	if c.Options.TUI.Timestamps == "" {
		c.Options.TUI.Timestamps = TimestampFormat24Hour
	}
}

// setHostDefaults fills in the defaults that depend on the project's folder
// and the terminal.
func (c *Config) setHostDefaults(workingDir string) {
	if !isInsideWorktree(workingDir) {
		const depth = 2
		const items = 100
		slog.Warn("No git repository detected in working directory, will limit file walk operations", "depth", depth, "items", items)
		assignIfNil(&c.Tools.Ls.MaxDepth, depth)
		assignIfNil(&c.Tools.Ls.MaxItems, items)
		assignIfNil(&c.Options.TUI.Completions.MaxDepth, depth)
		assignIfNil(&c.Options.TUI.Completions.MaxItems, items)
	}

	if isAppleTerminal() {
		slog.Warn("Detected Apple Terminal, enabling transparent mode")
		assignIfNil(&c.Options.TUI.Transparent, true)
	}
}

func (c *Config) setDefaults(workingDir, dataDir string) {
	c.NormalizeOptions()
	c.upgradeRetiredToolNames()
	if len(c.Options.GlobalContextPaths) == 0 {
		crushConfigDir := filepath.Dir(GlobalConfig())
		c.Options.GlobalContextPaths = []string{
			filepath.Join(crushConfigDir, "CRUSH.md"),
			filepath.Join(filepath.Dir(crushConfigDir), "AGENTS.md"),
		}
	}
	slices.Sort(c.Options.GlobalContextPaths)
	c.Options.GlobalContextPaths = slices.Compact(c.Options.GlobalContextPaths)

	if dataDir != "" {
		c.Options.DataDirectory = dataDir
	} else if c.Options.DataDirectory == "" {
		if path, ok := fsext.LookupClosestBounded(workingDir, ProjectBoundary(workingDir), defaultDataDirectory); ok {
			c.Options.DataDirectory = path
		} else {
			c.Options.DataDirectory = filepath.Join(workingDir, defaultDataDirectory)
		}
	}
	c.Options.DataDirectory = filepath.Clean(filepathext.SmartJoin(workingDir, c.Options.DataDirectory))
	if c.Providers == nil {
		c.Providers = csync.NewMap[string, ProviderConfig]()
	}
	if c.Models == nil {
		c.Models = make(map[SelectedModelType]SelectedModel)
	}
	if c.RecentModels == nil {
		c.RecentModels = make(map[SelectedModelType][]SelectedModel)
	}
	if c.MCP == nil {
		c.MCP = make(map[string]MCPConfig)
	}
	// Drop orphaned OAuth token entries left behind when a user removes
	// an MCP from crush.json. See MCPConfig.isOrphanedToken.
	for name, m := range c.MCP {
		if m.isOrphanedToken() {
			delete(c.MCP, name)
		}
	}
	if c.LSP == nil {
		c.LSP = make(map[string]LSPConfig)
	}

	// Apply defaults to LSP configurations
	c.applyLSPDefaults()

	// A clean start reads none of the project's files on its own.
	clean := IsClean()
	if clean && c.Options.AutoLSP == nil {
		c.Options.AutoLSP = new(false)
	}

	// Add the default context paths if they are not already present
	if !clean {
		c.Options.ContextPaths = append(slices.Clone(defaultContextPaths), c.Options.ContextPaths...)
	}

	slices.Sort(c.Options.ContextPaths)
	c.Options.ContextPaths = slices.Compact(c.Options.ContextPaths)

	// Add the global skills directories if not already present.
	for _, dir := range GlobalSkillsDirs(c.Options.GlobalSkillsPaths) {
		if !slices.Contains(c.Options.SkillsPaths, dir) {
			c.Options.SkillsPaths = append(c.Options.SkillsPaths, dir)
		}
	}

	// Project specific skills dirs, once and at the end, where they win.
	if !clean {
		dirs := ProjectSkillsDir(workingDir)
		c.Options.SkillsPaths = slices.DeleteFunc(c.Options.SkillsPaths, func(path string) bool { return slices.Contains(dirs, path) })
		c.Options.SkillsPaths = append(c.Options.SkillsPaths, dirs...)
	}

	if str, ok := os.LookupEnv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE"); ok {
		c.Options.DisableProviderAutoUpdate, _ = strconv.ParseBool(str)
	}

	if str, ok := os.LookupEnv("CRUSH_DISABLE_DEFAULT_PROVIDERS"); ok {
		c.Options.DisableDefaultProviders, _ = strconv.ParseBool(str)
	}

	if c.Options.Attribution == nil {
		c.Options.Attribution = &Attribution{
			TrailerStyle:  TrailerStyleAssistedBy,
			GeneratedWith: true,
		}
	} else if c.Options.Attribution.TrailerStyle == "" {
		// Migrate deprecated co_authored_by or apply default
		if c.Options.Attribution.CoAuthoredBy != nil {
			if *c.Options.Attribution.CoAuthoredBy {
				c.Options.Attribution.TrailerStyle = TrailerStyleCoAuthoredBy
			} else {
				c.Options.Attribution.TrailerStyle = TrailerStyleNone
			}
		} else {
			c.Options.Attribution.TrailerStyle = TrailerStyleAssistedBy
		}
	}

	c.Options.InitializeAs = cmp.Or(c.Options.InitializeAs, defaultInitializeAs)
}

// powernapDefaults caches the powernap default LSP server catalog. The
// catalog is static and immutable for the life of the process, but
// building it (NewManager + LoadDefaults) is expensive and was previously
// repeated on every config reload. We load it once and only ever read from
// it via GetServer, so a shared instance is safe.
var (
	powernapDefaultsOnce sync.Once
	powernapDefaults     *powernapConfig.Manager
)

func lspDefaultsManager() *powernapConfig.Manager {
	powernapDefaultsOnce.Do(func() {
		m := powernapConfig.NewManager()
		// LoadDefaults only fails on malformed embedded defaults, which
		// would be a build-time bug; treat the manager as usable either
		// way so a transient error never wedges config loading.
		_ = m.LoadDefaults()
		powernapDefaults = m
	})
	return powernapDefaults
}

// applyLSPDefaults applies default values from powernap to LSP configurations
func (c *Config) applyLSPDefaults() {
	// Reuse the process-wide default catalog; building it per reload was a
	// significant chunk of reload latency.
	configManager := lspDefaultsManager()

	// Apply defaults to each LSP configuration
	for name, cfg := range c.LSP {
		// Try to get defaults from powernap based on name or command name.
		base, ok := configManager.GetServer(name)
		if !ok {
			base, ok = configManager.GetServer(cfg.Command)
			if !ok {
				continue
			}
		}
		if cfg.Options == nil {
			cfg.Options = base.Settings
		}
		if cfg.InitOptions == nil {
			cfg.InitOptions = base.InitOptions
		}
		if len(cfg.FileTypes) == 0 {
			cfg.FileTypes = base.FileTypes
		}
		if len(cfg.RootMarkers) == 0 {
			cfg.RootMarkers = base.RootMarkers
		}
		cfg.Command = cmp.Or(cfg.Command, base.Command)
		if len(cfg.Args) == 0 {
			cfg.Args = base.Args
		}
		if len(cfg.Env) == 0 {
			cfg.Env = base.Environment
		}
		// Update the config in the map
		c.LSP[name] = cfg
	}
}

func (c *Config) defaultModelSelection(knownProviders []catwalk.Provider) (largeModel SelectedModel, smallModel SelectedModel, err error) {
	if len(knownProviders) == 0 && c.Providers.Len() == 0 {
		err = fmt.Errorf("no providers configured, please configure at least one provider")
		return largeModel, smallModel, err
	}

	// Use the first provider enabled based on the known providers order
	// if no provider found that is known use the first provider configured
	for _, p := range knownProviders {
		providerConfig, ok := c.Providers.Get(string(p.ID))
		if !ok || providerConfig.Disable || providerConfig.NeedsSignIn() {
			continue
		}
		defaultLargeModel := c.GetModel(string(p.ID), p.DefaultLargeModelID)
		if defaultLargeModel == nil {
			slog.Warn("Default large model %s not found for provider %s", p.DefaultLargeModelID, p.ID)
			if len(providerConfig.Models) == 0 {
				return largeModel, smallModel, fmt.Errorf("default large model %s not found for provider %s", p.DefaultLargeModelID, p.ID)
			}
			defaultLargeModel = &providerConfig.Models[0]
		}
		largeModel = SelectedModel{
			Provider:        string(p.ID),
			Model:           defaultLargeModel.ID,
			MaxTokens:       defaultLargeModel.DefaultMaxTokens,
			ReasoningEffort: defaultLargeModel.Reasoning.DefaultEffortLevel,
		}

		defaultSmallModel := c.GetModel(string(p.ID), p.DefaultSmallModelID)
		if defaultSmallModel == nil {
			slog.Warn("Default small model %s not found for provider %s", p.DefaultSmallModelID, p.ID)
			if len(providerConfig.Models) == 0 {
				return largeModel, smallModel, fmt.Errorf("default small model %s not found for provider %s", p.DefaultSmallModelID, p.ID)
			}
			defaultSmallModel = &providerConfig.Models[0]
		}
		smallModel = SelectedModel{
			Provider:        string(p.ID),
			Model:           defaultSmallModel.ID,
			MaxTokens:       defaultSmallModel.DefaultMaxTokens,
			ReasoningEffort: defaultSmallModel.Reasoning.DefaultEffortLevel,
		}
		return largeModel, smallModel, err
	}

	enabledProviders := slices.DeleteFunc(c.UsableProviders(), func(p ProviderConfig) bool {
		return len(p.Models) == 0
	})
	slices.SortFunc(enabledProviders, func(a, b ProviderConfig) int {
		return strings.Compare(a.ID, b.ID)
	})

	if len(enabledProviders) == 0 {
		if c.Providers.Len() > 0 {
			// Every provider declared either still needs a sign-in or could
			// not load its catalog yet. Leave selection empty so Crush still
			// starts and the user can sign in or retry.
			return largeModel, smallModel, nil
		}
		err = fmt.Errorf("no providers configured, please configure at least one provider")
		return largeModel, smallModel, err
	}

	providerConfig := enabledProviders[0]
	defaultLargeModel := c.GetModel(providerConfig.ID, providerConfig.Models[0].ID)
	largeModel = SelectedModel{
		Provider:  providerConfig.ID,
		Model:     defaultLargeModel.ID,
		MaxTokens: defaultLargeModel.DefaultMaxTokens,
	}
	defaultSmallModel := c.GetModel(providerConfig.ID, providerConfig.Models[0].ID)
	smallModel = SelectedModel{
		Provider:  providerConfig.ID,
		Model:     defaultSmallModel.ID,
		MaxTokens: defaultSmallModel.DefaultMaxTokens,
	}
	return largeModel, smallModel, err
}

// resolvedModels holds the result of resolving user-configured model
// selections against the provider catalog.
type resolvedModels struct {
	Large SelectedModel
	Small SelectedModel
}

// resolveSelectedModels validates the user's configured model selections
// against the provider catalog, falling back to defaults when a model ID is
// invalid. It is pure resolution logic: it does not mutate the store or
// touch disk. The caller assigns the results to c.Models, but must not save
// a fallback: the model may be missing only in this project or only for now,
// and a saved one would replace the user's choice everywhere.
func resolveSelectedModels(cfg *Config, knownProviders []catwalk.Provider) (resolvedModels, error) {
	var result resolvedModels
	defaultLarge, defaultSmall, err := cfg.defaultModelSelection(knownProviders)
	if err != nil {
		return result, fmt.Errorf("failed to select default models: %w", err)
	}
	large, small := defaultLarge, defaultSmall

	largeModelSelected, largeModelConfigured := cfg.Models[SelectedModelTypeLarge]
	if largeModelConfigured {
		large = applySelection(cfg, defaultLarge, largeModelSelected)
	}
	_, smallModelConfigured := cfg.Models[SelectedModelTypeSmall]
	if smallModelConfigured {
		small = applySelection(cfg, defaultSmall, cfg.Models[SelectedModelTypeSmall])
	}

	// When small isn't explicitly configured and the provider isn't a
	// known built-in, use the large model as the small model. This
	// prevents two different models from being requested concurrently
	// for local/openai-compat providers.
	if !smallModelConfigured {
		isKnownProvider := false
		for _, kp := range knownProviders {
			if string(kp.ID) == small.Provider {
				isKnownProvider = true
				break
			}
		}
		if !isKnownProvider {
			slog.Warn("Using large model as small model for unknown provider", "provider", large.Provider, "model", large.Model)
			small = large
		}
	}

	result.Large = large
	result.Small = small
	return result, nil
}

// useModels makes models the ones in use, and keeps in mind which of them only
// stand in for the selected ones, if there are plugins that may add those.
func (c *Config) useModels(models resolvedModels, plugins bool) {
	for slot, model := range map[SelectedModelType]SelectedModel{SelectedModelTypeLarge: models.Large, SelectedModelTypeSmall: models.Small} {
		selected, ok := c.Models[slot]
		selected.Provider, selected.Model = cmp.Or(selected.Provider, model.Provider), cmp.Or(selected.Model, model.Model)
		if ok && plugins && c.GetModel(selected.Provider, selected.Model) == nil {
			if c.missing == nil {
				c.missing = make(map[SelectedModelType]SelectedModel)
			}
			c.missing[slot] = selected
		}
		c.Models[slot] = model
	}
}

// applySelection overlays a configured selection onto def. It returns def
// unchanged when the selection names no known model.
func applySelection(cfg *Config, def, sel SelectedModel) SelectedModel {
	out := def
	out.Model = cmp.Or(sel.Model, def.Model)
	out.Provider = cmp.Or(sel.Provider, def.Provider)
	model := cfg.GetModel(out.Provider, out.Model)
	if model == nil {
		slog.Warn("Selected model is not available, using another one",
			"provider", out.Provider, "model", out.Model,
			"used_provider", def.Provider, "used_model", def.Model)
		return def
	}

	out.MaxTokens = model.DefaultMaxTokens
	if sel.MaxTokens > 0 {
		out.MaxTokens = sel.MaxTokens
	}

	// A selection layered over another model's can hold reasoning options
	// this one rejects, so they only apply to a model that reasons.
	out.ReasoningEffort, out.Think = "", false
	if model.CanReason() {
		out.ReasoningEffort = cmp.Or(sel.ReasoningEffort, model.Reasoning.DefaultEffortLevel)
		out.Think = sel.Think
	} else if sel.Think || sel.ReasoningEffort != "" {
		slog.Warn(
			"Ignoring reasoning options for a model that does not declare reasoning support",
			"provider", out.Provider,
			"model", out.Model,
			"hint", `set "reasoning": {"thinking": "toggleable"} on the model if it reasons`,
		)
	}

	out.Temperature = cmp.Or(sel.Temperature, out.Temperature)
	out.TopP = cmp.Or(sel.TopP, out.TopP)
	out.TopK = cmp.Or(sel.TopK, out.TopK)
	out.FrequencyPenalty = cmp.Or(sel.FrequencyPenalty, out.FrequencyPenalty)
	out.PresencePenalty = cmp.Or(sel.PresencePenalty, out.PresencePenalty)
	if sel.ProviderOptions != nil {
		out.ProviderOptions = maps.Clone(sel.ProviderOptions)
	}
	return out
}

// lookupConfigs searches config files starting at cwd and walking up
// through the current project. The upward walk stops at the git
// working tree root when one can be detected, otherwise at cwd itself,
// so an unrelated crush.json placed above the project is never picked
// up. Global user-level config locations are always included
// regardless of the boundary.
func lookupConfigs(cwd string) []string {
	// A clean start reads only the global configs, which live in its
	// scratch directory: what onboarding writes there still applies.
	if IsClean() {
		return []string{GlobalConfig(), shellConfigSibling(GlobalConfig()), GlobalConfigData()}
	}

	// Prepend global user config and machine-owned data JSON. Only the user
	// config directory contributes a crushrc; the data directory is writable
	// machine state and must never be executed as Bash. Missing files are
	// skipped when loaded.
	configPaths := []string{
		systemConfigPath,
		GlobalConfig(),
		shellConfigSibling(GlobalConfig()),
		GlobalConfigData(),
	}

	// Ordered high-to-low priority within a directory. LookupBounded returns
	// matches in this order, and the later reverse + merge make the earliest
	// listed name win on conflict. So: .crushrc beats crushrc, both beat the
	// JSON configs, and .crush.json beats crush.json.
	configNames := []string{
		"." + appName + "rc",
		appName + "rc",
		"." + appName + ".json",
		appName + ".json",
	}

	foundConfigs, err := fsext.LookupBounded(cwd, ProjectBoundary(cwd), configNames...)
	if err != nil {
		// returns at least default configs
		return configPaths
	}

	// reverse order so last config has more priority
	slices.Reverse(foundConfigs)

	// Plugins come before the project configs so a project's own crushrc can
	// still override anything a plugin declares, while a plugin can still
	// override the user's global config. What a plugin adds to Crush itself
	// (see pluginSections) is the exception; see loadFromConfigPaths.
	return append(append(configPaths, lookupPlugins(cwd)...), foundConfigs...)
}

// ProjectPluginsDir returns the project's .crush/plugins directory, walking up
// to ProjectBoundary(cwd) to find the nearest existing .crush directory and
// falling back to ProjectBoundary(cwd)/.crush/plugins when none exists yet.
func ProjectPluginsDir(cwd string) string {
	boundary := ProjectBoundary(cwd)
	if dir, ok := fsext.LookupClosestBounded(cwd, boundary, defaultDataDirectory); ok {
		return filepath.Join(dir, plugins.PluginDirName)
	}
	return plugins.ProjectRoot(boundary)
}

// lookupPlugins returns plugin scripts in load order: global first, then the
// project's.
func lookupPlugins(cwd string) []string {
	return plugins.Scripts(plugins.GlobalRoot(GlobalConfig()), ProjectPluginsDir(cwd))
}

// newLuaPlugins returns the manager for the project's Lua plugins, or nil for
// a clean start, which runs none but those named on the command line.
func newLuaPlugins(ctx context.Context, store *ConfigStore) *lua.Manager {
	if IsClean() && len(store.pluginFlags.Paths) == 0 {
		return nil
	}
	return lua.NewManager(lua.Options{
		Files:       store.pluginFiles,
		WorkingDir:  store.workingDir,
		Interactive: lua.IsInteractive(ctx),
		Env:         store.Env,

		ShellEnv:      store.ShellEnv,
		Coreutils:     func() CoreutilsMode { return store.Config().Options.GetCoreutils() },
		DataDir:       filepath.Join(store.Config().Options.DataDirectory, pluginDataDir),
		GlobalDataDir: filepath.Join(filepath.Dir(GlobalConfigData()), pluginDataDir),
		Config:        pluginConfig{store},
	})
}

// pluginDataDir is the folder in a data directory for what Lua plugins keep.
// A project's plugins folder is no place for it, as .crush/.gitignore lets
// git see that one, so that plugins can be committed.
const pluginDataDir = "plugin-data"

// isShellConfig reports whether a config path is executed as Bash rather
// than parsed as JSON: a crushrc, the hidden .crushrc, or a plugin script.
func isShellConfig(path string) bool {
	base := filepath.Base(path)
	return base == appName+"rc" ||
		base == "."+appName+"rc" ||
		strings.HasSuffix(base, ".sh")
}

// pluginSections are the config sections holding what plugins add to Crush
// itself: tools, widgets, schedules, and palette commands.
var pluginSections = []string{"custom_tools", "widgets", "schedules", "palette_commands"}

func loadFromConfigPaths(ctx context.Context, configPaths []string) (*Config, []string, error) {
	var configs [][]byte
	var loaded []string

	// globalUser are the user's global config files and globalAt where they
	// land in configs; afterPlugins is where the plugins end. Once a plugin
	// loads, the files' pluginSections move there (see below).
	globalUser := []string{GlobalConfig(), shellConfigSibling(GlobalConfig())}
	var globalAt []int
	afterPlugins := -1

	// Track directories that have both crush.json and crushrc to warn
	// about potential confusion, along with the top-level keys each
	// defines so we can report conflicts.
	jsonDirKeys := make(map[string]map[string]bool)
	shDirKeys := make(map[string]map[string]bool)

	for _, path := range configPaths {
		if path == "" {
			continue
		}
		data, err := fsext.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, nil, fmt.Errorf("failed to open config file %s: %w", path, err)
		}
		if len(data) == 0 {
			continue
		}

		dir := filepath.Dir(path)
		before := len(configs)
		if isShellConfig(path) {
			// Without Crush's exports, or a reload would not see them as exports.
			jsonBytes, err := shellconfig.LoadShellConfig(ctx, path, data, startEnviron())
			if err != nil {
				return nil, nil, fmt.Errorf("failed to load shell config %s: %w", path, err)
			}
			if len(jsonBytes) > 0 {
				if !json.Valid(jsonBytes) {
					return nil, nil, fmt.Errorf("shell config %s produced invalid JSON", path)
				}
				jsonBytes = anchorPromptPaths(jsonBytes, dir)
				addTopLevelKeys(shDirKeys, dir, jsonBytes)
				configs = append(configs, jsonBytes)
				loaded = append(loaded, path)
				if strings.HasSuffix(path, ".sh") {
					afterPlugins = len(configs)
				}
			}
		} else {
			if !json.Valid(data) {
				return nil, nil, fmt.Errorf("invalid JSON in config file %s", path)
			}
			data = migrateCatwalkV2File(path, data)
			data = anchorPromptPaths(data, dir)
			addTopLevelKeys(jsonDirKeys, dir, data)
			configs = append(configs, data)
			loaded = append(loaded, path)
		}
		if len(configs) > before && slices.Contains(globalUser, path) {
			globalAt = append(globalAt, len(configs)-1)
		}
	}

	// A plugin outranks the user's global config, but turning off a plugin's
	// tool or widget, or retiming its schedule, in the global crushrc has to
	// hold, as it does in a project's. So the global files' pluginSections
	// move to right after the plugins: cut from where the files load and
	// applied there once, so their lists, such as a widget's frames, are not
	// merged twice.
	if afterPlugins >= 0 {
		var moved [][]byte
		for _, i := range globalAt {
			for _, key := range pluginSections {
				section := gjson.GetBytes(configs[i], key)
				if !section.Exists() {
					continue
				}
				moved = append(moved, []byte(`{"`+key+`":`+section.Raw+`}`))
				if out, err := sjson.DeleteBytes(configs[i], key); err == nil {
					configs[i] = out
				}
			}
		}
		configs = slices.Insert(configs, afterPlugins, moved...)
	}

	// Warn if both a JSON config and a crushrc exist in the same directory
	// and define overlapping top-level keys. Disjoint coexistence is
	// intentional and not worth warning about.
	for dir, jKeys := range jsonDirKeys {
		sKeys, ok := shDirKeys[dir]
		if !ok {
			continue
		}
		var conflicts []string
		for k := range jKeys {
			if sKeys[k] {
				conflicts = append(conflicts, k)
			}
		}
		if len(conflicts) > 0 {
			slices.Sort(conflicts)
			slog.Warn("Found both a JSON config and a crushrc in the same directory; merging with crushrc taking precedence",
				"dir", dir, "conflicting_keys", strings.Join(conflicts, ", "))
		}
	}

	cfg, err := loadFromBytes(configs)
	if err != nil {
		return nil, nil, err
	}
	return cfg, loaded, nil
}

// anchorPromptPaths makes the relative options.prompts paths in one config
// file absolute against that file's directory, before the files merge and
// lose track of where each path came from. Otherwise a relative path in the
// global config would point at a different file in every project. Paths
// starting with ~ or $ are left for expansion when the prompt is read.
func anchorPromptPaths(data []byte, dir string) []byte {
	gjson.GetBytes(data, "options.prompts").ForEach(func(name, path gjson.Result) bool {
		p := path.String()
		if p == "" || strings.HasPrefix(p, "~") || strings.HasPrefix(p, "$") || filepathext.SmartIsAbs(p) {
			return true
		}
		abs, err := filepath.Abs(filepath.Join(dir, p))
		if err != nil {
			return true
		}
		if out, err := sjson.SetBytes(data, "options.prompts."+gjson.Escape(name.String()), abs); err == nil {
			data = out
		}
		return true
	})
	return data
}

// addTopLevelKeys records the top-level JSON keys present in data into the
// set for dir.
func addTopLevelKeys(m map[string]map[string]bool, dir string, data []byte) {
	keys := m[dir]
	if keys == nil {
		keys = make(map[string]bool)
		m[dir] = keys
	}
	gjson.ParseBytes(data).ForEach(func(key, _ gjson.Result) bool {
		keys[key.String()] = true
		return true
	})
}

func loadFromBytes(configs [][]byte) (*Config, error) {
	if len(configs) == 0 {
		return &Config{}, nil
	}

	// The last value wins whatever its type. Decoding finds the wrong ones,
	// except in the settings of a plugin, which only the plugin can judge.
	data, err := jsons.NewMerger(jsons.WithTypeOverride(true)).Merge(configs)
	if err != nil {
		return nil, err
	}
	// Safety net for sources that cannot be rewritten on disk (e.g.
	// crushrc builtins producing JSON): migrate the merged result in
	// memory so decoding always sees the v3 schema.
	data, _ = migrateCatwalkV2(data)
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	return &config, nil
}

func hasAWSCredentials(env env.Env) bool {
	if env.Get("AWS_BEARER_TOKEN_BEDROCK") != "" {
		return true
	}

	if env.Get("AWS_ACCESS_KEY_ID") != "" && env.Get("AWS_SECRET_ACCESS_KEY") != "" {
		return true
	}

	if env.Get("AWS_PROFILE") != "" || env.Get("AWS_DEFAULT_PROFILE") != "" {
		return true
	}

	if env.Get("AWS_REGION") != "" || env.Get("AWS_DEFAULT_REGION") != "" {
		return true
	}

	if env.Get("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI") != "" ||
		env.Get("AWS_CONTAINER_CREDENTIALS_FULL_URI") != "" {
		return true
	}

	// File-based credential discovery requires filesystem stats, so do it
	// last and skip it under test. Checking testing.Testing() before the
	// os.Stat call (rather than after, in the && tail) ensures the syscall
	// is never issued during tests, where it otherwise ran unconditionally
	// and only had its result discarded.
	if testing.Testing() {
		return false
	}
	if _, err := os.Stat(filepath.Join(home.Dir(), ".aws/credentials")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(home.Dir(), ".aws/login")); err == nil {
		return true
	}

	return false
}

// migrateDisableNotifications migrates the deprecated disable_notifications
// and notification_style fields to the unified notifications field. It checks
// both the user config (~/.config) and data config (~/.local) files. If
// disable_notifications is true, it sets notifications to "disabled" in the
// data file. If notification_style is set, it moves the value to notifications.
// Regardless of value, it removes the deprecated fields from any file that
// contains them.
func migrateDisableNotifications() {
	globalConfig := GlobalConfig()
	dataConfig := GlobalConfigData()

	var wasDisabled bool
	var styleValue string
	filesToClean := []string{}

	for _, path := range []string{globalConfig, dataConfig} {
		data, err := fsext.ReadFile(path)
		if err != nil {
			continue
		}
		needsClean := false
		if gjson.Get(string(data), "options.disable_notifications").Exists() {
			needsClean = true
			if gjson.Get(string(data), "options.disable_notifications").Bool() {
				wasDisabled = true
			}
		}
		if v := gjson.Get(string(data), "options.notification_style"); v.Exists() {
			needsClean = true
			if styleValue == "" {
				styleValue = v.String()
			}
		}
		if needsClean {
			filesToClean = append(filesToClean, path)
		}
	}

	if len(filesToClean) == 0 {
		return
	}

	// Determine the value to persist: notification_style takes precedence,
	// then disable_notifications: true maps to "disabled".
	migratedValue := styleValue
	if migratedValue == "" && wasDisabled {
		migratedValue = "disabled"
	}

	if migratedValue != "" {
		data, err := fsext.ReadFile(dataConfig)
		if err == nil {
			if !gjson.Get(string(data), "options.notifications").Exists() {
				updated, err := sjson.Set(string(data), "options.notifications", migratedValue)
				if err == nil {
					if err := atomicWriteFile(dataConfig, []byte(updated), 0o600); err != nil {
						slog.Warn("Failed to migrate to notifications field", "error", err)
					} else {
						slog.Info("Migrated notification settings to notifications field", "value", migratedValue)
					}
				}
			}
		}
	}

	// Remove deprecated fields from all files that contain them.
	for _, path := range filesToClean {
		data, err := fsext.ReadFile(path)
		if err != nil {
			continue
		}
		updated := string(data)
		updated, _ = sjson.Delete(updated, "options.disable_notifications")
		updated, _ = sjson.Delete(updated, "options.notification_style")
		if updated == string(data) {
			continue
		}
		if err := atomicWriteFile(path, []byte(updated), 0o600); err != nil {
			slog.Warn("Failed to write migrated config", "path", path, "error", err)
		}
	}
}

// IsClean reports whether Crush was started with --clean, which keeps its
// config and data in a scratch directory and reads no system or project
// config, plugins, skills, context files, or custom commands.
func IsClean() bool {
	clean, _ := strconv.ParseBool(os.Getenv("CRUSH_CLEAN"))
	return clean
}

// GlobalConfig returns the global configuration file path for the application.
func GlobalConfig() string {
	if crushGlobal := os.Getenv("CRUSH_GLOBAL_CONFIG"); crushGlobal != "" {
		return filepath.Join(crushGlobal, fmt.Sprintf("%s.json", appName))
	}
	return filepath.Join(home.Config(), appName, fmt.Sprintf("%s.json", appName))
}

// shellConfigSibling returns the crushrc path that sits alongside a given
// crush.json path (same directory). Used so global config locations pick up a
// shell config, not just JSON.
func shellConfigSibling(jsonPath string) string {
	return filepath.Join(filepath.Dir(jsonPath), appName+"rc")
}

// GlobalCacheDir returns the path to the global cache directory for the
// application.
func GlobalCacheDir() string {
	if crushCache := os.Getenv("CRUSH_CACHE_DIR"); crushCache != "" {
		return crushCache
	}
	if xdgCacheHome := os.Getenv("XDG_CACHE_HOME"); xdgCacheHome != "" {
		return filepath.Join(xdgCacheHome, appName)
	}
	if runtime.GOOS == "windows" {
		localAppData := cmp.Or(
			os.Getenv("LOCALAPPDATA"),
			filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local"),
		)
		return filepath.Join(localAppData, appName, "cache")
	}
	return filepath.Join(home.Dir(), ".cache", appName)
}

// ProjectConfigs returns list of current project configs paths.
func ProjectConfigs(cwd string) []string {
	return lookupConfigs(cwd)
}

// GlobalConfigData returns the path to the main data directory for the application.
// this config is used when the app overrides configurations instead of updating the global config.
func GlobalConfigData() string {
	if crushData := os.Getenv("CRUSH_GLOBAL_DATA"); crushData != "" {
		return filepath.Join(crushData, fmt.Sprintf("%s.json", appName))
	}
	if xdgDataHome := os.Getenv("XDG_DATA_HOME"); xdgDataHome != "" {
		return filepath.Join(xdgDataHome, appName, fmt.Sprintf("%s.json", appName))
	}

	// return the path to the main data directory
	// for windows, it should be in `%LOCALAPPDATA%/crush/`
	// for linux and macOS, it should be in `$HOME/.local/share/crush/`
	if runtime.GOOS == "windows" {
		localAppData := cmp.Or(
			os.Getenv("LOCALAPPDATA"),
			filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local"),
		)
		return filepath.Join(localAppData, appName, fmt.Sprintf("%s.json", appName))
	}

	return filepath.Join(home.Dir(), ".local", "share", appName, fmt.Sprintf("%s.json", appName))
}

// GlobalWorkspaceDir returns the path to the global server workspace
// directory. This directory acts as a meta-workspace for the server
// process, giving it a real workingDir so that config loading, scoped
// writes, and provider resolution behave identically to project
// workspaces.
func GlobalWorkspaceDir() string {
	return filepath.Dir(GlobalConfigData())
}

func assignIfNil[T any](ptr **T, val T) {
	if *ptr == nil {
		*ptr = &val
	}
}

// isInsideWorktree reports whether dir is inside a git working tree. It
// checks dir rather than the process working directory, which a server
// shares across every workspace it hosts. It shares worktreeRoot's memoized
// lookup, since git only reports a top level from inside a working tree.
func isInsideWorktree(dir string) bool {
	return worktreeRoot(dir) != ""
}

// worktreeRoot returns the absolute path of the git working tree root for
// dir, or the empty string if dir is not inside a working tree (bare
// repositories, missing git binary, plain directories, or any other
// failure mode). Linked worktrees and submodules each report their own
// top-level, which is what callers want when bounding lookups.
// worktreeRootCache memoizes the git worktree root per directory. The root
// is stable for the life of the process, so we avoid re-shelling out to
// "git rev-parse" on every config reload. Keyed by the requested dir; the
// value is the resolved root ("" when dir is not in a git worktree).
var worktreeRootCache sync.Map // map[string]string

func worktreeRoot(dir string) string {
	if cached, ok := worktreeRootCache.Load(dir); ok {
		return cached.(string)
	}
	root := computeWorktreeRoot(dir)
	worktreeRootCache.Store(dir, root)
	return root
}

func computeWorktreeRoot(dir string) string {
	cmd := exec.CommandContext(
		context.Background(),
		"git", "rev-parse", "--show-toplevel",
	)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return ""
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	return abs
}

// ProjectBoundary returns the directory at which an upward configuration
// search rooted at dir should stop. It is the git working tree root when
// one can be detected, otherwise dir itself. Returning dir as a
// fallback keeps Crush from silently adopting state files placed above
// the current project.
func ProjectBoundary(dir string) string {
	if root := worktreeRoot(dir); root != "" {
		return root
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

// GlobalSkillsDirs returns the global directories for Agent Skills:
// CRUSH_SKILLS_DIR if set, else configured if non-empty, else the defaults.
// Skills in these directories are auto-discovered and their files can be read
// without permission prompts.
func GlobalSkillsDirs(configured []string) []string {
	if crushSkills := os.Getenv("CRUSH_SKILLS_DIR"); crushSkills != "" {
		return []string{crushSkills}
	}
	if len(configured) > 0 {
		return configured
	}

	paths := []string{
		filepath.Join(home.Config(), appName, "skills"),
		filepath.Join(home.Config(), "agents", "skills"),
		// Per the Agent Skills spec, scan ~/.agents/skills
		filepath.Join(home.Dir(), ".agents", "skills"),
		filepath.Join(home.Dir(), ".claude", "skills"),
	}

	// On Windows, also load from app data on top of `$HOME/.config/crush`.
	// This is here mostly for backwards compatibility.
	if runtime.GOOS == "windows" {
		appData := cmp.Or(
			os.Getenv("LOCALAPPDATA"),
			filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local"),
		)
		paths = append(
			paths,
			filepath.Join(appData, appName, "skills"),
			filepath.Join(appData, "agents", "skills"),
		)
	}

	return paths
}

// projectSkillSubdirs lists the conventional subdirectories where
// project-level skills are discovered. Shared across working-dir and
// git-root lookups to prevent drift when a new convention is added.
var projectSkillSubdirs = []string{
	".agents/skills",
	".crush/skills",
	".claude/skills",
	".cursor/skills",
}

// ProjectSkillsDir returns the default project directories for which Crush
// will look for skills. In addition to the working directory, it also
// checks the git working tree root so that monorepo-level skills are
// discovered when the user is inside a subdirectory.
// Working-directory paths come first so local skills take precedence
// over monorepo-level ones.
func ProjectSkillsDir(workingDir string) []string {
	dirs := make([]string, 0, len(projectSkillSubdirs)*2)
	for _, sub := range projectSkillSubdirs {
		dirs = append(dirs, filepath.Join(workingDir, sub))
	}

	// When the working directory is inside a git repository, also look at
	// the repository root so monorepo-level .agents/skills are found.
	if root := worktreeRoot(workingDir); root != "" && root != workingDir {
		for _, sub := range projectSkillSubdirs {
			dirs = append(dirs, filepath.Join(root, sub))
		}
	}

	return dirs
}

func isAppleTerminal() bool { return os.Getenv("TERM_PROGRAM") == "Apple_Terminal" }

// RouterNamePattern is the allowed shape of router and route names. It
// keeps names safe to use as JSON-path segments when persisting.
var RouterNamePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)

// ValidateRouter checks a single router's structure. Model availability
// is checked at runtime, where routing falls back gracefully.
func ValidateRouter(name string, r RouterConfig) error {
	if !RouterNamePattern.MatchString(name) {
		return fmt.Errorf("router %q: name must match %s", name, RouterNamePattern)
	}
	if r.Classifier.Provider == "" || r.Classifier.Model == "" {
		return fmt.Errorf("router %q: classifier provider and model are required", name)
	}
	if len(r.Routes) == 0 {
		return fmt.Errorf("router %q: at least one route is required", name)
	}
	seen := make(map[string]bool, len(r.Routes))
	for i, route := range r.Routes {
		if !RouterNamePattern.MatchString(route.Name) {
			return fmt.Errorf("router %q: route[%d] name %q must match %s", name, i, route.Name, RouterNamePattern)
		}
		if seen[route.Name] {
			return fmt.Errorf("router %q: duplicate route %q", name, route.Name)
		}
		seen[route.Name] = true
		if route.Model.Provider == "" || route.Model.Model == "" {
			return fmt.Errorf("router %q: route %q needs a provider and model", name, route.Name)
		}
	}
	if r.Default != "" && !seen[r.Default] {
		return fmt.Errorf("router %q: default route %q does not exist", name, r.Default)
	}
	return nil
}

// ValidateRouters validates every configured router.
func (c *Config) ValidateRouters() error {
	names := slices.Sorted(maps.Keys(c.Routers))
	for _, name := range names {
		r := c.Routers[name]
		r.Routes = dedupeRoutes(r.Routes)
		c.Routers[name] = r
		if err := ValidateRouter(name, r); err != nil {
			return err
		}
	}
	return nil
}

// dedupeRoutes drops repeated route names, the last definition winning.
// Config merging concatenates arrays across files, so the same route can
// appear once per file that defines the router.
func dedupeRoutes(routes []RouterRoute) []RouterRoute {
	index := make(map[string]int, len(routes))
	out := make([]RouterRoute, 0, len(routes))
	for _, rt := range routes {
		if i, ok := index[rt.Name]; ok {
			out[i] = rt
			continue
		}
		index[rt.Name] = len(out)
		out = append(out, rt)
	}
	return out
}

// ValidatePrompts rejects prompt names that do not name a built-in prompt, so
// a typo fails at startup instead of silently leaving the built-in in place.
func (c *Config) ValidatePrompts() error {
	if c.Options == nil {
		return nil
	}
	return ValidatePromptNames(c.Options.Prompts)
}

// ValidateCoreutils rejects coreutils modes the shell does not know, so a
// typo fails at startup instead of silently falling back to a default.
func (c *Config) ValidateCoreutils() error {
	if c.Options == nil {
		return nil
	}
	switch c.Options.Coreutils {
	case "", CoreutilsTurtle, CoreutilsSystem, CoreutilsAuto, CoreutilsOff:
		return nil
	default:
		return fmt.Errorf("unknown coreutils mode %q, expected turtle, system, auto, or off", string(c.Options.Coreutils))
	}
}

// ValidateDefaultMode rejects unknown default modes, so a typo fails at
// startup instead of silently starting in normal mode.
func (c *Config) ValidateDefaultMode() error {
	if c.Options == nil {
		return nil
	}
	switch c.Options.DefaultMode {
	case "", DefaultModeNormal, DefaultModeAuto, DefaultModeYolo, DefaultModeSysadmin, DefaultModePlan:
		return nil
	default:
		return fmt.Errorf("unknown default mode %q, expected normal, auto, yolo, sysadmin, or plan", string(c.Options.DefaultMode))
	}
}

// ValidateAutoSummarizeThreshold rejects thresholds outside 1-99 percent, so
// a typo fails at startup instead of summarizing every turn or never.
func (c *Config) ValidateAutoSummarizeThreshold() error {
	if c.Options == nil || c.Options.AutoSummarizeThreshold == nil {
		return nil
	}
	if p := *c.Options.AutoSummarizeThreshold; p < 1 || p > 99 {
		return fmt.Errorf("auto_summarize_threshold %d is out of range, expected a percentage between 1 and 99", p)
	}
	return nil
}

// ValidatePromptNames rejects any key in prompts that is not a built-in
// prompt name. Config files and the --prompt flag both go through it.
func ValidatePromptNames(prompts PromptPaths) error {
	for _, name := range slices.Sorted(maps.Keys(prompts)) {
		if !slices.Contains(PromptNames, name) {
			return fmt.Errorf("unknown prompt %q, expected one of %s", name, strings.Join(PromptNames, ", "))
		}
	}
	return nil
}

// customToolName is what a tool name may look like on the wire: Anthropic
// caps the length and characters, Gemini wants a leading letter or
// underscore, and either rejects a whole request over one bad name.
var customToolName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$`)

// customToolProperty is what a schema property name may look like on the
// wire, per Anthropic's rule for input schema keys.
var customToolProperty = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// schemaTypes are the JSON Schema type names.
var schemaTypes = []string{"string", "number", "integer", "boolean", "object", "array", "null"}

// customToolParam is what a parameter name may look like: it becomes a shell
// variable in the command, so it has to be a lowercase identifier.
//
// ponytail: lowercase keeps clear of the uppercase environment on Unix, but
// Windows env names are case-insensitive, so "path" there would shadow PATH.
// Add a reserved-name list if Windows plugins hit it.
var customToolParam = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// ValidateCustomTools checks every declared custom tool so a broken plugin
// fails the load naming the tool, rather than failing the first request.
// A tool that only carries overrides, such as a crushrc turning off a tool
// whose plugin is gone, is dropped with a warning instead.
func (c *Config) ValidateCustomTools() error {
	for _, name := range c.Options.EnabledTools {
		if !slices.Contains(optInToolNames, name) {
			slog.Warn("Ignoring enabled_tools entry that is not an opt-in tool", "tool", name, "opt_in", strings.Join(optInToolNames, ", "))
		}
	}
	builtin := allToolNames()
	for name, t := range c.CustomTools {
		if overridesOnly(t) {
			slog.Warn("Ignoring settings for a tool nothing declares", "tool", name)
			delete(c.CustomTools, name)
			continue
		}
		switch {
		case !customToolName.MatchString(name):
			return fmt.Errorf("tool %q: name must match %s", name, customToolName)
		case slices.Contains(builtin, name):
			return fmt.Errorf("tool %q: name is taken by a built-in tool", name)
		case strings.HasPrefix(name, "mcp_"):
			return fmt.Errorf("tool %q: the mcp_ prefix is reserved for MCP tools", name)
		case t.Description == "":
			return fmt.Errorf("tool %q: description is required", name)
		case t.Schema != nil && len(t.Params) > 0:
			return fmt.Errorf("tool %q: use either a schema or params, not both", name)
		case t.Schema != nil && len(t.Actions) > 0:
			return fmt.Errorf("tool %q: use either a schema or actions, not both", name)
		case t.Command == "" && len(t.Actions) == 0:
			return fmt.Errorf("tool %q: command is required", name)
		}
		if t.Schema != nil {
			props, ok := t.Schema["properties"].(map[string]any)
			if !ok {
				return fmt.Errorf("tool %q: schema must have a properties object", name)
			}
			for p, v := range props {
				def, ok := v.(map[string]any)
				switch {
				case !customToolProperty.MatchString(p):
					return fmt.Errorf("tool %q: schema property %q must match %s", name, p, customToolProperty)
				case !ok:
					return fmt.Errorf("tool %q: schema property %q must be an object", name, p)
				case !validSchemaType(def["type"]):
					return fmt.Errorf("tool %q: schema property %q has an invalid type %v", name, p, def["type"])
				}
			}
			for _, r := range t.Required {
				if _, ok := props[r]; !ok {
					return fmt.Errorf("tool %q: required parameter %q is not declared", name, r)
				}
			}
		} else if err := validateToolParams(t.Params, t.Required, nil); err != nil {
			return fmt.Errorf("tool %q: %w", name, err)
		}
		if _, ok := t.Params["action"]; ok && len(t.Actions) > 0 {
			return fmt.Errorf("tool %q: \"action\" is reserved for picking an action", name)
		}
		if err := validateToolTemplates(t.Title, t.Summary); err != nil {
			return fmt.Errorf("tool %q: %w", name, err)
		}
		for action, a := range t.Actions {
			switch {
			case !customToolParam.MatchString(action):
				return fmt.Errorf("tool %q action %q: name must match %s", name, action, customToolParam)
			case a.Description == "":
				return fmt.Errorf("tool %q action %q: description is required", name, action)
			case a.Command == "" && t.Command == "":
				return fmt.Errorf("tool %q action %q: command is required", name, action)
			}
			if _, ok := a.Params["action"]; ok {
				return fmt.Errorf("tool %q action %q: \"action\" is reserved for picking an action", name, action)
			}
			if err := validateToolParams(a.Params, a.Required, t.Params); err != nil {
				return fmt.Errorf("tool %q action %q: %w", name, action, err)
			}
			if err := validateToolTemplates(a.Title, a.Summary); err != nil {
				return fmt.Errorf("tool %q action %q: %w", name, action, err)
			}
		}
	}
	return nil
}

// overridesOnly reports whether a tool has no description or command of its
// own or in any action, so it only adjusts a tool declared elsewhere.
func overridesOnly(t CustomToolConfig) bool {
	if t.Description != "" || t.Command != "" {
		return false
	}
	for _, a := range t.Actions {
		if a.Description != "" || a.Command != "" {
			return false
		}
	}
	return true
}

// validSchemaType reports whether a property's "type" is absent, a JSON
// Schema type name, or a non-empty list of them.
func validSchemaType(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return slices.Contains(schemaTypes, v)
	case []any:
		for _, t := range v {
			if s, ok := t.(string); !ok || !slices.Contains(schemaTypes, s) {
				return false
			}
		}
		return len(v) > 0
	}
	return false
}

// validateToolTemplates parses the display templates so a typo fails the
// load instead of quietly falling back to the plain rendering.
func validateToolTemplates(title, summary string) error {
	for field, text := range map[string]string{"title": title, "summary": summary} {
		if _, err := CustomToolTemplate(text); err != nil {
			return fmt.Errorf("invalid %s template: %w", field, err)
		}
	}
	return nil
}

// validateToolParams checks parameter names and that every required one is
// declared, either here or in shared.
func validateToolParams(params map[string]string, required []string, shared map[string]string) error {
	for p := range params {
		if !customToolParam.MatchString(p) {
			return fmt.Errorf("parameter %q must match %s", p, customToolParam)
		}
	}
	for _, r := range required {
		_, own := params[r]
		_, common := shared[r]
		if !own && !common {
			return fmt.Errorf("required parameter %q is not declared", r)
		}
	}
	return nil
}
