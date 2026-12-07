package app

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/location"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/skills"
)

// baseDir returns the canonical workspace base directory.
func (app *App) baseDir() string {
	if app == nil || app.config == nil {
		return ""
	}
	base := app.config.BaseWorkingDir()
	if base == "" {
		return ""
	}
	if abs, err := filepath.Abs(base); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(base)
}

// sameDir reports whether two directory paths refer to the same canonical
// location.
func sameDir(a, b string) bool {
	canon := func(p string) string {
		if p == "" {
			return ""
		}
		if abs, err := filepath.Abs(p); err == nil {
			return filepath.Clean(abs)
		}
		return filepath.Clean(p)
	}
	return canon(a) == canon(b)
}

// SessionDir returns the working directory for a session. A session with no
// explicit directory falls back to the workspace base directory. The result
// is cached in memory so tool, permission, and hook hot paths avoid a DB
// read.
func (app *App) SessionDir(sessionID string) string {
	if app == nil {
		return ""
	}
	if sessionID != "" && app.sessionDirs != nil {
		if dir, ok := app.sessionDirs.Get(sessionID); ok && dir != "" {
			return dir
		}
	}
	base := app.baseDir()
	if sessionID == "" || app.Sessions == nil {
		return base
	}
	sess, err := app.Sessions.Get(context.Background(), sessionID)
	if err != nil {
		return base
	}
	dir := sess.Directory
	if dir == "" {
		dir = base
	}
	if app.sessionDirs != nil {
		app.sessionDirs.Set(sessionID, dir)
	}
	return dir
}

// setSessionDirCache records a session's directory in the in-memory cache.
func (app *App) setSessionDirCache(sessionID, dir string) {
	if app == nil || app.sessionDirs == nil || sessionID == "" {
		return
	}
	if dir == "" {
		app.sessionDirs.Del(sessionID)
		return
	}
	app.sessionDirs.Set(sessionID, dir)
}

// SetSessionDirectory moves one session to dir without disturbing any other
// session. When the session has a run in flight the move is queued and
// applied once the turn finishes, because a run's tools are bound to the
// directory it started in.
func (app *App) SetSessionDirectory(ctx context.Context, sessionID, dir string) error {
	if dir == "" {
		dir = app.baseDir()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolving session directory %q: %w", dir, err)
	}
	if sameDir(app.SessionDir(sessionID), abs) {
		return nil
	}
	if coord := app.Agent(); coord != nil && coord.IsSessionBusy(sessionID) {
		app.queuePendingMove(sessionID, abs)
		return nil
	}
	return app.moveSessionDirectory(ctx, sessionID, abs)
}

// moveSessionDirectory updates the session row and dir cache, then records
// the switch in the transcript for the model. It does not check whether the
// session is busy; callers do.
func (app *App) moveSessionDirectory(ctx context.Context, sessionID, dir string) error {
	prev := app.SessionDir(sessionID)
	sess, err := app.Sessions.SetDirectory(ctx, sessionID, dir)
	if err != nil {
		return err
	}
	app.setSessionDirCache(sessionID, sess.Directory)
	if !sameDir(prev, sess.Directory) {
		app.recordDirectorySwitch(ctx, sessionID, sess.Directory)
	}
	return nil
}

// recordDirectorySwitch writes a hidden user message so the model learns that
// the session's working directory changed. Hidden messages stay in model
// history but are skipped by the transcript UI.
func (app *App) recordDirectorySwitch(ctx context.Context, sessionID, dir string) {
	if app.Messages == nil || sessionID == "" || dir == "" {
		return
	}
	text := fmt.Sprintf(
		"<system_reminder>The session working directory changed to %s. File and shell tools now operate there; use paths relative to this directory.</system_reminder>",
		dir,
	)
	if _, err := app.Messages.Create(ctx, sessionID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: text, Hidden: true}},
	}); err != nil {
		slog.Warn("Failed to record session directory switch", "session_id", sessionID, "directory", dir, "error", err)
	}
}

// queuePendingMove remembers a move for a busy session, replacing any earlier
// request so the newest destination wins.
func (app *App) queuePendingMove(sessionID, dir string) {
	if sessionID == "" || dir == "" {
		return
	}
	app.pendingMovesMu.Lock()
	if app.pendingMoves == nil {
		app.pendingMoves = make(map[string]string)
	}
	app.pendingMoves[sessionID] = dir
	app.pendingMovesMu.Unlock()
}

// peekPendingMove reports a queued move without removing it.
func (app *App) peekPendingMove(sessionID string) (string, bool) {
	app.pendingMovesMu.Lock()
	defer app.pendingMovesMu.Unlock()
	dir, ok := app.pendingMoves[sessionID]
	return dir, ok
}

// takePendingMove removes and returns a queued move.
func (app *App) takePendingMove(sessionID string) (string, bool) {
	app.pendingMovesMu.Lock()
	defer app.pendingMovesMu.Unlock()
	dir, ok := app.pendingMoves[sessionID]
	if ok {
		delete(app.pendingMoves, sessionID)
	}
	return dir, ok
}

// applyPendingMove applies a queued move after a turn finishes. If the session
// is still busy (for example a queued prompt started another turn), the move
// stays queued for the next completion.
func (app *App) applyPendingMove(ctx context.Context, sessionID string) {
	dir, ok := app.peekPendingMove(sessionID)
	if !ok {
		return
	}
	if coord := app.Agent(); coord != nil && coord.IsSessionBusy(sessionID) {
		return
	}
	if _, ok := app.takePendingMove(sessionID); !ok {
		return
	}
	if err := app.moveSessionDirectory(context.WithoutCancel(ctx), sessionID, dir); err != nil {
		slog.Warn("Failed to apply queued session move", "session_id", sessionID, "directory", dir, "error", err)
	}
}

