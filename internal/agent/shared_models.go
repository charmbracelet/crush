package agent

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/shell"
	"mvdan.cc/sh/v3/interp"
)

// ModelSet is the large and small model an agent sends requests through.
type ModelSet struct {
	Large, Small Model
}

// rebuildModels makes every build rebuild on its next use, for callers that
// changed a credential in place. It then builds the configured models so a
// broken selection is reported here.
func (c *coordinator) rebuildModels(context.Context) error {
	c.modelsGen.Add(1)
	if _, err := c.slotModel(config.SelectedModelTypeLarge, false); err != nil {
		return err
	}
	_, err := c.slotModel(config.SelectedModelTypeSmall, true)
	return err
}

// buildKey is what a provider client is built from. A selection's other
// settings shape requests, not the client, so they ride on the Model.
type buildKey struct {
	provider, model string
	// thinking adds Anthropic's interleaved-thinking header to the client.
	thinking bool
	// subAgent marks requests agent-initiated, which Copilot bills apart.
	subAgent bool
}

func (c *coordinator) buildKeyFor(sel config.SelectedModel, subAgent bool) buildKey {
	return buildKey{
		provider: sel.Provider,
		model:    sel.Model,
		thinking: c.isAnthropicThinking(sel),
		subAgent: subAgent && sel.Provider == string(catwalk.InferenceProviderCopilot),
	}
}

// sharedBuild is one provider client every user of its key shares. It
// rebuilds lazily once the config is replaced or rebuildModels runs.
type sharedBuild struct {
	c        *coordinator
	sel      config.SelectedModel
	subAgent bool

	mu    sync.Mutex
	model Model
	cfg   *config.Config // The config the build was made from.
	gen   uint64         // c.modelsGen the build was made under.
}

// refresh returns the build, rebuilding it first if it is stale. A failed
// rebuild keeps the old build rather than switching models.
func (b *sharedBuild) refresh() (Model, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Read before building: a change mid-build leaves the build stale.
	cfg, gen := b.c.cfg.Config(), b.c.modelsGen.Load()
	if b.model.Model != nil && b.cfg == cfg && b.gen == gen {
		return b.model, nil
	}
	model, err := b.c.buildModelFromSelection(context.Background(), b.sel, b.subAgent)
	if err != nil {
		if b.model.Model != nil {
			slog.Warn("Failed to refresh a model; keeping the previous build",
				"model", b.sel.Model, "provider", b.sel.Provider, "error", err)
		}
		return b.model, err
	}
	model.build = b
	b.model, b.cfg, b.gen = model, cfg, gen
	return b.model, nil
}

// resolvedKey is a provider's API key as last resolved, shared by every build
// so that a key command that is slow or prompts runs only when it has to. The
// template and the resolver, which a config reload replaces, decide the value
// until the provider refuses it.
type resolvedKey struct {
	mu       sync.Mutex
	resolver config.VariableResolver
	template string
	value    string
	// stale is set when the provider refused the value, to resolve it again.
	// It needs no lock, which a slow key command can hold for minutes.
	stale atomic.Bool
}

func (c *coordinator) resolvedKeyFor(providerID string) *resolvedKey {
	key, _ := c.apiKeys.LoadOrStore(providerID, new(resolvedKey))
	return key.(*resolvedKey)
}

// errEmptyAPIKey reports a template that resolved to nothing, such as a
// command that failed quietly. That is never a key worth keeping.
var errEmptyAPIKey = errors.New("the value is empty")

func (c *coordinator) resolveTemplate(template string) (string, error) {
	value, err := c.cfg.Resolve(template)
	if err == nil && value == "" && template != "" {
		err = errEmptyAPIKey
	}
	return value, err
}

// resolveAPIKey returns a provider's API key. One that cannot be resolved
// leaves the last good key, or "", since a local provider may not need one.
func (c *coordinator) resolveAPIKey(providerCfg config.ProviderConfig) string {
	key := c.resolvedKeyFor(providerCfg.ID)
	key.mu.Lock()
	defer key.mu.Unlock()
	// Read before resolving: a reload meanwhile leaves the key stale.
	resolver := c.cfg.Resolver()
	current := key.resolver == resolver && key.template == providerCfg.APIKey
	// Cleared even if resolving fails, so each refusal costs one attempt.
	if stale := key.stale.Swap(false); current && !stale {
		return key.value
	}
	value, err := c.resolveTemplate(providerCfg.APIKey)
	if err != nil {
		level := slog.LevelWarn
		if !current && errors.Is(err, errEmptyAPIKey) {
			// Nothing was lost: the provider may have a login or need no key.
			level = slog.LevelDebug
		}
		slog.Log(context.Background(), level, "Failed to resolve API key",
			"provider", providerCfg.ID, "reason", keyFailure(err), "keeping_last_key", current)
		if current {
			return key.value
		}
		return ""
	}
	key.resolver, key.template, key.value = resolver, providerCfg.APIKey, value
	return value
}

