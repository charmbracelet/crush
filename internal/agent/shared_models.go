package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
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
// rebuilds lazily once the config is replaced, rebuildModels runs, or a
// managed credential is pushed or deleted.
type sharedBuild struct {
	c        *coordinator
	sel      config.SelectedModel
	subAgent bool

	mu    sync.Mutex
	model Model
	cfg   *config.Config // The config the build was made from.
	gen   uint64         // c.modelsGen the build was made under.
	// managed is the managed-credential version the build was made under.
	// It is recorded only by a successful build, so a failed rebuild never
	// marks a version built.
	managed uint64
}

// refresh returns the build, rebuilding it first if it is stale. A failed
// rebuild keeps the old build rather than switching models.
func (b *sharedBuild) refresh() (Model, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Read before building: a change mid-build leaves the build stale.
	cfg, gen := b.c.cfg.Config(), b.c.modelsGen.Load()
	managed := b.c.cfg.ManagedCredentials().Version()
	if b.model.Model != nil && b.cfg == cfg && b.gen == gen && b.managed == managed {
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
	b.model, b.cfg, b.gen, b.managed = model, cfg, gen, managed
	return b.model, nil
}

// credentialStale reports whether the build presents a managed credential
// other than the one now held for its provider: an older push, one since
// deleted, or none where one has since been pushed.
func (b *sharedBuild) credentialStale() bool {
	b.mu.Lock()
	model := b.model
	b.mu.Unlock()
	if model.Model == nil {
		return false
	}
	cur, ok := b.c.cfg.ManagedCredential(b.sel.Provider)
	return ok != model.Managed || (ok && cur.Version != model.cred.Version)
}

// latest returns the newest build of the model a turn started with, so a
// retry gets a refreshed credential but never a different model.
func (m Model) latest() fantasy.LanguageModel {
	return m.latestBuild().Model
}

// latestBuild is latest returning the whole build, including the managed
// credential it presents.
func (m Model) latestBuild() Model {
	if m.build == nil {
		return m
	}
	current, _ := m.build.refresh()
	if current.Model == nil {
		return m
	}
	current.ModelCfg = m.ModelCfg
	return current
}

// attemptModel selects the build an attempt runs on and records it on the
// call's managed state, so a 401 is matched to the credential it sent.
func (a *sessionAgent) attemptModel(ctx context.Context, started Model) fantasy.LanguageModel {
	m := started.latestBuild()
	managedCallFrom(ctx).record(m)
	return m.Model
}

// syncManagedModels rebuilds every shared build whose managed credential
// changed (a push or a delete) since it was built. It fails closed: a build
// still presenting an outdated managed credential reports its error, so a
// turn does not go out on it.
func (c *coordinator) syncManagedModels(context.Context) error {
	c.buildsMu.Lock()
	builds := slices.Collect(maps.Values(c.builds))
	c.buildsMu.Unlock()
	var errs []error
	for _, b := range builds {
		if err := b.syncManaged(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// syncManaged rebuilds b when its managed credential is outdated, and
// reports a rebuild that failed and left it presenting the old one.
func (b *sharedBuild) syncManaged() error {
	if !b.credentialStale() {
		return nil
	}
	_, err := b.refresh()
	return err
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