// buildLocationRuntime constructs the cwd-bound services for dir. The base
// directory reuses app.LSPManager and app.Skills so workspace-level calls keep
// working; every other directory gets its own LSP and skills manager.
func (app *App) buildLocationRuntime(ctx context.Context, dir string) (*location.Runtime, error) {
	lspMgr := app.LSPManager
	if lspMgr == nil || !sameDir(lspMgr.WorkingDir(), dir) {
		lspMgr = lsp.NewManagerForDir(app.config, dir)
		lspMgr.SetCallback(app.lspCallback)
		go lspMgr.TrackConfigured(ctx)
	}

	skillsMgr := app.skillsForDir(dir)

	coord, err := agent.NewCoordinator(ctx, agent.CoordinatorOptions{
		Config:       app.config,
		WorkingDir:   dir,
		Sessions:     app.Sessions,
		Messages:     app.Messages,
		Permissions:  app.Permissions,
		Questions:    app.Questions,
		History:      app.History,
		FileTracker:  app.FileTracker,
		LSPManager:   lspMgr,
		Notify:       app.agentNotifications,
		RunComplete:  app.runCompletions,
		ToolProgress: app.toolProgress,
		Skills:       skillsMgr,
		HookRunner:   app.hookRunner,
		Interactive:  app.agentInteractive,
		ShellOwner:   app,
	})
	if err != nil {
		return nil, err
	}
	if router, ok := app.AgentCoordinator.(*coordinatorRouter); ok {
		router.applyDefaults(coord)
	}
	return &location.Runtime{Dir: dir, Coordinator: coord, LSP: lspMgr, Skills: skillsMgr}, nil
}

// skillsForDir returns the skills manager for dir. The base directory reuses
// the workspace manager; other locations discover project skills relative to
// their own directory while keeping global and user-configured paths.
func (app *App) skillsForDir(dir string) *skills.Manager {
	if app.Skills == nil {
		return nil
	}
	if sameDir(app.Skills.WorkingDir(), dir) {
		return app.Skills
	}
	cfg := app.config.Config()
	var paths, disabled []string
	if cfg.Options != nil {
		paths = cfg.Options.SkillsPaths
		disabled = cfg.Options.DisabledSkills
	}
	var resolver func(string) (string, error)
	if r := app.config.Resolver(); r != nil {
		resolver = r.ResolveValue
	}
	discovery := skills.DiscoveryConfig{
		SkillsPaths:    skillsPathsForLocation(paths, app.baseDir(), dir),
		DisabledSkills: disabled,
		WorkingDir:     dir,
		Resolver:       resolver,
	}
	allSkills, activeSkills, states := skills.DiscoverFromConfig(discovery)
	return skills.NewManager(
		allSkills,
		activeSkills,
		states,
		skills.WithResolvedPaths(discovery.ResolvePaths()),
		skills.WithWorkingDir(dir),
	)
}

// skillsPathsForLocation swaps the base directory's project skill paths for
// the location's own, leaving global and user-configured paths untouched.
func skillsPathsForLocation(paths []string, baseDir, dir string) []string {
	baseProject := make(map[string]struct{})
	for _, p := range config.ProjectSkillsDir(baseDir) {
		baseProject[p] = struct{}{}
	}
	out := make([]string, 0, len(paths)+8)
	seen := make(map[string]struct{}, len(paths)+8)
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, p := range paths {
		if _, isBaseProject := baseProject[p]; isBaseProject {
			continue
		}
		add(p)
	}
	for _, p := range config.ProjectSkillsDir(dir) {
		add(p)
	}
	return out
}

// lspCallback forwards LSP state changes to the UI.
func (app *App) lspCallback(name string, client *lsp.Client) {
	if client == nil {
		updateLSPState(name, lsp.StateUnstarted, nil, nil, 0)
		return
	}
	client.SetDiagnosticsCallback(updateLSPDiagnostics)
	updateLSPState(name, client.GetServerState(), nil, client, 0)
}

// LSPStart starts the LSP servers that handle path in every location whose
// directory contains it.
func (app *App) LSPStart(ctx context.Context, path string) {
	if app == nil {
		return
	}
	if app.LSPManager != nil {
		app.LSPManager.Start(ctx, path)
	}
	if app.locations == nil {
		return
	}
	for _, rt := range app.locations.All() {
		if rt.LSP == nil || rt.LSP == app.LSPManager {
			continue
		}
		rt.LSP.Start(ctx, path)
	}
}

// LSPStopAll stops every location's LSP servers.
func (app *App) LSPStopAll(ctx context.Context) {
	if app == nil {
		return
	}
	if app.LSPManager != nil {
		app.LSPManager.StopAll(ctx)
	}
	if app.locations == nil {
		return
	}
	for _, rt := range app.locations.All() {
		if rt.LSP == nil || rt.LSP == app.LSPManager {
			continue
		}
		rt.LSP.StopAll(ctx)
	}
}

// LSPClient returns the running LSP client named name in any location.
func (app *App) LSPClient(name string) (*lsp.Client, bool) {
	if app == nil {
		return nil, false
	}
	if app.LSPManager != nil {
		if c, ok := app.LSPManager.Clients().Get(name); ok {
			return c, true
		}
	}
	if app.locations == nil {
		return nil, false
	}
	for _, rt := range app.locations.All() {
		if rt.LSP == nil || rt.LSP == app.LSPManager {
			continue
		}
		if c, ok := rt.LSP.Clients().Get(name); ok {
			return c, true
		}
	}
	return nil, false
}