// refreshAPIKey resolves a provider's API key again after a 401 and makes
// every build rebuild with the result on its next use. It reads the live
// config, as the key may have changed since the turn began. When resolving
// fails, the key and the builds stay as they are.
func (c *coordinator) refreshAPIKey(providerID string) error {
	providerCfg, ok := c.cfg.Config().Providers.Get(providerID)
	if !ok {
		return fmt.Errorf("%s %w", providerID, errModelProviderNotConfigured)
	}
	resolver := c.cfg.Resolver()
	value, err := c.resolveTemplate(providerCfg.APIKey)
	if err != nil {
		slog.Error("Failed to re-resolve API key after 401 error",
			"provider", providerID, "reason", keyFailure(err))
		return err
	}
	key := c.resolvedKeyFor(providerID)
	key.mu.Lock()
	key.resolver, key.template, key.value = resolver, providerCfg.APIKey, value
	key.stale.Store(false)
	key.mu.Unlock()
	c.modelsGen.Add(1)
	return nil
}

// expireKey has the next build resolve the model's API key again, for a
// refusal that no refresh and retry has dealt with.
func (m Model) expireKey() {
	if m.build == nil {
		return
	}
	c := m.build.c
	providerCfg, ok := c.cfg.Config().Providers.Get(m.ModelCfg.Provider)
	if !ok || !strings.Contains(providerCfg.APIKey, "$") {
		return
	}
	c.resolvedKeyFor(providerCfg.ID).stale.Store(true)
	c.modelsGen.Add(1)
}

// keyFailure describes why an API key did not resolve, for the log. A literal
// key that happens to contain a "$" fails too, and most errors then quote
// part of it, so only a command that ran gets to explain itself.
func keyFailure(err error) string {
	status, exited := errors.AsType[interp.ExitStatus](err)
	switch {
	case errors.Is(err, errEmptyAPIKey):
		return err.Error()
	case shell.IsInterrupt(err):
		return "the command timed out"
	case !exited:
		return "the value could not be expanded"
	case status == 126 || status == 127:
		return "a command could not be found or run"
	}
	// The outer error quotes the whole value.
	return cmp.Or(errors.Unwrap(err), err).Error()
}

// latest returns the newest build of the model a turn started with, so a
// retry gets a refreshed credential but never a different model.
func (m Model) latest() fantasy.LanguageModel {
	if m.build == nil {
		return m.Model
	}
	current, _ := m.build.refresh()
	return current.Model
}

// selectionModel serves a selection from its shared build. A selection that
// fails its first build is not cached, so a later call tries afresh.
func (c *coordinator) selectionModel(sel config.SelectedModel, subAgent bool) (Model, error) {
	key := c.buildKeyFor(sel, subAgent)
	c.buildsMu.Lock()
	if c.builds == nil {
		c.builds = make(map[buildKey]*sharedBuild)
	}
	entry, ok := c.builds[key]
	if !ok {
		entry = &sharedBuild{c: c, sel: sel, subAgent: subAgent}
		c.builds[key] = entry
	}
	c.buildsMu.Unlock()

	model, err := entry.refresh()
	if model.Model == nil {
		c.buildsMu.Lock()
		if c.builds[key] == entry {
			delete(c.builds, key)
		}
		c.buildsMu.Unlock()
		return Model{}, err
	}
	model.ModelCfg = sel
	return model, nil
}

// slotModel serves the model configured for a slot.
func (c *coordinator) slotModel(slot config.SelectedModelType, subAgent bool) (Model, error) {
	sel, ok := c.cfg.Config().Models[slot]
	if !ok {
		return Model{}, fmt.Errorf("%s %w", slot, errModelNotSelected)
	}
	return c.selectionModel(sel, subAgent)
}

// modelSet serves the configured models; one that fails to build is zero.
func (c *coordinator) modelSet(subAgent bool) ModelSet {
	large, _ := c.slotModel(config.SelectedModelTypeLarge, subAgent)
	small, _ := c.slotModel(config.SelectedModelTypeSmall, true)
	return ModelSet{Large: large, Small: small}
}

func (c *coordinator) mainModels() ModelSet { return c.modelSet(false) }

func (c *coordinator) subAgentModels() ModelSet { return c.modelSet(true) }

// pinnedModels returns the configured models with the ones a session has
// pinned in their place.
func (c *coordinator) pinnedModels(sessionID string, subAgent bool) ModelSet {
	set := c.modelSet(subAgent)
	c.sessionModelsMu.Lock()
	large, hasLarge := c.sessionModels[sessionID]
	small, hasSmall := c.sessionSmallModels[sessionID]
	c.sessionModelsMu.Unlock()
	if hasLarge {
		if model, err := c.selectionModel(large, subAgent); err == nil {
			set.Large = model
		}
	}
	if hasSmall {
		if model, err := c.selectionModel(small, true); err == nil {
			set.Small = model
		}
	}
	return set
}

// smallOnlyModels serves agents that use a session's small model for
// everything.
func (c *coordinator) smallOnlyModels(sessionID string) ModelSet {
	small := c.pinnedModels(sessionID, true).Small
	return ModelSet{Large: small, Small: small}
}

// sessionSelection returns what a session runs on: its pin, else the model of
// its last reply while that is still offered, else the default. sticky is
// false only for the default, which a session follows until its first turn.
func (c *coordinator) sessionSelection(ctx context.Context, sessionID string) (sel config.SelectedModel, sticky bool, err error) {
	c.sessionModelsMu.Lock()
	sel, ok := c.sessionModels[sessionID]
	c.sessionModelsMu.Unlock()
	if ok {
		return sel, true, nil
	}

	cfg := c.cfg.Config()
	def, configured := cfg.Models[config.SelectedModelTypeLarge]
	if !configured {
		return config.SelectedModel{}, false, fmt.Errorf("%s %w", config.SelectedModelTypeLarge, errModelNotSelected)
	}
	last, err := c.lastReplyModel(ctx, sessionID)
	if err != nil {
		return config.SelectedModel{}, false, err
	}
	switch {
	case last.Model == "":
		return def, false, nil
	case last.Provider == def.Provider && last.Model == def.Model:
		return def, true, nil
	case !cfg.IsModelAvailable(last.Provider, last.Model):
		slog.Debug("Not resuming a session on a model no longer offered", "provider", last.Provider, "model", last.Model)
		return def, false, nil
	}
	return last, true, nil
}

// lastReplyModel returns the model of a session's last reply, zero if none.
func (c *coordinator) lastReplyModel(ctx context.Context, sessionID string) (config.SelectedModel, error) {
	if c.messages == nil {
		return config.SelectedModel{}, nil
	}
	msg, err := c.messages.GetLastAssistantMessage(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return config.SelectedModel{}, nil
	}
	if err != nil {
		return config.SelectedModel{}, fmt.Errorf("failed to read the session's last reply: %w", err)
	}
	if msg.Provider == "" || msg.Model == "" {
		return config.SelectedModel{}, nil
	}
	return config.SelectedModel{Provider: msg.Provider, Model: msg.Model}, nil
}

// sessionModel serves a session's model. pin keeps the default for a session
// that has none yet, so a later pick elsewhere can't move it.
func (c *coordinator) sessionModel(ctx context.Context, sessionID string, pin bool) (Model, error) {
	sel, sticky, err := c.sessionSelection(ctx, sessionID)
	if err != nil {
		return Model{}, err
	}
	model, err := c.selectionModel(sel, false)
	if err != nil {
		return Model{}, err
	}
	if sticky || pin {
		c.sessionModelsMu.Lock()
		if _, ok := c.sessionModels[sessionID]; !ok {
			c.setSessionModelLocked(sessionID, sel)
		}
		c.sessionModelsMu.Unlock()
	}
	return model, nil
}

// modelForSession serves the model a session's turn runs on, pinning it.
func (c *coordinator) modelForSession(ctx context.Context, sessionID string) (Model, error) {
	return c.sessionModel(ctx, sessionID, true)
}

// SessionModel implements Coordinator. A session that has never replied
// follows the default until its first turn.
func (c *coordinator) SessionModel(ctx context.Context, sessionID string) (Model, error) {
	return c.sessionModel(ctx, sessionID, false)
}

// SetSessionModel implements Coordinator. The selection must build.
func (c *coordinator) SetSessionModel(_ context.Context, sessionID string, sel config.SelectedModel) error {
	if _, err := c.selectionModel(sel, false); err != nil {
		return err
	}
	c.sessionModelsMu.Lock()
	c.setSessionModelLocked(sessionID, sel)
	c.sessionModelsMu.Unlock()
	return nil
}

// SetSessionSmallModel implements Coordinator. The selection must build.
func (c *coordinator) SetSessionSmallModel(_ context.Context, sessionID string, sel config.SelectedModel) error {
	if _, err := c.selectionModel(sel, true); err != nil {
		return err
	}
	c.sessionModelsMu.Lock()
	defer c.sessionModelsMu.Unlock()
	if c.sessionSmallModels == nil {
		c.sessionSmallModels = make(map[string]config.SelectedModel)
	}
	c.sessionSmallModels[sessionID] = sel
	return nil
}

func (c *coordinator) setSessionModelLocked(sessionID string, sel config.SelectedModel) {
	if c.sessionModels == nil {
		c.sessionModels = make(map[string]config.SelectedModel)
	}
	c.sessionModels[sessionID] = sel
}
